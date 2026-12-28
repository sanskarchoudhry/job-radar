package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/config"
	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/fetcher"
	"github.com/sanskarchoudhry/job-radar/internal/limiter"
	"github.com/sanskarchoudhry/job-radar/internal/notifier"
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
	since := flag.Duration("since", 2*time.Hour, "only fetch jobs posted within this window (e.g. 1h, 2h, 24h, 0 for all)")
	flag.Parse()

	if err := config.LoadDotEnv(".env"); err != nil {
		log.Printf("[warn] load .env: %v\n", err)
	}

	apiKey := os.Getenv("GEMINI_API_KEY")
	if apiKey == "" {
		log.Println("[warn] GEMINI_API_KEY not set; falling back to offline keyword scoring")
	}

	phoneNotifier := notifier.NewNtfyNotifier("", os.Getenv("NTFY_TOPIC"), nil)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var sheetsSink *sink.GoogleSheetsSink
	if sheetID := os.Getenv("GOOGLE_SHEETS_ID"); sheetID != "" {
		if os.Getenv("GOOGLE_APPLICATION_CREDENTIALS") == "" {
			if _, err := os.Stat("google-credentials.json"); err == nil {
				_ = os.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "google-credentials.json")
			}
		}
		var err error
		sheetsSink, err = sink.NewGoogleSheetsSink(ctx, sheetID, os.Getenv("GOOGLE_SHEETS_TAB"))
		if err != nil {
			log.Printf("[warn] google sheets disabled: %v\n", err)
		} else if err := sheetsSink.EnsureHeaders(ctx); err != nil {
			log.Printf("[warn] google sheets disabled: %v\n", err)
			sheetsSink = nil
		}
	}

	dedup, err := store.NewFileDedupStore("seen.json")
	if err != nil {
		log.Fatalf("init dedup store: %v", err)
	}

	fetchers, err := buildFetchers("companies.json", dedup, *since)
	if err != nil {
		log.Fatalf("load fetchers: %v", err)
	}

	bus := pubsub.NewChannelBus()
	scoredCh, unsubScored := bus.Subscribe(domain.EventJobScored, 64)
	highFitCh, unsubHighFit := bus.Subscribe(domain.EventHighFitFound, 32)

	var subWG sync.WaitGroup

	// Subscriber 1: Persist qualifying roles to local Excel + Google Sheets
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
			} else {
				fmt.Printf("Logged %d qualifying roles to jobs_tracker.xlsx\n", len(batch))
			}

			if sheetsSink != nil {
				syncCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				if err := sheetsSink.AppendJobs(syncCtx, batch); err != nil {
					log.Printf("[warn] write google sheets: %v\n", err)
				} else {
					fmt.Printf("Synced %d qualifying roles to Google Sheets\n", len(batch))
				}
			}
		}
	}()

	// Subscriber 2: Desktop banner + instant phone push with clickable Apply Now button
	subWG.Add(1)
	go func() {
		defer subWG.Done()
		highCount := 0
		for ev := range highFitCh {
			highCount++
			if phoneNotifier.Enabled() {
				if err := phoneNotifier.Notify(context.Background(), ev.Job); err != nil {
					log.Printf("[warn] ntfy push failed: %v\n", err)
				}
			}
		}
		if highCount > 0 {
			msg := fmt.Sprintf("%d new high-fit roles logged to tracker", highCount)
			_ = exec.Command("notify-send", "Job Radar", msg).Run()
		}
	}()

	rateLimiter := limiter.NewTokenBucket(1, 11.0/60.0)
	aiScorer := scorer.NewGeminiScorer(apiKey, "", nil, nil)
	resumePath := os.Getenv("RESUME_PATH")
	if resumePath == "" {
		resumePath = "resume.txt"
	}
	if data, err := os.ReadFile(resumePath); err == nil {
		aiScorer.SetResume(string(data))
		fmt.Printf("Loaded resume context from %s (%d bytes)\n", resumePath, len(data))
	} else if !os.IsNotExist(err) {
		log.Printf("[warn] read resume %s: %v\n", resumePath, err)
	} else {
		log.Printf("[warn] %s not found; using built-in profile summary\n", resumePath)
	}

	orch := pipeline.NewOrchestrator(fetchers, dedup, rateLimiter, aiScorer, bus, pipeline.Config{
		FetchConcurrency: 5,
		ScoreWorkers:     2,
		MinLogScore:      6,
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

	usage := aiScorer.Usage()
	fmt.Printf("[%s] Done in %s (window=%s) | fetched=%d unseen=%d qualified=%d high_fit=%d errors=%d | llm_calls=%d tokens=%d (in=%d out=%d)\n",
		time.Now().Format("15:04"),
		time.Since(start).Round(time.Millisecond),
		*since,
		stats.Fetched, stats.Unseen, stats.Qualified, stats.HighFit, stats.Errors,
		usage.APICalls, usage.TotalTokens, usage.InputTokens, usage.OutputTokens,
	)
}

func buildFetchers(path string, dedup domain.DedupRepository, maxAge time.Duration) ([]domain.JobFetcher, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var targets []companyConfig
	if err := json.Unmarshal(data, &targets); err != nil {
		return nil, err
	}

	var fetchers []domain.JobFetcher
	var ripplingBoards []fetcher.RipplingBoard
	var workableBoards []fetcher.WorkableBoard

	for _, t := range targets {
		switch strings.ToLower(t.ATS) {
		case "greenhouse":
			fetchers = append(fetchers, fetcher.NewGreenhouseFetcher(t.Name, t.Slug, "", maxAge, nil))
		case "lever":
			fetchers = append(fetchers, fetcher.NewLeverFetcher(t.Name, t.Slug, "", maxAge, nil))
		case "ashby":
			fetchers = append(fetchers, fetcher.NewAshbyFetcher(t.Name, t.Slug, "", maxAge, nil))
		case "workday":
			fetchers = append(fetchers, fetcher.NewWorkdayFetcher(t.Name, t.Host, t.Slug, t.Site, maxAge, nil))
		case "rippling":
			ripplingBoards = append(ripplingBoards, fetcher.RipplingBoard{Company: t.Name, Slug: t.Slug})
		case "workable":
			workableBoards = append(workableBoards, fetcher.WorkableBoard{Company: t.Name, Slug: t.Slug})
		}
	}

	// Date-only boards (Amazon, Workable, Rippling) parse dates at 00:00 UTC;
	// keep a 36h floor for positive -since windows and rely on seen.json for dedup.
	boardMaxAge := maxAge
	if boardMaxAge > 0 && boardMaxAge < 36*time.Hour {
		boardMaxAge = 36 * time.Hour
	}

	if len(ripplingBoards) > 0 {
		fetchers = append(fetchers, fetcher.NewRipplingFetcher(ripplingBoards, dedup, boardMaxAge, nil))
	}
	if len(workableBoards) > 0 {
		fetchers = append(fetchers, fetcher.NewWorkableFetcher(workableBoards, dedup, boardMaxAge, nil))
	}
	fetchers = append(fetchers, fetcher.NewAmazonFetcher([]string{"software-development"}, dedup, boardMaxAge, nil))

	allLinkedInQueries := []fetcher.LinkedInQuery{
		{Keywords: "Software Engineer", Location: "India", Pages: 1},
		{Keywords: "Backend Engineer", Location: "India", Pages: 1},
		{Keywords: "Full Stack", Location: "India", Pages: 1},
		{Keywords: "Fullstack", Location: "India", Pages: 1},
		{Keywords: "Golang", Location: "India", Pages: 1},
		{Keywords: "SDE 2 OR SDE II", Location: "India", Pages: 1},
		{Keywords: "Node.js React", Location: "India", Pages: 1},
		{Keywords: "Software Developer", Location: "India", Pages: 1},
	}
	// Rotate 2 disjoint queries per 30-min slot so all 8 run every 2h (inside -since 4h).
	// Adding 600s centers :01/:31 cron triggers inside each 30-min bucket against drift.
	slot := int(((time.Now().UTC().Unix() + 600) / 1800) % int64(len(allLinkedInQueries)/2))
	startIdx := slot * 2
	selectedQueries := []fetcher.LinkedInQuery{
		allLinkedInQueries[startIdx],
		allLinkedInQueries[(startIdx+1)%len(allLinkedInQueries)],
	}
	fmt.Printf("LinkedIn queries (slot %d): %q, %q\n", slot, selectedQueries[0].Keywords, selectedQueries[1].Keywords)
	fetchers = append(fetchers, fetcher.NewLinkedInFetcher(selectedQueries, dedup, "", maxAge, nil))

	return fetchers, nil
}
