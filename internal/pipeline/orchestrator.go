package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

type Config struct {
	FetchConcurrency int
	ScoreWorkers     int
	MinLogScore      int
	HighFitScore     int
}

type RunStats struct {
	Fetched   int
	Unseen    int
	Qualified int
	HighFit   int
	Errors    int
}

type Orchestrator struct {
	fetchers []domain.JobFetcher
	dedup    domain.DedupRepository
	limiter  domain.RateLimiter
	scorer   domain.JobScorer
	bus      domain.Publisher
	cfg      Config
}

func NewOrchestrator(
	fetchers []domain.JobFetcher,
	dedup domain.DedupRepository,
	limiter domain.RateLimiter,
	scorer domain.JobScorer,
	bus domain.Publisher,
	cfg Config,
) *Orchestrator {
	if cfg.FetchConcurrency < 1 {
		cfg.FetchConcurrency = 5
	}
	if cfg.ScoreWorkers < 1 {
		cfg.ScoreWorkers = 3
	}
	if cfg.MinLogScore < 1 {
		cfg.MinLogScore = 7
	}
	if cfg.HighFitScore < 1 {
		cfg.HighFitScore = 8
	}
	return &Orchestrator{
		fetchers: fetchers,
		dedup:    dedup,
		limiter:  limiter,
		scorer:   scorer,
		bus:      bus,
		cfg:      cfg,
	}
}

func (o *Orchestrator) Run(ctx context.Context) (RunStats, error) {
	var stats RunStats

	rawJobs, fetchErrs := o.fetchAll(ctx)
	stats.Fetched = len(rawJobs)
	stats.Errors += fetchErrs

	seenInRun := make(map[string]struct{}, len(rawJobs))
	var unseen []domain.RawJob
	for _, job := range rawJobs {
		if job.URL == "" || o.dedup.Has(job.URL) {
			continue
		}
		if _, dup := seenInRun[job.URL]; dup {
			continue
		}
		seenInRun[job.URL] = struct{}{}
		unseen = append(unseen, job)
	}
	stats.Unseen = len(unseen)

	if len(unseen) > 0 {
		qualified, highFit, scoreErrs := o.scoreAndPublish(ctx, unseen)
		stats.Qualified = qualified
		stats.HighFit = highFit
		stats.Errors += scoreErrs
	}

	if err := o.dedup.Flush(); err != nil {
		return stats, fmt.Errorf("flush dedup store: %w", err)
	}
	return stats, nil
}

func (o *Orchestrator) fetchAll(ctx context.Context) ([]domain.RawJob, int) {
	sem := make(chan struct{}, o.cfg.FetchConcurrency)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		allJobs  []domain.RawJob
		errCount int
	)

	for _, f := range o.fetchers {
		wg.Add(1)
		go func(fetcher domain.JobFetcher) {
			defer wg.Done()

			select {
			case <-ctx.Done():
				return
			case sem <- struct{}{}:
				defer func() { <-sem }()
			}

			jobs, err := fetcher.Fetch(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				slog.Warn("fetcher failed", "source", fetcher.Name(), "err", err)
				errCount++
				return
			}
			allJobs = append(allJobs, jobs...)
		}(f)
	}

	wg.Wait()
	return allJobs, errCount
}

func (o *Orchestrator) scoreAndPublish(ctx context.Context, jobs []domain.RawJob) (int, int, int) {
	jobsCh := make(chan domain.RawJob, len(jobs))
	for _, j := range jobs {
		jobsCh <- j
	}
	close(jobsCh)

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		qualified int
		highFit   int
		errCount  int
	)

	for i := 0; i < o.cfg.ScoreWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobsCh {
				if err := o.limiter.Wait(ctx); err != nil {
					return
				}

				eval, err := o.scorer.Evaluate(ctx, job)
				if err != nil {
					slog.Warn("scorer failed", "company", job.Company, "title", job.Title, "err", err)
					mu.Lock()
					errCount++
					mu.Unlock()
					continue
				}

				o.dedup.Mark(job.URL)

				if !eval.IsFullTime || eval.Score < o.cfg.MinLogScore {
					fmt.Printf("[-%d/10] %s | %s (%s)\n", eval.Score, job.Company, job.Title, eval.WhyFit)
					continue
				}

				scored := domain.ScoredJob{RawJob: job, Eval: eval}
				now := time.Now().UTC()

				if err := o.bus.Publish(ctx, domain.Event{
					Type:      domain.EventJobScored,
					Timestamp: now,
					Job:       scored,
				}); err != nil {
					mu.Lock()
					errCount++
					mu.Unlock()
					continue
				}

				isHigh := eval.Score >= o.cfg.HighFitScore
				if isHigh {
					_ = o.bus.Publish(ctx, domain.Event{
						Type:      domain.EventHighFitFound,
						Timestamp: now,
						Job:       scored,
					})
				}

				mu.Lock()
				qualified++
				if isHigh {
					highFit++
				}
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	return qualified, highFit, errCount
}
