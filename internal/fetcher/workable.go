package fetcher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

type WorkableBoard struct {
	Company string
	Slug    string
}

type WorkableFetcher struct {
	boards []WorkableBoard
	dedup  domain.DedupRepository
	maxAge time.Duration
	client *http.Client
	delay  time.Duration
}

var _ domain.JobFetcher = (*WorkableFetcher)(nil)

func NewWorkableFetcher(boards []WorkableBoard, dedup domain.DedupRepository, maxAge time.Duration, client *http.Client) *WorkableFetcher {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &WorkableFetcher{
		boards: boards,
		dedup:  dedup,
		maxAge: maxAge,
		client: client,
		delay:  1200 * time.Millisecond, // Stay under Workable's 10 req / 10s limit.
	}
}

func (w *WorkableFetcher) Name() string { return "workable" }

type workableResp struct {
	Name string        `json:"name"`
	Jobs []workableJob `json:"jobs"`
}

type workableJob struct {
	Title          string            `json:"title"`
	Shortcode      string            `json:"shortcode"`
	EmploymentType string            `json:"employment_type"`
	Telecommuting  bool              `json:"telecommuting"`
	URL            string            `json:"url"`
	ApplicationURL string            `json:"application_url"`
	PublishedOn    string            `json:"published_on"`
	City           string            `json:"city"`
	State          string            `json:"state"`
	Country        string            `json:"country"`
	Locations      []json.RawMessage `json:"locations"`
	Description    string            `json:"description"`
}

func (w *WorkableFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	var (
		results []domain.RawJob
		lastErr error
		anyOK   bool
	)

	for i, board := range w.boards {
		if i > 0 && w.delay > 0 {
			select {
			case <-ctx.Done():
				return results, ctx.Err()
			case <-time.After(w.delay):
			}
		}

		endpoint := fmt.Sprintf("https://apply.workable.com/api/v1/widget/accounts/%s?details=true", board.Slug)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := w.client.Do(req)
		if err != nil {
			log.Printf("[warn] workable:%s failed: %v\n", board.Slug, err)
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode != http.StatusOK {
			errMsg := fmt.Errorf("workable:%s HTTP %d (readErr=%v)", board.Slug, resp.StatusCode, readErr)
			log.Printf("[warn] %v\n", errMsg)
			lastErr = errMsg
			continue
		}

		var payload workableResp
		if err := json.Unmarshal(body, &payload); err != nil {
			log.Printf("[warn] workable:%s decode failed: %v\n", board.Slug, err)
			lastErr = err
			continue
		}
		anyOK = true

		company := board.Company
		if company == "" {
			company = payload.Name
		}

		for _, j := range payload.Jobs {
			posted := parseFlexDate(j.PublishedOn)
			if !IsWithinAge(posted, w.maxAge) {
				continue
			}

			jobURL := strings.TrimSpace(j.URL)
			if jobURL == "" {
				jobURL = strings.TrimSpace(j.ApplicationURL)
			}
			if jobURL == "" || (w.dedup != nil && w.dedup.Has(jobURL)) {
				continue
			}

			card := domain.RawJob{
				Source:      "workable:" + board.Slug,
				ID:          j.Shortcode,
				Title:       strings.TrimSpace(j.Title),
				Company:     strings.TrimSpace(company),
				Location:    formatWorkableLocation(j),
				URL:         jobURL,
				Description: CleanText(j.Description, 8000),
				FetchedAt:   time.Now().UTC(),
			}
			if !PassesLocalFilter(card) {
				continue
			}
			results = append(results, card)
		}
	}

	if !anyOK && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func formatWorkableLocation(j workableJob) string {
	var parts []string
	for _, p := range []string{j.City, j.State, j.Country} {
		if t := strings.TrimSpace(p); t != "" {
			parts = append(parts, t)
		}
	}
	loc := strings.Join(parts, ", ")
	if loc == "" && len(j.Locations) > 0 {
		var s string
		if json.Unmarshal(j.Locations[0], &s) == nil {
			loc = strings.TrimSpace(s)
		}
	}
	if j.Telecommuting && !strings.Contains(strings.ToLower(loc), "remote") {
		if loc == "" {
			return "Remote"
		}
		return "Remote, " + loc
	}
	return loc
}

func parseFlexDate(raw string) time.Time {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
