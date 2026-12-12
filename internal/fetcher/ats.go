package fetcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

const maxResponseBytes = 5 << 20 // 5 MB safety limit per board response

func defaultHTTPClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 12 * time.Second}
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

// --- Greenhouse ---

type GreenhouseFetcher struct {
	company string
	slug    string
	baseURL string
	client  *http.Client
}

var _ domain.JobFetcher = (*GreenhouseFetcher)(nil)

func NewGreenhouseFetcher(company, slug, baseURL string, client *http.Client) *GreenhouseFetcher {
	if baseURL == "" {
		baseURL = "https://boards-api.greenhouse.io"
	}
	return &GreenhouseFetcher{
		company: company,
		slug:    slug,
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  defaultHTTPClient(client),
	}
}

func (f *GreenhouseFetcher) Name() string { return "greenhouse:" + f.company }

func (f *GreenhouseFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	endpoint := fmt.Sprintf("%s/v1/boards/%s/jobs?content=true", f.baseURL, f.slug)
	var payload struct {
		Jobs []struct {
			ID          int    `json:"id"`
			Title       string `json:"title"`
			AbsoluteURL string `json:"absolute_url"`
			Content     string `json:"content"`
			Location    struct {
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
		raw := domain.RawJob{
			ID:          fmt.Sprintf("gh-%d", j.ID),
			Source:      "greenhouse",
			Company:     f.company,
			Title:       j.Title,
			Location:    j.Location.Name,
			URL:         j.AbsoluteURL,
			Description: CleanText(j.Content, 3500),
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
	client  *http.Client
}

var _ domain.JobFetcher = (*LeverFetcher)(nil)

func NewLeverFetcher(company, slug, baseURL string, client *http.Client) *LeverFetcher {
	if baseURL == "" {
		baseURL = "https://api.lever.co"
	}
	return &LeverFetcher{
		company: company,
		slug:    slug,
		baseURL: strings.TrimRight(baseURL, "/"),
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
		Categories       struct {
			Location string `json:"location"`
		} `json:"categories"`
	}
	if err := getJSON(ctx, f.client, endpoint, &postings); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var out []domain.RawJob
	for _, p := range postings {
		raw := domain.RawJob{
			ID:          "lv-" + p.ID,
			Source:      "lever",
			Company:     f.company,
			Title:       p.Text,
			Location:    p.Categories.Location,
			URL:         p.HostedURL,
			Description: CleanText(p.DescriptionPlain, 3500),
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
	client  *http.Client
}

var _ domain.JobFetcher = (*AshbyFetcher)(nil)

func NewAshbyFetcher(company, slug, baseURL string, client *http.Client) *AshbyFetcher {
	if baseURL == "" {
		baseURL = "https://api.ashbyhq.com"
	}
	return &AshbyFetcher{
		company: company,
		slug:    slug,
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  defaultHTTPClient(client),
	}
}

func (f *AshbyFetcher) Name() string { return "ashby:" + f.company }

func (f *AshbyFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	endpoint := fmt.Sprintf("%s/posting-api/job-board/%s", f.baseURL, f.slug)
	var payload struct {
		Jobs []struct {
			ID               string `json:"id"`
			Title            string `json:"title"`
			JobURL           string `json:"jobUrl"`
			Location         string `json:"location"`
			DescriptionPlain string `json:"descriptionPlain"`
		} `json:"jobs"`
	}
	if err := getJSON(ctx, f.client, endpoint, &payload); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var out []domain.RawJob
	for _, j := range payload.Jobs {
		raw := domain.RawJob{
			ID:          "ab-" + j.ID,
			Source:      "ashby",
			Company:     f.company,
			Title:       j.Title,
			Location:    j.Location,
			URL:         j.JobURL,
			Description: CleanText(j.DescriptionPlain, 3500),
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
	client  *http.Client
}

var _ domain.JobFetcher = (*WorkdayFetcher)(nil)

func NewWorkdayFetcher(company, host, slug, site string, client *http.Client) *WorkdayFetcher {
	base := host
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "https://" + base
	}
	return &WorkdayFetcher{
		company: company,
		baseURL: strings.TrimRight(base, "/"),
		slug:    slug,
		site:    site,
		client:  defaultHTTPClient(client),
	}
}

func (f *WorkdayFetcher) Name() string { return "workday:" + f.company }

func (f *WorkdayFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	searchURL := fmt.Sprintf("%s/wday/cxs/%s/%s/jobs", f.baseURL, f.slug, f.site)
	reqBody, err := json.Marshal(map[string]any{
		"appliedFacets": map[string]any{},
		"limit":         20,
		"offset":        0,
		"searchText":    "Software Engineer",
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, searchURL, bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("workday HTTP %d from %s", resp.StatusCode, searchURL)
	}

	var searchResp struct {
		JobPostings []struct {
			Title         string `json:"title"`
			ExternalPath  string `json:"externalPath"`
			LocationsText string `json:"locationsText"`
			PostedOn      string `json:"postedOn"`
		} `json:"jobPostings"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&searchResp); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var out []domain.RawJob
	for _, p := range searchResp.JobPostings {
		if !strings.EqualFold(strings.TrimSpace(p.PostedOn), "Posted Today") {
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
		var detail struct {
			JobPostingInfo struct {
				JobDescription string `json:"jobDescription"`
				ExternalURL    string `json:"externalUrl"`
			} `json:"jobPostingInfo"`
		}
		if err := getJSON(ctx, f.client, detailURL, &detail); err == nil {
			raw.Description = CleanText(detail.JobPostingInfo.JobDescription, 3500)
			if detail.JobPostingInfo.ExternalURL != "" {
				raw.URL = detail.JobPostingInfo.ExternalURL
			}
		}

		out = append(out, raw)
	}
	return out, nil
}
