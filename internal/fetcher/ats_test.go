package fetcher_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
			name: "accepts Go backend role anywhere in India (Jaipur, Pune, Chennai, Hyderabad)",
			job:  domain.RawJob{Title: "Software Engineer II - Golang", Location: "Jaipur, Rajasthan, India"},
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
			name: "rejects staff, lead, principal, or SWE-3 roles",
			job:  domain.RawJob{Title: "Staff Software Engineer - Backend", Location: "Bengaluru, India"},
			want: false,
		},
		{
			name: "rejects Lead role",
			job:  domain.RawJob{Title: "Lead Software Engineer", Location: "Chennai, India"},
			want: false,
		},
		{
			name: "rejects non-India ATS cities like Dublin or Prague",
			job:  domain.RawJob{Title: "Software Engineer", Location: "Dublin, Ireland"},
			want: false,
		},
		{
			name: "rejects US remote role",
			job:  domain.RawJob{Title: "Software Engineer", Location: "Remote - US"},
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

func TestGreenhouseFetcher_AgeWindow(t *testing.T) {
	freshTS := time.Now().UTC().Add(-30 * time.Minute).Format(time.RFC3339)
	staleTS := time.Now().UTC().Add(-5 * time.Hour).Format(time.RFC3339)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"jobs": [
				{
					"id": 101,
					"title": "Backend Engineer (Go)",
					"absolute_url": "https://boards.greenhouse.io/razorpay/jobs/101",
					"content": "<p>Build distributed Go &amp; PostgreSQL services.</p>",
					"first_published": %q,
					"location": {"name": "Bengaluru"}
				},
				{
					"id": 102,
					"title": "Backend Engineer (Go)",
					"absolute_url": "https://boards.greenhouse.io/razorpay/jobs/102",
					"content": "<p>Older posting</p>",
					"first_published": %q,
					"location": {"name": "Bengaluru"}
				}
			]
		}`, freshTS, staleTS)
	}))
	defer srv.Close()

	var f domain.JobFetcher = fetcher.NewGreenhouseFetcher("Razorpay", "razorpay", srv.URL, 2*time.Hour, srv.Client())
	jobs, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 1 || jobs[0].ID != "gh-101" {
		t.Fatalf("expected only job posted within 2h, got %+v", jobs)
	}
}

func TestLeverFetcher_AgeWindow(t *testing.T) {
	freshMs := time.Now().UTC().Add(-45 * time.Minute).UnixMilli()
	staleMs := time.Now().UTC().Add(-4 * time.Hour).UnixMilli()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `[
			{
				"id": "lv-9",
				"text": "SDE-2 Backend",
				"hostedUrl": "https://jobs.lever.co/cred/lv-9",
				"descriptionPlain": "High throughput Redis and Go systems",
				"createdAt": %d,
				"categories": {"location": "Bengaluru"}
			},
			{
				"id": "lv-old",
				"text": "SDE-2 Backend",
				"hostedUrl": "https://jobs.lever.co/cred/lv-old",
				"descriptionPlain": "Old role",
				"createdAt": %d,
				"categories": {"location": "Bengaluru"}
			}
		]`, freshMs, staleMs)
	}))
	defer srv.Close()

	var f domain.JobFetcher = fetcher.NewLeverFetcher("CRED", "cred", srv.URL, 2*time.Hour, srv.Client())
	jobs, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 1 || jobs[0].ID != "lv-lv-9" {
		t.Fatalf("expected only fresh Lever posting, got %+v", jobs)
	}
}

func TestAshbyFetcher_AgeWindow(t *testing.T) {
	freshTS := time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"jobs": [
				{
					"id": "ab-7",
					"title": "Software Engineer, Platform",
					"jobUrl": "https://jobs.ashbyhq.com/cyberhaven/ab-7",
					"location": "Bengaluru, India",
					"publishedAt": %q,
					"descriptionPlain": "Distributed systems in Golang"
				}
			]
		}`, freshTS)
	}))
	defer srv.Close()

	var f domain.JobFetcher = fetcher.NewAshbyFetcher("Cyberhaven", "cyberhaven", srv.URL, 2*time.Hour, srv.Client())
	jobs, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Source != "ashby" {
		t.Fatalf("unexpected jobs: %+v", jobs)
	}
}
