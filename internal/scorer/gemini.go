package scorer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

type TokenUsage struct {
	APICalls     int64
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
}

type GeminiScorer struct {
	apiKey       string
	baseURL      string
	models       []string
	client       *http.Client
	apiCalls     atomic.Int64
	inputTokens  atomic.Int64
	outputTokens atomic.Int64
	totalTokens  atomic.Int64
}

var _ domain.JobScorer = (*GeminiScorer)(nil)

func NewGeminiScorer(apiKey, baseURL string, models []string, client *http.Client) *GeminiScorer {
	if baseURL == "" {
		baseURL = "https://generativelanguage.googleapis.com"
	}
	if len(models) == 0 {
		models = []string{"gemini-2.5-flash", "gemini-2.5-flash-lite"}
	}
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	return &GeminiScorer{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		models:  models,
		client:  client,
	}
}

func (g *GeminiScorer) Usage() TokenUsage {
	return TokenUsage{
		APICalls:     g.apiCalls.Load(),
		InputTokens:  g.inputTokens.Load(),
		OutputTokens: g.outputTokens.Load(),
		TotalTokens:  g.totalTokens.Load(),
	}
}

func (g *GeminiScorer) Evaluate(ctx context.Context, job domain.RawJob) (domain.Evaluation, error) {
	if err := ctx.Err(); err != nil {
		return domain.Evaluation{}, err
	}

	if g.apiKey != "" {
		for _, modelName := range g.models {
			if ctx.Err() != nil {
				return domain.Evaluation{}, ctx.Err()
			}
			eval, err := g.evaluateWithModel(ctx, modelName, job)
			if err == nil {
				return eval, nil
			}
		}
	}

	return offlineKeywordScore(job), nil
}

func (g *GeminiScorer) evaluateWithModel(ctx context.Context, modelName string, job domain.RawJob) (domain.Evaluation, error) {
	prompt := fmt.Sprintf(`Evaluate this job opening for a Software Engineer with 3 years of experience (targeting 2-5 YOE mid-level / SDE-2 roles).
Candidate Profile:
- Experience: 3 YOE (strictly targeting 2-5 YOE SDE-1/SDE-2/Mid-level IC roles; Indian "Senior Software Engineer" roles at 3-5 YOE are valid).
- Primary Stack: Go (Golang), PostgreSQL, Redis, GraphQL, Kafka, TypeScript, React.js, Next.js, Node.js, Docker.
- Secondary Fit: Language-agnostic Backend / Distributed Systems / Platform roles (2-5 YOE) using Java, Python, C#, Kotlin, or C++ that emphasize databases, caching, queues, microservices, or API scale.
- Target Locations: Anywhere in India (all cities and states) or Remote (India/Global/APAC).
- Hard Rejections (score 1-3):
  1. Roles requiring 6+ years of experience (e.g., 6-10 YOE, 7+ YOE, 8-12 YOE) or titled Staff, Lead, Tech Lead, Architect, Principal, Manager, or SWE-3/L5+.
  2. Contract/freelance roles, internships, or fresher/0-1 YOE roles.
  3. Pure frontend Angular/PHP/WordPress, QA/SDET, mobile-only, or non-software roles.
  4. Non-remote roles outside India, or remote roles restricted to US/UK/EU/Canada/Australia.
- High Score (8-10): Full-time Backend or Full-Stack role (2-5 YOE) directly using Go, PostgreSQL, Redis, or React/Next.js/TypeScript/Node.js in India or India-eligible Remote.
- Medium Score (6-7): Full-time Backend / Distributed Systems / Platform role (2-5 YOE) in India or India-eligible Remote that is language-agnostic or uses another backend language (Java, Python, C#, Kotlin, C++) with strong backend/distributed systems work.

Company: %s
Title: %s
Listed Location: %s
Description:
%s`, job.Company, job.Title, job.Location, job.Description)

	reqBody := map[string]any{
		"contents": []map[string]any{
			{"parts": []map[string]string{{"text": prompt}}},
		},
		"generationConfig": map[string]any{
			"temperature":      0.1,
			"responseMimeType": "application/json",
			"responseSchema": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"score":        map[string]any{"type": "INTEGER"},
					"is_full_time": map[string]any{"type": "BOOLEAN"},
					"location":     map[string]any{"type": "STRING"},
					"work_mode":    map[string]any{"type": "STRING"},
					"key_stack":    map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
					"why_fit":      map[string]any{"type": "STRING"},
				},
				"required": []string{"score", "is_full_time", "location", "work_mode", "key_stack", "why_fit"},
			},
		},
	}

	raw, err := json.Marshal(reqBody)
	if err != nil {
		return domain.Evaluation{}, err
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", g.baseURL, modelName)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return domain.Evaluation{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.apiKey)

	resp, err := g.client.Do(req)
	if err != nil {
		return domain.Evaluation{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return domain.Evaluation{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return domain.Evaluation{}, fmt.Errorf("model %s HTTP %d: %s", modelName, resp.StatusCode, string(body))
	}

	var apiResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int64 `json:"promptTokenCount"`
			CandidatesTokenCount int64 `json:"candidatesTokenCount"`
			TotalTokenCount      int64 `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return domain.Evaluation{}, err
	}
	if len(apiResp.Candidates) == 0 || len(apiResp.Candidates[0].Content.Parts) == 0 {
		return domain.Evaluation{}, fmt.Errorf("empty response from %s", modelName)
	}

	g.apiCalls.Add(1)
	g.inputTokens.Add(apiResp.UsageMetadata.PromptTokenCount)
	g.outputTokens.Add(apiResp.UsageMetadata.CandidatesTokenCount)
	g.totalTokens.Add(apiResp.UsageMetadata.TotalTokenCount)

	var eval domain.Evaluation
	if err := json.Unmarshal([]byte(apiResp.Candidates[0].Content.Parts[0].Text), &eval); err != nil {
		return domain.Evaluation{}, err
	}
	return eval, nil
}

func offlineKeywordScore(job domain.RawJob) domain.Evaluation {
	titleLower := strings.ToLower(job.Title)
	corpus := strings.ToLower(job.Title + " " + job.Description)

	isFullTime := !strings.Contains(titleLower, "contract") &&
		!strings.Contains(titleLower, "freelance") &&
		!strings.Contains(titleLower, "intern") &&
		!strings.Contains(titleLower, "fresher")

	score := 4
	var matched []string

	keywords := []struct {
		label  string
		terms  []string
		weight int
	}{
		{"Go", []string{"golang", "go ", "go,", "go/"}, 2},
		{"PostgreSQL", []string{"postgres", "postgresql"}, 1},
		{"Redis", []string{"redis"}, 1},
		{"React/Next.js", []string{"react", "next.js", "nextjs", "typescript"}, 1},
		{"Backend/SDE-2", []string{"sde-2", "sde 2", "backend", "distributed", "microservices"}, 2},
		{"Infra/Messaging", []string{"docker", "kafka", "graphql"}, 1},
	}

	for _, kw := range keywords {
		for _, term := range kw.terms {
			if strings.Contains(corpus, term) {
				score += kw.weight
				matched = append(matched, kw.label)
				break
			}
		}
	}

	if score > 8 {
		score = 8
	}

	workMode := "Onsite/Hybrid"
	if strings.Contains(strings.ToLower(job.Location), "remote") {
		workMode = "Remote"
	}

	return domain.Evaluation{
		Score:      score,
		IsFullTime: isFullTime,
		Location:   job.Location,
		WorkMode:   workMode,
		KeyStack:   matched,
		WhyFit:     "Offline keyword match (Gemini API unavailable)",
	}
}
