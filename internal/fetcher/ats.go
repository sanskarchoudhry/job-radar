package fetcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

const (
	maxResponseBytes = 25 << 20
	browserUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	workdayMu      sync.Mutex
	lastWorkdayReq time.Time
)

func defaultHTTPClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func getJSON(ctx context.Context, client *http.Client, targetURL string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, targetURL)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func parseISO8601(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse("2006-01-02T15:04:05-0700", raw); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

// --- Greenhouse ---

type GreenhouseFetcher struct {
	company string
	slug    string
	baseURL string
	maxAge  time.Duration
	client  *http.Client
}

var _ domain.JobFetcher = (*GreenhouseFetcher)(nil)

func NewGreenhouseFetcher(company, slug, baseURL string, maxAge time.Duration, client *http.Client) *GreenhouseFetcher {
	if baseURL == "" {
		baseURL = "https://boards-api.greenhouse.io"
	}
	return &GreenhouseFetcher{
		company: company,
		slug:    slug,
		baseURL: strings.TrimRight(baseURL, "/"),
		maxAge:  maxAge,
		client:  defaultHTTPClient(client),
	}
}

func (f *GreenhouseFetcher) Name() string { return "greenhouse:" + f.company }

func (f *GreenhouseFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	endpoint := fmt.Sprintf("%s/v1/boards/%s/jobs?content=true", f.baseURL, f.slug)
	var payload struct {
		Jobs []struct {
			ID             int    `json:"id"`
			Title          string `json:"title"`
			AbsoluteURL    string `json:"absolute_url"`
			Content        string `json:"content"`
			FirstPublished string `json:"first_published"`
			UpdatedAt      string `json:"updated_at"`
			Location       struct {
				Name string `json:"name"`
			} `json:"location"`
		} `json:"jobs"`
	}
	if err := getJSON(ctx, f.client, endpoint, &payload); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var out []domain.RawJob
	for _, j := range payload.Jobs {
		postedAt := parseISO8601(j.UpdatedAt)
		if first := parseISO8601(j.FirstPublished); first.After(postedAt) {
			postedAt = first
		}
		if !IsWithinAge(postedAt, f.maxAge) {
			continue
		}

		raw := domain.RawJob{
			ID:          fmt.Sprintf("gh-%d", j.ID),
			Source:      "greenhouse",
			Company:     f.company,
			Title:       j.Title,
			Location:    j.Location.Name,
			URL:         j.AbsoluteURL,
			Description: CleanText(j.Content, 8000),
			PostedAt:    postedAt,
			FetchedAt:   now,
		}
		if PassesLocalFilter(raw) {
			out = append(out, raw)
		}
	}
	return out, nil
}

// --- Lever ---

type LeverFetcher struct {
	company string
	slug    string
	baseURL string
	maxAge  time.Duration
	client  *http.Client
}

var _ domain.JobFetcher = (*LeverFetcher)(nil)

func NewLeverFetcher(company, slug, baseURL string, maxAge time.Duration, client *http.Client) *LeverFetcher {
	if baseURL == "" {
		baseURL = "https://api.lever.co"
	}
	return &LeverFetcher{
		company: company,
		slug:    slug,
		baseURL: strings.TrimRight(baseURL, "/"),
		maxAge:  maxAge,
		client:  defaultHTTPClient(client),
	}
}

func (f *LeverFetcher) Name() string { return "lever:" + f.company }

func (f *LeverFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	endpoint := fmt.Sprintf("%s/v0/postings/%s?mode=json", f.baseURL, f.slug)
	var postings []struct {
		ID               string `json:"id"`
		Text             string `json:"text"`
		HostedURL        string `json:"hostedUrl"`
		DescriptionPlain string `json:"descriptionPlain"`
		CreatedAt        int64  `json:"createdAt"`
		Categories       struct {
			Location     string   `json:"location"`
			AllLocations []string `json:"allLocations"`
		} `json:"categories"`
	}
	if err := getJSON(ctx, f.client, endpoint, &postings); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var out []domain.RawJob
	for _, p := range postings {
		var postedAt time.Time
		if p.CreatedAt > 0 {
			postedAt = time.UnixMilli(p.CreatedAt).UTC()
		}
		if !IsWithinAge(postedAt, f.maxAge) {
			continue
		}

		loc := p.Categories.Location
		if len(p.Categories.AllLocations) > 0 {
			loc = strings.Join(p.Categories.AllLocations, "; ")
		}

		raw := domain.RawJob{
			ID:          "lv-" + p.ID,
			Source:      "lever",
			Company:     f.company,
			Title:       p.Text,
			Location:    loc,
			URL:         p.HostedURL,
			Description: CleanText(p.DescriptionPlain, 8000),
			PostedAt:    postedAt,
			FetchedAt:   now,
		}
		if PassesLocalFilter(raw) {
			out = append(out, raw)
		}
	}
	return out, nil
}

// --- Ashby ---

type AshbyFetcher struct {
	company string
	slug    string
	baseURL string
	maxAge  time.Duration
	client  *http.Client
}

var _ domain.JobFetcher = (*AshbyFetcher)(nil)

func NewAshbyFetcher(company, slug, baseURL string, maxAge time.Duration, client *http.Client) *AshbyFetcher {
	if baseURL == "" {
		baseURL = "https://api.ashbyhq.com"
	}
	return &AshbyFetcher{
		company: company,
		slug:    slug,
		baseURL: strings.TrimRight(baseURL, "/"),
		maxAge:  maxAge,
		client:  defaultHTTPClient(client),
	}
}

func (f *AshbyFetcher) Name() string { return "ashby:" + f.company }

func (f *AshbyFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	endpoint := fmt.Sprintf("%s/posting-api/job-board/%s", f.baseURL, f.slug)
	var payload struct {
		Jobs []struct {
			ID                 string `json:"id"`
			Title              string `json:"title"`
			JobURL             string `json:"jobUrl"`
			Location           string `json:"location"`
			DescriptionPlain   string `json:"descriptionPlain"`
			PublishedAt        string `json:"publishedAt"`
			IsListed           *bool  `json:"isListed"`
			SecondaryLocations []struct {
				Location string `json:"location"`
			} `json:"secondaryLocations"`
		} `json:"jobs"`
	}
	if err := getJSON(ctx, f.client, endpoint, &payload); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var out []domain.RawJob
	for _, j := range payload.Jobs {
		if j.IsListed != nil && !*j.IsListed {
			continue
		}
		postedAt := parseISO8601(j.PublishedAt)
		if !IsWithinAge(postedAt, f.maxAge) {
			continue
		}

		locs := make([]string, 0, 1+len(j.SecondaryLocations))
		if strings.TrimSpace(j.Location) != "" {
			locs = append(locs, strings.TrimSpace(j.Location))
		}
		for _, sl := range j.SecondaryLocations {
			if strings.TrimSpace(sl.Location) != "" {
				locs = append(locs, strings.TrimSpace(sl.Location))
			}
		}

		raw := domain.RawJob{
			ID:          "ab-" + j.ID,
			Source:      "ashby",
			Company:     f.company,
			Title:       j.Title,
			Location:    strings.Join(locs, "; "),
			URL:         j.JobURL,
			Description: CleanText(j.DescriptionPlain, 8000),
			PostedAt:    postedAt,
			FetchedAt:   now,
		}
		if PassesLocalFilter(raw) {
			out = append(out, raw)
		}
	}
	return out, nil
}

// --- Workday ---

type WorkdayFetcher struct {
	company string
	baseURL string
	slug    string
	site    string
	maxAge  time.Duration
	client  *http.Client
}

var _ domain.JobFetcher = (*WorkdayFetcher)(nil)

func NewWorkdayFetcher(company, host, slug, site string, maxAge time.Duration, client *http.Client) *WorkdayFetcher {
	base := host
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "https://" + base
	}
	return &WorkdayFetcher{
		company: company,
		baseURL: strings.TrimRight(base, "/"),
		slug:    slug,
		site:    site,
		maxAge:  maxAge,
		client:  defaultHTTPClient(client),
	}
}

func (f *WorkdayFetcher) Name() string { return "workday:" + f.company }

func (f *WorkdayFetcher) doRequest(ctx context.Context, method, targetURL string, payload []byte) ([]byte, error) {
	if strings.HasPrefix(f.baseURL, "https://") {
		workdayMu.Lock()
		if wait := 800*time.Millisecond - time.Since(lastWorkdayReq); wait > 0 {
			time.Sleep(wait)
		}
		lastWorkdayReq = time.Now()
		workdayMu.Unlock()
	}

	referer := fmt.Sprintf("%s/en-US/%s", f.baseURL, f.site)
	var bodyReader io.Reader
	if len(payload) > 0 {
		bodyReader = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Origin", f.baseURL)
	req.Header.Set("Referer", referer)
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	}

	// Workday's Cloudflare edge often returns 429 to Go's TLS fingerprint; retry via OpenSSL curl.
	if resp.StatusCode == http.StatusTooManyRequests && strings.HasPrefix(targetURL, "https://") {
		args := []string{
			"-sS", "--fail-with-body", "--max-time", "15",
			"-X", method,
			"-H", "Accept: application/json",
			"-H", "User-Agent: " + browserUserAgent,
			"-H", "Origin: " + f.baseURL,
			"-H", "Referer: " + referer,
		}
		if len(payload) > 0 {
			args = append(args, "-H", "Content-Type: application/json", "--data-binary", "@-")
		}
		args = append(args, targetURL)

		cmd := exec.CommandContext(ctx, "curl", args...)
		if len(payload) > 0 {
			cmd.Stdin = bytes.NewReader(payload)
		}
		out, curlErr := cmd.Output()
		if curlErr == nil {
			return out, nil
		}
	}

	return nil, fmt.Errorf("workday HTTP %d from %s", resp.StatusCode, targetURL)
}

func (f *WorkdayFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	searchURL := fmt.Sprintf("%s/wday/cxs/%s/%s/jobs", f.baseURL, f.slug, f.site)
	now := time.Now().UTC()
	seenPaths := make(map[string]struct{})
	var (
		out     []domain.RawJob
		lastErr error
		anyOK   bool
	)

	for _, query := range []string{"Software Engineer India", "Backend Engineer India"} {
		for offset := 0; offset < 60; offset += 20 {
			reqBody, err := json.Marshal(map[string]any{
				"appliedFacets": map[string]any{},
				"limit":         20,
				"offset":        offset,
				"searchText":    query,
			})
			if err != nil {
				return nil, err
			}

			rawResp, err := f.doRequest(ctx, http.MethodPost, searchURL, reqBody)
			if err != nil {
				lastErr = err
				break
			}
			anyOK = true

			var searchResp struct {
				JobPostings []struct {
					Title         string `json:"title"`
					ExternalPath  string `json:"externalPath"`
					LocationsText string `json:"locationsText"`
					PostedOn      string `json:"postedOn"`
				} `json:"jobPostings"`
			}
			if err := json.Unmarshal(rawResp, &searchResp); err != nil {
				lastErr = err
				break
			}
			if len(searchResp.JobPostings) == 0 {
				break
			}

			for _, p := range searchResp.JobPostings {
				if p.ExternalPath == "" {
					continue
				}
				if _, dup := seenPaths[p.ExternalPath]; dup {
					continue
				}
				seenPaths[p.ExternalPath] = struct{}{}

				if !IsWorkdayWithinAge(p.PostedOn, f.maxAge) {
					continue
				}

				raw := domain.RawJob{
					ID:        "wd-" + p.ExternalPath,
					Source:    "workday",
					Company:   f.company,
					Title:     p.Title,
					Location:  p.LocationsText,
					URL:       fmt.Sprintf("%s/en-US/%s%s", f.baseURL, f.site, p.ExternalPath),
					FetchedAt: now,
				}
				if !PassesLocalFilter(raw) {
					continue
				}

				detailURL := fmt.Sprintf("%s/wday/cxs/%s/%s%s", f.baseURL, f.slug, f.site, p.ExternalPath)
				if detailBytes, err := f.doRequest(ctx, http.MethodGet, detailURL, nil); err == nil {
					var detail struct {
						JobPostingInfo struct {
							JobDescription string `json:"jobDescription"`
							ExternalURL    string `json:"externalUrl"`
						} `json:"jobPostingInfo"`
					}
					if json.Unmarshal(detailBytes, &detail) == nil {
						raw.Description = CleanText(detail.JobPostingInfo.JobDescription, 8000)
						if detail.JobPostingInfo.ExternalURL != "" {
							raw.URL = detail.JobPostingInfo.ExternalURL
						}
					}
				}

				out = append(out, raw)
			}

			if len(searchResp.JobPostings) < 20 {
				break
			}
		}
	}

	if !anyOK && lastErr != nil {
		return nil, lastErr
	}
	return out, nil
}
