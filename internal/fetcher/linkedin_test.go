package fetcher_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/fetcher"
)

func TestLinkedInFetcher_PaginationAndParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "seeMoreJobPostings") {
			start := r.URL.Query().Get("start")
			w.Header().Set("Content-Type", "text/html")
			if start == "0" {
				_, _ = w.Write([]byte(`
					<li>
						<div class="base-card" data-entity-urn="urn:li:jobPosting:999">
							<a class="base-card__full-link" href="https://in.linkedin.com/jobs/view/software-engineer-ii-golang-999?trk=public"></a>
							<h3 class="base-search-card__title">Software Engineer II-Golang</h3>
							<h4 class="base-search-card__subtitle">PAR Technology</h4>
							<span class="job-search-card__location">Gurugram, Haryana, India</span>
						</div>
					</li>
				`))
				return
			}
			if start == "10" {
				_, _ = w.Write([]byte(`
					<li>
						<div class="base-card" data-entity-urn="urn:li:jobPosting:1000">
							<a class="base-card__full-link" href="https://in.linkedin.com/jobs/view/backend-engineer-1000?trk=public"></a>
							<h3 class="base-search-card__title">Backend Engineer</h3>
							<h4 class="base-search-card__subtitle">Acme India</h4>
							<span class="job-search-card__location">Hyderabad, Telangana, India</span>
						</div>
					</li>
				`))
				return
			}
			return
		}

		if strings.Contains(r.URL.Path, "/jobPosting/999") {
			_, _ = w.Write([]byte(`<div class="description__text">Build Golang microservices and PostgreSQL pipelines.</div>`))
			return
		}
		if strings.Contains(r.URL.Path, "/jobPosting/1000") {
			_, _ = w.Write([]byte(`<div class="description__text">Distributed backend systems in Go and Redis.</div>`))
			return
		}
	}))
	defer srv.Close()

	lf := fetcher.NewLinkedInFetcher([]fetcher.LinkedInQuery{
		{Keywords: "Software Engineer", Location: "India", Pages: 2},
	}, nil, srv.URL, 24*time.Hour, srv.Client())

	jobs, err := lf.Fetch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("expected 2 jobs across 2 pages, got %d", len(jobs))
	}
}
