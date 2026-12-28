package fetcher

import (
	"bytes"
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

type RipplingBoard struct {
	Company string
	Slug    string
}

type RipplingFetcher struct {
	boards      []RipplingBoard
	dedup       domain.DedupRepository
	maxAge      time.Duration
	client      *http.Client
	detailDelay time.Duration
}

var _ domain.JobFetcher = (*RipplingFetcher)(nil)

func NewRipplingFetcher(boards []RipplingBoard, dedup domain.DedupRepository, maxAge time.Duration, client *http.Client) *RipplingFetcher {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &RipplingFetcher{
		boards:      boards,
		dedup:       dedup,
		maxAge:      maxAge,
		client:      client,
		detailDelay: 400 * time.Millisecond,
	}
}

func (r *RipplingFetcher) Name() string { return "rippling" }

type ripplingListItem struct {
	UUID         string          `json:"uuid"`
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	URL          string          `json:"url"`
	WorkLocation json.RawMessage `json:"workLocation"`
}

type ripplingDetail struct {
	CreatedOn   string `json:"createdOn"`
	Description struct {
		Role    string `json:"role"`
		Company string `json:"company"`
	} `json:"description"`
	WorkLocations []json.RawMessage `json:"workLocations"`
}

func (r *RipplingFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	var (
		results []domain.RawJob
		lastErr error
		anyOK   bool
	)

	for _, board := range r.boards {
		listURL := fmt.Sprintf("https://api.rippling.com/platform/api/ats/v1/board/%s/jobs", board.Slug)
		body, err := r.getJSON(ctx, listURL)
		if err != nil {
			log.Printf("[warn] rippling:%s list failed: %v\n", board.Slug, err)
			lastErr = err
			continue
		}

		items, err := parseRipplingList(body)
		if err != nil {
			log.Printf("[warn] rippling:%s decode failed: %v\n", board.Slug, err)
			lastErr = err
			continue
		}
		anyOK = true

		type aggJob struct {
			item ripplingListItem
			locs []string
		}
		byID := make(map[string]*aggJob, len(items))
		order := make([]string, 0, len(items))

		for _, it := range items {
			id := it.UUID
			if id == "" {
				id = it.ID
			}
			if id == "" {
				continue
			}
			loc := ripplingLabel(it.WorkLocation)
			if existing, ok := byID[id]; ok {
				if loc != "" {
					existing.locs = append(existing.locs, loc)
				}
				continue
			}
			aj := &aggJob{item: it}
			if loc != "" {
				aj.locs = append(aj.locs, loc)
			}
			byID[id] = aj
			order = append(order, id)
		}

		for _, id := range order {
			aj := byID[id]
			jobURL := strings.TrimSpace(aj.item.URL)
			if jobURL == "" {
				jobURL = fmt.Sprintf("https://ats.rippling.com/%s/jobs/%s", board.Slug, id)
			}
			if r.dedup != nil && r.dedup.Has(jobURL) {
				continue
			}

			card := domain.RawJob{
				Source:    "rippling:" + board.Slug,
				ID:        id,
				Title:     strings.TrimSpace(aj.item.Name),
				Company:   board.Company,
				Location:  strings.Join(aj.locs, "; "),
				URL:       jobURL,
				FetchedAt: time.Now().UTC(),
			}
			if !PassesLocalFilter(card) {
				continue
			}

			if r.detailDelay > 0 {
				select {
				case <-ctx.Done():
					return results, ctx.Err()
				case <-time.After(r.detailDelay):
				}
			}

			detailURL := fmt.Sprintf("https://api.rippling.com/platform/api/ats/v1/board/%s/jobs/%s", board.Slug, id)
			dBody, err := r.getJSON(ctx, detailURL)
			if err != nil {
				log.Printf("[warn] rippling:%s detail %s failed: %v\n", board.Slug, id, err)
				continue
			}
			var detail ripplingDetail
			if err := json.Unmarshal(dBody, &detail); err != nil {
				continue
			}
			if !IsWithinAge(parseFlexDate(detail.CreatedOn), r.maxAge) {
				continue
			}
			if card.Location == "" && len(detail.WorkLocations) > 0 {
				card.Location = ripplingLabel(detail.WorkLocations[0])
				if !PassesLocalFilter(card) {
					continue
				}
			}
			card.Description = CleanText(detail.Description.Role+" "+detail.Description.Company, 8000)
			results = append(results, card)
		}
	}

	if !anyOK && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func parseRipplingList(body []byte) ([]ripplingListItem, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var items []ripplingListItem
		return items, json.Unmarshal(trimmed, &items)
	}
	var wrapped struct {
		Items []ripplingListItem `json:"items"`
	}
	return wrapped.Items, json.Unmarshal(trimmed, &wrapped)
}

func ripplingLabel(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return strings.TrimSpace(s)
		}
		return ""
	}
	var obj struct {
		Label string `json:"label"`
		Name  string `json:"name"`
	}
	if json.Unmarshal(trimmed, &obj) == nil {
		if obj.Label != "" {
			return strings.TrimSpace(obj.Label)
		}
		return strings.TrimSpace(obj.Name)
	}
	return ""
}

func (r *RipplingFetcher) getJSON(ctx context.Context, targetURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}
