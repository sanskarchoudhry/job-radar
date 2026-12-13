package notifier_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/notifier"
)

func TestNtfyNotifier_Notify(t *testing.T) {
	var gotPath, gotTitle, gotClick, gotActions, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotTitle = r.Header.Get("Title")
		gotClick = r.Header.Get("Click")
		gotActions = r.Header.Get("Actions")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := notifier.NewNtfyNotifier(srv.URL, "sanskar-secret-topic", srv.Client())
	job := domain.ScoredJob{
		RawJob: domain.RawJob{
			Company: "PAR Technology",
			Title:   "Software Engineer II-Golang",
			URL:     "https://jobs.ashbyhq.com/par/123",
		},
		Eval: domain.Evaluation{
			Score:    9,
			Location: "Gurugram",
			WorkMode: "Hybrid",
			KeyStack: []string{"Go", "PostgreSQL", "Redis"},
			WhyFit:   "Direct SDE-2 Golang backend role.",
		},
	}

	if err := n.Notify(context.Background(), job); err != nil {
		t.Fatalf("unexpected notify error: %v", err)
	}

	if gotPath != "/sanskar-secret-topic" {
		t.Errorf("path = %q, want /sanskar-secret-topic", gotPath)
	}
	if !strings.Contains(gotTitle, "[9/10] PAR Technology") {
		t.Errorf("unexpected Title header: %q", gotTitle)
	}
	if gotClick != job.URL {
		t.Errorf("Click header = %q, want %q", gotClick, job.URL)
	}
	if gotActions != "view, Apply Now, https://jobs.ashbyhq.com/par/123" {
		t.Errorf("Actions header = %q", gotActions)
	}
	if !strings.Contains(gotBody, "Go, PostgreSQL, Redis") || !strings.Contains(gotBody, job.URL) {
		t.Errorf("unexpected body: %q", gotBody)
	}
}
