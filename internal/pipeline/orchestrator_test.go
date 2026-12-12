package pipeline_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/pipeline"
	"github.com/sanskarchoudhry/job-radar/internal/pubsub"
)

type trackedFetcher struct {
	name      string
	jobs      []domain.RawJob
	err       error
	delay     time.Duration
	active    *atomic.Int32
	maxActive *atomic.Int32
}

func (f *trackedFetcher) Name() string { return f.name }

func (f *trackedFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	if f.active != nil && f.maxActive != nil {
		cur := f.active.Add(1)
		for {
			prev := f.maxActive.Load()
			if cur <= prev || f.maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer f.active.Add(-1)
	}

	if f.delay > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(f.delay):
		}
	}
	return f.jobs, f.err
}

type memDedup struct {
	mu      sync.RWMutex
	seen    map[string]bool
	flushed atomic.Int32
}

func newMemDedup(initial ...string) *memDedup {
	m := &memDedup{seen: make(map[string]bool)}
	for _, u := range initial {
		m.seen[u] = true
	}
	return m
}

func (m *memDedup) Has(url string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.seen[url]
}

func (m *memDedup) Mark(url string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seen[url] = true
}

func (m *memDedup) Flush() error {
	m.flushed.Add(1)
	return nil
}

type noopLimiter struct{}

func (noopLimiter) Wait(context.Context) error { return nil }

type stubScorer struct {
	scores    map[string]domain.Evaluation
	active    atomic.Int32
	maxActive atomic.Int32
}

func (s *stubScorer) Evaluate(_ context.Context, job domain.RawJob) (domain.Evaluation, error) {
	cur := s.active.Add(1)
	for {
		prev := s.maxActive.Load()
		if cur <= prev || s.maxActive.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer s.active.Add(-1)

	time.Sleep(15 * time.Millisecond)

	ev, ok := s.scores[job.URL]
	if !ok {
		return domain.Evaluation{}, errors.New("unconfigured job")
	}
	return ev, nil
}

func TestOrchestrator_Run(t *testing.T) {
	bus := pubsub.NewChannelBus()
	defer bus.Close()

	scoredCh, unsubScored := bus.Subscribe(domain.EventJobScored, 10)
	defer unsubScored()

	highFitCh, unsubHighFit := bus.Subscribe(domain.EventHighFitFound, 10)
	defer unsubHighFit()

	dedup := newMemDedup("https://example.com/already-seen")

	var activeFetchers, maxFetchers atomic.Int32
	fetchers := []domain.JobFetcher{
		&trackedFetcher{
			name:      "greenhouse",
			delay:     15 * time.Millisecond,
			active:    &activeFetchers,
			maxActive: &maxFetchers,
			jobs: []domain.RawJob{
				{URL: "https://example.com/already-seen", Title: "Old Role"},
				{URL: "https://example.com/go-sde2", Title: "Senior Go Engineer"},
				{URL: "https://example.com/contract-role", Title: "Go Contractor"},
			},
		},
		&trackedFetcher{
			name:      "linkedin",
			delay:     15 * time.Millisecond,
			active:    &activeFetchers,
			maxActive: &maxFetchers,
			jobs: []domain.RawJob{
				// Duplicate across sources within the same run
				{URL: "https://example.com/go-sde2", Title: "Senior Go Engineer"},
				{URL: "https://example.com/backend-7", Title: "Backend Engineer"},
			},
		},
		&trackedFetcher{
			name:      "ashby",
			delay:     15 * time.Millisecond,
			active:    &activeFetchers,
			maxActive: &maxFetchers,
			jobs:      nil,
		},
		&trackedFetcher{
			name: "broken-board",
			err:  errors.New("503 service unavailable"),
		},
	}

	scorer := &stubScorer{
		scores: map[string]domain.Evaluation{
			"https://example.com/go-sde2": {
				Score: 9, IsFullTime: true, Location: "Bengaluru",
			},
			"https://example.com/contract-role": {
				Score: 9, IsFullTime: false, Location: "Remote",
			},
			"https://example.com/backend-7": {
				Score: 7, IsFullTime: true, Location: "Delhi NCR",
			},
		},
	}

	orch := pipeline.NewOrchestrator(fetchers, dedup, noopLimiter{}, scorer, bus, pipeline.Config{
		FetchConcurrency: 2,
		ScoreWorkers:     2,
		MinLogScore:      7,
		HighFitScore:     8,
	})

	stats, err := orch.Run(context.Background())
	if err != nil {
		t.Fatalf("unexpected run error: %v", err)
	}

	if stats.Unseen != 3 {
		t.Errorf("expected 3 unique unseen jobs, got %d", stats.Unseen)
	}
	if stats.Qualified != 2 {
		t.Errorf("expected 2 qualified full-time jobs, got %d", stats.Qualified)
	}
	if stats.HighFit != 1 {
		t.Errorf("expected 1 high-fit job, got %d", stats.HighFit)
	}
	if stats.Errors != 1 {
		t.Errorf("expected 1 source error counted, got %d", stats.Errors)
	}
	if !dedup.Has("https://example.com/contract-role") {
		t.Errorf("expected rejected contract role to be marked seen to avoid future LLM calls")
	}
	if dedup.flushed.Load() != 1 {
		t.Errorf("expected dedup store to flush once, got %d", dedup.flushed.Load())
	}
	if maxFetchers.Load() > 2 {
		t.Errorf("fetcher semaphore exceeded max concurrency 2: saw %d", maxFetchers.Load())
	}
	if scorer.maxActive.Load() > 2 {
		t.Errorf("scorer worker pool exceeded max concurrency 2: saw %d", scorer.maxActive.Load())
	}
	if len(scoredCh) != 2 {
		t.Errorf("expected 2 EventJobScored events, got %d", len(scoredCh))
	}
	if len(highFitCh) != 1 {
		t.Errorf("expected 1 EventHighFitFound event, got %d", len(highFitCh))
	}
}
