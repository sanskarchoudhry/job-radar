package scorer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"github.com/sanskarchoudhry/job-radar/internal/scorer"
)

func newPolicyMockServer(t *testing.T, evalPayload map[string]any, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
			return
		}
		inner, _ := json.Marshal(evalPayload)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]string{{"text": string(inner)}}}},
			},
		})
	}))
}

func TestScorePolicyGuardrails(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		job      domain.RawJob
		llmReply map[string]any
		wantMin  int
		wantMax  int
	}{
		{
			name:   "caps 4-5+ years below MinLogScore even if Gemini returns 8",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "ScaleCo",
				Title:       "Backend Engineer",
				Location:    "Bengaluru, India",
				Description: "Looking for 4-5+ years of Go and PostgreSQL experience.",
			},
			llmReply: map[string]any{
				"min_yoe": 4, "max_yoe": 5,
				"primary_languages":         []string{"Go"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Bengaluru", "work_mode": "Hybrid",
				"key_stack": []string{"Go", "PostgreSQL"}, "why_fit": "Go backend", "score": 8,
			},
			wantMin: 1, wantMax: 5,
		},
		{
			name:   "catches 4-5+ YOE via regex when Gemini returns -1",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "ScaleCo",
				Title:       "Software Engineer",
				Location:    "Pune, India",
				Description: "Required: 4-5+ YOE building Go microservices.",
			},
			llmReply: map[string]any{
				"min_yoe": -1, "max_yoe": -1,
				"primary_languages":         []string{"Go"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Pune", "work_mode": "Hybrid",
				"key_stack": []string{"Go"}, "why_fit": "Microservices", "score": 8,
			},
			wantMin: 1, wantMax: 5,
		},
		{
			name:   "rejects 10+ years' experience even if next sentence says preferred",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "BigCorp",
				Title:       "Software Engineer",
				Location:    "Hyderabad, India",
				Description: "10+ years' experience building APIs. Kubernetes preferred.",
			},
			llmReply: map[string]any{
				"min_yoe": -1, "max_yoe": -1,
				"primary_languages":         []string{"Go"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Hyderabad", "work_mode": "On-site",
				"key_stack": []string{"Go"}, "why_fit": "APIs", "score": 8,
			},
			wantMin: 1, wantMax: 2,
		},
		{
			name:   "rejects 10+ YOE even if Gemini misses it",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "LegacyCorp",
				Title:       "Backend Engineer",
				Location:    "Chennai, India",
				Description: "Experience: 10+ YOE in distributed systems.",
			},
			llmReply: map[string]any{
				"min_yoe": -1, "max_yoe": -1,
				"primary_languages":         []string{"Go"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Chennai", "work_mode": "On-site",
				"key_stack": []string{"Go"}, "why_fit": "Systems", "score": 8,
			},
			wantMin: 1, wantMax: 2,
		},
		{
			name:   "rejects CrowdStrike C++ 5+ YOE",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "CrowdStrike",
				Title:       "Software Engineer - C++",
				Location:    "Pune, India",
				Description: "5+ years building distributed C++ systems.",
			},
			llmReply: map[string]any{
				"min_yoe": 5, "max_yoe": -1,
				"primary_languages":         []string{"C++"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Pune", "work_mode": "Hybrid",
				"key_stack": []string{"C++"}, "why_fit": "Distributed systems", "score": 9,
			},
			wantMin: 1, wantMax: 2,
		},
		{
			name:   "ignores company boilerplate 20+ years and keeps 2-4 YOE Go match",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "CloudCo",
				Title:       "SDE-2 Backend",
				Location:    "Gurugram, India",
				Description: "Serving customers for 20+ years in fintech. We need 2-4 years building Go services with PostgreSQL and Redis.",
			},
			llmReply: map[string]any{
				"min_yoe": 2, "max_yoe": 4,
				"primary_languages":         []string{"Go", "PostgreSQL"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Gurugram", "work_mode": "Hybrid",
				"key_stack": []string{"Go", "PostgreSQL", "Redis"}, "why_fit": "Exact stack match", "score": 9,
			},
			wantMin: 9, wantMax: 9,
		},
		{
			name:   "caps 3-7 YOE Go role at 6 (sheet only, no 8/10 alert)",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "FlexCo",
				Title:       "Backend Engineer",
				Location:    "Bengaluru, India",
				Description: "3-7 years building Go services.",
			},
			llmReply: map[string]any{
				"min_yoe": 3, "max_yoe": 7,
				"primary_languages":         []string{"Go"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Bengaluru", "work_mode": "Hybrid",
				"key_stack": []string{"Go"}, "why_fit": "Go", "score": 9,
			},
			wantMin: 6, wantMax: 6,
		},
		{
			name:   "caps 2-3 YOE Java backend at 6",
			status: http.StatusOK,
			job: domain.RawJob{
				Company:     "Acme",
				Title:       "Backend Engineer",
				Location:    "Bengaluru, India",
				Description: "2-3 years building distributed Java services with Kafka and PostgreSQL.",
			},
			llmReply: map[string]any{
				"min_yoe": 2, "max_yoe": 3,
				"primary_languages":         []string{"Java"},
				"is_backend_or_distributed": true,
				"is_full_time":              true,
				"location":                  "Bengaluru", "work_mode": "Hybrid",
				"key_stack": []string{"Java", "Kafka", "PostgreSQL"}, "why_fit": "Solid backend", "score": 8,
			},
			wantMin: 6, wantMax: 6,
		},
		{
			name:   "offline fallback rejects 10+ YOE and caps 2-4 YOE Go at 5",
			status: http.StatusTooManyRequests,
			job: domain.RawJob{
				Company:     "CloudCo",
				Title:       "Software Engineer",
				Location:    "Bengaluru, India",
				Description: "2-4 years building Go, PostgreSQL, Redis, Docker, Kafka, React microservices.",
			},
			wantMin: 1, wantMax: 5,
		},
		{
			name:   "offline fallback rejects 10+ YOE on 429",
			status: http.StatusTooManyRequests,
			job: domain.RawJob{
				Company:     "LegacyCorp",
				Title:       "Software Engineer",
				Location:    "Chennai, India",
				Description: "Looking for 10+ years of experience with Go, PostgreSQL, Redis, Docker, and Kafka.",
			},
			wantMin: 1, wantMax: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newPolicyMockServer(t, tc.llmReply, tc.status)
			defer srv.Close()

			sc := scorer.NewGeminiScorer("test-key", srv.URL, []string{"gemini-2.5-flash"}, srv.Client())
			got, err := sc.Evaluate(context.Background(), tc.job)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Score < tc.wantMin || got.Score > tc.wantMax {
				t.Fatalf("score = %d, want [%d, %d] (why=%q)", got.Score, tc.wantMin, tc.wantMax, got.WhyFit)
			}
		})
	}
}
