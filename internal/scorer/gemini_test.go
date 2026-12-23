package scorer_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/scorer"
)

func TestResilientGeminiScorer(t *testing.T) {
	t.Run("parses structured JSON evaluation from primary model", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("x-goog-api-key") != "test-key" {
				t.Errorf("missing or wrong api key header")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"candidates": [{
					"content": {
						"parts": [{
							"text": "{\"score\":9,\"is_full_time\":true,\"location\":\"Bengaluru\",\"work_mode\":\"Hybrid\",\"key_stack\":[\"Go\",\"PostgreSQL\",\"Redis\"],\"why_fit\":\"Strong Go and distributed backend alignment.\"}"
						}]
					}
				}]
			}`))
		}))
		defer srv.Close()

		var s domain.JobScorer = scorer.NewGeminiScorer("test-key", srv.URL, []string{"gemini-2.5-flash"}, srv.Client())
		eval, err := s.Evaluate(context.Background(), domain.RawJob{
			Company: "Razorpay", Title: "SDE-2 Backend", Description: "Go, Postgres, Redis",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if eval.Score != 9 || !eval.IsFullTime || len(eval.KeyStack) != 3 {
			t.Fatalf("unexpected evaluation: %+v", eval)
		}
	})

	t.Run("falls back to secondary model when primary returns 429", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if strings.Contains(r.URL.Path, "gemini-2.5-flash:") {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"quota exceeded"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"candidates": [{
					"content": {
						"parts": [{
							"text": "{\"score\":8,\"is_full_time\":true,\"location\":\"Remote\",\"work_mode\":\"Remote\",\"key_stack\":[\"Golang\"],\"why_fit\":\"Matched via fallback model.\"}"
						}]
					}
				}]
			}`))
		}))
		defer srv.Close()

		s := scorer.NewGeminiScorer("test-key", srv.URL, []string{"gemini-2.5-flash", "gemini-2.5-flash-lite"}, srv.Client())
		eval, err := s.Evaluate(context.Background(), domain.RawJob{Title: "Go Engineer"})
		if err != nil {
			t.Fatalf("expected fallback to succeed, got error: %v", err)
		}
		if calls.Load() != 2 || eval.Score != 8 {
			t.Fatalf("expected 2 calls and score 8, got calls=%d eval=%+v", calls.Load(), eval)
		}
	})

	t.Run("uses deterministic offline keyword scorer when all API models fail", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		s := scorer.NewGeminiScorer("test-key", srv.URL, []string{"gemini-2.5-flash"}, srv.Client())
		eval, err := s.Evaluate(context.Background(), domain.RawJob{
			Title:       "SDE-2 Backend Engineer",
			Location:    "Bengaluru",
			Description: "Looking for Golang, PostgreSQL, Redis, and Docker experience.",
		})
		if err != nil {
			t.Fatalf("expected offline keyword fallback instead of error, got: %v", err)
		}
		if eval.Score < 1 || eval.Score > 5 || !eval.IsFullTime {
			t.Fatalf("expected offline scorer to cap fallback score at 5, got %+v", eval)
		}
	})
}
