package scorer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

var (
	offlineGoCaseRe = regexp.MustCompile(`(?i:\bgolang\b)|\bGo\b`)
	offlineGoRoleRe = regexp.MustCompile(`(?i)\bgo\s+(?:developer|engineer|backend|services?|microservices?|apis?|lang)\b`)
	offlineWordRe   = map[string]*regexp.Regexp{
		"PostgreSQL":      regexp.MustCompile(`(?i)\bpostgres(?:ql)?\b`),
		"Redis":           regexp.MustCompile(`(?i)\bredis\b`),
		"React/Next.js":   regexp.MustCompile(`(?i)\b(?:react(?:\.js)?|next(?:\.js|js)?|typescript)\b`),
		"Backend/SDE-2":   regexp.MustCompile(`(?i)\b(?:sde[- ]?2|sde[- ]?ii|backend|back-end|distributed|microservices)\b`),
		"Infra/Messaging": regexp.MustCompile(`(?i)\b(?:docker|kafka|graphql)\b`),
	}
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
	resume       string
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
		models = []string{"gemini-3.5-flash-lite"}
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

// SetResume configures the candidate resume sent to Gemini.
// Call during startup before concurrent Evaluate calls.
func (g *GeminiScorer) SetResume(resume string) {
	g.resume = strings.TrimSpace(resume)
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
			for attempt := 0; attempt < 3; attempt++ {
				if ctx.Err() != nil {
					return domain.Evaluation{}, ctx.Err()
				}
				eval, err := g.evaluateWithModel(ctx, modelName, job)
				if err == nil {
					return eval, nil
				}
				log.Printf("[warn] scorer model %s failed for %q (attempt %d/3): %v\n", modelName, job.Title, attempt+1, err)

				var statusErr *httpStatusError
				var netErr net.Error
				retryable503 := errors.As(err, &statusErr) && statusErr.status == http.StatusServiceUnavailable
				retryableTimeout := (errors.As(err, &netErr) && netErr.Timeout()) || errors.Is(err, context.DeadlineExceeded)
				if (!retryable503 && !retryableTimeout) || ctx.Err() != nil || attempt == 2 {
					break
				}
				timer := time.NewTimer(time.Duration(attempt+1) * 2 * time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return domain.Evaluation{}, ctx.Err()
				case <-timer.C:
				}
			}
		}
	}

	return offlineKeywordScore(job), nil
}

func (g *GeminiScorer) evaluateWithModel(ctx context.Context, modelName string, job domain.RawJob) (domain.Evaluation, error) {
	candidateBlock := g.resume
	if candidateBlock == "" {
		candidateBlock = "Software Engineer (~3 YOE). Production stack: Go (Golang), PostgreSQL, SQL, Redis, GraphQL, TypeScript, JavaScript, React.js, Next.js, Node.js. Full-time IC roles in India or Remote (India/Global/APAC). No professional production experience in Kubernetes, .NET/C#, or FastAPI."
	}

	prompt := fmt.Sprintf(`Compare the job description below directly against the candidate resume and score how realistically the candidate fits this role.

<CANDIDATE_RESUME>
%s
</CANDIDATE_RESUME>

Extract facts accurately from the DESCRIPTION before scoring:
- min_yoe: lowest required years of experience explicitly stated in the description (-1 if not stated, e.g., 4-5+ -> 4; 9-12 -> 9; 5+ -> 5).
- max_yoe: upper end of required YOE range explicitly stated (-1 if not stated, e.g., 9-12 -> 12; 5+ -> -1).
- primary_languages: mandatory programming language(s) required by the description (exclude "nice to have" tools). Leave empty if the description omits languages.
- is_backend_or_distributed: true if the role centers on backend APIs, databases, caching, queues, or distributed systems.
- is_people_manager: true ONLY if the description asks for people management, hiring, performance reviews, or org/exec leadership (VP/Director/EM).

Scoring Rules (DESCRIPTION + RESUME first; do NOT reject on titles alone):
- Do NOT reject or penalize a role solely because its title says "Senior", "Sr", "SDE II", "SDE-2", "Software Engineer 2", "L5", or "Lead". Titles vary heavily across companies—evaluate the actual YOE, mandatory stack, and day-to-day scope in the description against the resume.
- Treat the Target Role & Experience Notes carefully: do NOT inflate scores for roles demanding deep production experience in tools listed only as learning/side-project or non-production exposure.
- If the description is short/truncated and omits YOE or language, do NOT assume higher YOE; set min_yoe=-1, max_yoe=-1, and score fairly on visible role/location/company fit (typically 6-8).
- Hard Rejections (score 1-3):
  1. Description requires 5+ min YOE or 9+ upper range, OR is clearly people-management/exec scope.
  2. Contract/freelance, internship, or fresher/0-1 YOE role.
  3. Non-remote role outside India, or remote restricted to US/UK/EU/Canada/Australia.
  4. Pure QA/SDET, mobile-only, Angular/PHP/WordPress, or embedded/non-web role with little overlap with the resume.
- Score 4-5: Description requires 4+ min YOE (e.g., 4-5+, 4-6), OR demands mandatory deep mastery of technologies absent from the candidate's production experience (e.g., K8s/DevOps-only, .NET/C#, FastAPI) with weak transferable overlap.
- Score 6-7: Full-time IC role (min_yoe <= 3 or unstated) with transferable backend/full-stack systems work (even in Java/Python/C#/Kotlin), or truncated SDE-2/SWE-2 snippets without visible language.
- Score 8-10: Strong direct match to the candidate's production resume stack (Go, PostgreSQL, Redis, GraphQL, TypeScript, React, Next.js, Node.js) with min_yoe <= 3 (or unstated) and matching India/Remote scope.

Company: %s
Title: %s
Listed Location: %s
Description:
%s`, candidateBlock, job.Company, job.Title, job.Location, job.Description)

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
					"min_yoe":                   map[string]any{"type": "INTEGER"},
					"max_yoe":                   map[string]any{"type": "INTEGER"},
					"primary_languages":         map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
					"is_backend_or_distributed": map[string]any{"type": "BOOLEAN"},
					"is_people_manager":         map[string]any{"type": "BOOLEAN"},
					"is_full_time":              map[string]any{"type": "BOOLEAN"},
					"location":                  map[string]any{"type": "STRING"},
					"work_mode":                 map[string]any{"type": "STRING"},
					"key_stack":                 map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
					"why_fit":                   map[string]any{"type": "STRING"},
					"score":                     map[string]any{"type": "INTEGER"},
				},
				"required": []string{
					"min_yoe", "max_yoe", "primary_languages", "is_backend_or_distributed",
					"is_people_manager", "is_full_time", "location", "work_mode",
					"key_stack", "why_fit", "score",
				},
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
		return domain.Evaluation{}, &httpStatusError{
			model:  modelName,
			status: resp.StatusCode,
			body:   string(body),
		}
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

	var extracted extractedEval
	if err := json.Unmarshal([]byte(apiResp.Candidates[0].Content.Parts[0].Text), &extracted); err != nil {
		return domain.Evaluation{}, err
	}
	return applyScorePolicy(job, extracted), nil
}

func offlineKeywordScore(job domain.RawJob) domain.Evaluation {
	titleLower := strings.ToLower(job.Title)
	corpus := job.Title + " " + job.Description

	isFullTime := !strings.Contains(titleLower, "contract") &&
		!strings.Contains(titleLower, "freelance") &&
		!strings.Contains(titleLower, "intern") &&
		!strings.Contains(titleLower, "fresher")

	score := 2
	var matched []string

	if offlineGoCaseRe.MatchString(corpus) || offlineGoRoleRe.MatchString(corpus) {
		score += 2
		matched = append(matched, "Go")
	}
	for label, re := range offlineWordRe {
		if re.MatchString(corpus) {
			score++
			matched = append(matched, label)
		}
	}

	// Cap unvetted offline fallbacks below MinLogScore (6) and HighFit (8).
	if score > 5 {
		score = 5
	}

	minYOE, maxYOE := extractYOEFromText(corpus)
	if minYOE >= 5 || maxYOE >= 9 {
		score = 2
	} else if titleHasNonCoreLang(job.Title) && !hasCoreLanguage(matched) && score > 4 {
		score = 4
	}

	workMode := "Onsite/Hybrid"
	if strings.Contains(strings.ToLower(job.Location), "remote") {
		workMode = "Remote"
	}

	return domain.Evaluation{
		Score:      clampScore(score),
		IsFullTime: isFullTime,
		Location:   job.Location,
		WorkMode:   workMode,
		KeyStack:   matched,
		WhyFit:     "Offline fallback (Gemini API unavailable; capped below HighFit)",
	}
}

type httpStatusError struct {
	model  string
	status int
	body   string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("model %s HTTP %d: %s", e.model, e.status, e.body)
}
