package fetcher_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/fetcher"
)

func TestPassesLocalFilter(t *testing.T) {
	cases := []struct {
		name string
		job  domain.RawJob
		want bool
	}{
		{
			name: "accepts Go backend role in Bengaluru",
			job:  domain.RawJob{Title: "Software Engineer II - Backend (Golang)", Location: "Bengaluru, India"},
			want: true,
		},
		{
			name: "accepts remote full stack role",
			job:  domain.RawJob{Title: "Full Stack Engineer", Location: "Remote"},
			want: true,
		},
		{
			name: "rejects internship",
			job:  domain.RawJob{Title: "Software Engineering Intern", Location: "Bengaluru"},
			want: false,
		},
		{
			name: "rejects principal or director roles",
			job:  domain.RawJob{Title: "Principal Backend Engineer", Location: "Gurugram"},
			want: false,
		},
		{
			name: "rejects US-only location",
			job:  domain.RawJob{Title: "Backend Engineer - Go", Location: "San Francisco, CA, United States"},
			want: false,
		},
		{
			name: "rejects non-engineering role",
			job:  domain.RawJob{Title: "Technical Recruiter", Location: "Delhi NCR"},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fetcher.PassesLocalFilter(tc.job); got != tc.want {
				t.Fatalf("PassesLocalFilter(%+v) = %v, want %v", tc.job, got, tc.want)
			}
		})
	}
}

func TestGreenhouseFetcher(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"jobs": [
				{
					"id": 101,
					"title": "Senior Backend Engineer (Go)",
					"absolute_url": "https://boards.greenhouse.io/razorpay/jobs/101",
					"content": "<p>Build distributed Go &amp; PostgreSQL services.</p>",
					"location": {"name": "Bengaluru"}
				},
				{
					"id": 102,
					"title": "Android Developer",
					"absolute_url": "https://boards.greenhouse.io/razorpay/jobs/102",
					"content": "<p>Kotlin</p>",
					"location": {"name": "Bengaluru"}
				}
			]
		}`))
	}))
	defer srv.Close()

	var f domain.JobFetcher = fetcher.NewGreenhouseFetcher("Razorpay", "razorpay", srv.URL, srv.Client())
	jobs, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 filtered job, got %d", len(jobs))
	}
	if jobs[0].Title != "Senior Backend Engineer (Go)" || jobs[0].Source != "greenhouse" {
		t.Fatalf("unexpected job fields: %+v", jobs[0])
	}
	if jobs[0].Description != "Build distributed Go & PostgreSQL services." {
		t.Fatalf("expected sanitized HTML description, got %q", jobs[0].Description)
	}
}

func TestLeverFetcher(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"id": "lv-9",
				"text": "SDE-2 Backend",
				"hostedUrl": "https://jobs.lever.co/cred/lv-9",
				"descriptionPlain": "High throughput Redis and Go systems",
				"categories": {"location": "Bengaluru", "commitment": "Full-time"}
			}
		]`))
	}))
	defer srv.Close()

	var f domain.JobFetcher = fetcher.NewLeverFetcher("CRED", "cred", srv.URL, srv.Client())
	jobs, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Company != "CRED" {
		t.Fatalf("unexpected jobs: %+v", jobs)
	}
}

func TestAshbyFetcher(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"jobs": [
				{
					"id": "ab-7",
					"title": "Software Engineer, Platform",
					"jobUrl": "https://jobs.ashbyhq.com/cyberhaven/ab-7",
					"location": "Bengaluru, India",
					"descriptionPlain": "Distributed systems in Golang"
				}
			]
		}`))
	}))
	defer srv.Close()

	var f domain.JobFetcher = fetcher.NewAshbyFetcher("Cyberhaven", "cyberhaven", srv.URL, srv.Client())
	jobs, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Source != "ashby" {
		t.Fatalf("unexpected jobs: %+v", jobs)
	}
}
