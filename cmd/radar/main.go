package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/fetcher"
	"github.com/sanskarchoudhry/job-radar/internal/limiter"
	"github.com/sanskarchoudhry/job-radar/internal/pipeline"
	"github.com/sanskarchoudhry/job-radar/internal/pubsub"
	"github.com/sanskarchoudhry/job-radar/internal/scorer"
	"github.com/sanskarchoudhry/job-radar/internal/sink"
	"github.com/sanskarchoudhry/job-radar/internal/store"
)

type companyConfig struct {
	Name string `json:"name"`
	ATS  string `json:"ats"`
	Slug string `json:"slug"`
	Host string `json:"host"`
	Site string `json:"site"`
}

func main() {
	apiKey := os.Getenv("GEMINI_API_KEY")
	if apiKey == "" {
		log.Println("[warn] GEMINI_API_KEY not set; falling back to offline keyword scoring")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dedup, err := store.NewFileDedupStore("seen.json")
	if err != nil {
		log.Fatalf("init dedup store: %v", err)
	}

	fetchers, err := buildFetchers("companies.json", dedup)
	if err != nil {
		log.Fatalf("load fetchers: %v", err)
	}

	bus := pubsub.NewChannelBus()
	scoredCh, unsubScored := bus.Subscribe(domain.EventJobScored, 64)
	highFitCh, unsubHighFit := bus.Subscribe(domain.EventHighFitFound, 32)

	var subWG sync.WaitGroup

	// Subscriber 1: Persist qualified roles to Excel
	subWG.Add(1)
	go func() {
		defer subWG.Done()
		var batch []domain.ScoredJob
		for ev := range scoredCh {
			batch = append(batch, ev.Job)
			fmt.Printf("[+%d/10] %s | %s (%s)\n", ev.Job.Eval.Score, ev.Job.Company, ev.Job.Title, ev.Job.Eval.Location)
		}
		if len(batch) > 0 {
			if err := sink.AppendJobs("jobs_tracker.xlsx", batch); err != nil {
				log.Printf("[error] write jobs_tracker.xlsx: %v\n", err)
				return
			}
			fmt.Printf("Logged %d qualifying roles to jobs_tracker.xlsx\n", len(batch))
		}
	}()

	// Subscriber 2: GNOME desktop alert for >= 8/10 matches
	subWG.Add(1)
	go func() {
		defer subWG.Done()
		highCount := 0
		for range highFitCh {
			highCount++
		}
		if highCount > 0 {
			msg := fmt.Sprintf("%d new high-fit roles logged to jobs_tracker.xlsx", highCount)
			_ = exec.Command("notify-send", "Job Radar", msg).Run()
		}
	}()

	// ~13 RPM with burst 1 keeps free-tier Gemini well inside quota
	rateLimiter := limiter.NewTokenBucket(1, 13.0/60.0)
	aiScorer := scorer.NewGeminiScorer(apiKey, "", nil, nil)

	orch := pipeline.NewOrchestrator(fetchers, dedup, rateLimiter, aiScorer, bus, pipeline.Config{
		FetchConcurrency: 5,
		ScoreWorkers:     3,
		MinLogScore:      7,
		HighFitScore:     8,
	})

	start := time.Now()
	stats, err := orch.Run(ctx)

	unsubScored()
	unsubHighFit()
	bus.Close()
	subWG.Wait()

	if err != nil {
		log.Fatalf("pipeline run failed: %v", err)
	}

	fmt.Printf("[%s] Done in %s | fetched=%d unseen=%d qualified=%d high_fit=%d errors=%d\n",
		time.Now().Format("15:04"),
		time.Since(start).Round(time.Millisecond),
		stats.Fetched, stats.Unseen, stats.Qualified, stats.HighFit, stats.Errors,
	)
}

func buildFetchers(path string, dedup domain.DedupRepository) ([]domain.JobFetcher, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var targets []companyConfig
	if err := json.Unmarshal(data, &targets); err != nil {
		return nil, err
	}

	var fetchers []domain.JobFetcher
	for _, t := range targets {
		switch strings.ToLower(t.ATS) {
		case "greenhouse":
			fetchers = append(fetchers, fetcher.NewGreenhouseFetcher(t.Name, t.Slug, "", nil))
		case "lever":
			fetchers = append(fetchers, fetcher.NewLeverFetcher(t.Name, t.Slug, "", nil))
		case "ashby":
			fetchers = append(fetchers, fetcher.NewAshbyFetcher(t.Name, t.Slug, "", nil))
		case "workday":
			fetchers = append(fetchers, fetcher.NewWorkdayFetcher(t.Name, t.Host, t.Slug, t.Site, nil))
		}
	}

	// Add LinkedIn past-hour guest search for Bengaluru and Delhi NCR
	fetchers = append(fetchers, fetcher.NewLinkedInFetcher([]fetcher.LinkedInQuery{
		{Keywords: "Golang OR Backend Software Engineer", Location: "Bengaluru"},
		{Keywords: "Golang OR Backend Software Engineer", Location: "Delhi NCR"},
	}, dedup, "", nil))

	return fetchers, nil
}
