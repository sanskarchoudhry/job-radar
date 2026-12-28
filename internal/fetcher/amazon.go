package fetcher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

type AmazonFetcher struct {
	categories []string
	dedup      domain.DedupRepository
	maxAge     time.Duration
	maxPages   int
	client     *http.Client
}

var _ domain.JobFetcher = (*AmazonFetcher)(nil)

func NewAmazonFetcher(categories []string, dedup domain.DedupRepository, maxAge time.Duration, client *http.Client) *AmazonFetcher {
	if len(categories) == 0 {
		categories = []string{"software-development"}
	}
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &AmazonFetcher{
		categories: categories,
		dedup:      dedup,
		maxAge:     maxAge,
		maxPages:   3, // Up to 300 newest India postings per category.
		client:     client,
	}
}

func (a *AmazonFetcher) Name() string { return "amazon:jobs" }

type amazonResp struct {
	Hits int         `json:"hits"`
	Jobs []amazonJob `json:"jobs"`
}

type amazonJob struct {
	IDICIMS                 string `json:"id_icims"`
	Title                   string `json:"title"`
	JobPath                 string `json:"job_path"`
	Location                string `json:"location"`
	NormalizedLocation      string `json:"normalized_location"`
	PostedDate              string `json:"posted_date"`
	Description             string `json:"description"`
	BasicQualifications     string `json:"basic_qualifications"`
	PreferredQualifications string `json:"preferred_qualifications"`
}

func (a *AmazonFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	var (
		results []domain.RawJob
		seenID  = make(map[string]struct{})
		lastErr error
		anyOK   bool
	)

	for _, cat := range a.categories {
		for page := 0; page < a.maxPages; page++ {
			offset := page * 100
			if offset >= 10000 {
				break
			}
			params := url.Values{}
			params.Set("offset", strconv.Itoa(offset))
			params.Set("result_limit", "100")
			params.Set("sort", "recent")
			params.Set("base_query", "")
			params.Add("normalized_country_code[]", "IND")
			params.Add("category[]", cat)

			endpoint := "https://www.amazon.jobs/en/search.json?" + params.Encode()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				lastErr = err
				break
			}
			resp, err := a.client.Do(req)
			if err != nil {
				log.Printf("[warn] amazon:jobs cat=%s offset=%d failed: %v\n", cat, offset, err)
				lastErr = err
				break
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			resp.Body.Close()
			if readErr != nil || resp.StatusCode != http.StatusOK {
				errMsg := fmt.Errorf("amazon HTTP %d (readErr=%v)", resp.StatusCode, readErr)
				log.Printf("[warn] amazon:jobs cat=%s offset=%d: %v\n", cat, offset, errMsg)
				lastErr = errMsg
				break
			}

			var payload amazonResp
			if err := json.Unmarshal(body, &payload); err != nil {
				log.Printf("[warn] amazon:jobs decode failed: %v\n", err)
				lastErr = err
				break
			}
			anyOK = true
			if len(payload.Jobs) == 0 {
				break
			}

			for _, j := range payload.Jobs {
				if j.IDICIMS == "" {
					continue
				}
				if _, dup := seenID[j.IDICIMS]; dup {
					continue
				}
				seenID[j.IDICIMS] = struct{}{}

				posted, _ := time.Parse("January 2, 2006", strings.TrimSpace(j.PostedDate))
				if !IsWithinAge(posted, a.maxAge) {
					continue
				}

				jobURL := "https://www.amazon.jobs" + j.JobPath
				if a.dedup != nil && a.dedup.Has(jobURL) {
					continue
				}

				loc := strings.TrimSpace(j.NormalizedLocation)
				if loc == "" {
					loc = strings.TrimSpace(j.Location)
				}
				if loc == "" {
					loc = "India"
				}

				desc := strings.Join([]string{j.Description, j.BasicQualifications, j.PreferredQualifications}, " ")
				card := domain.RawJob{
					Source:      "amazon:jobs",
					ID:          j.IDICIMS,
					Title:       strings.TrimSpace(j.Title),
					Company:     "Amazon",
					Location:    loc,
					URL:         jobURL,
					Description: CleanText(desc, 8000),
					FetchedAt:   time.Now().UTC(),
				}
				if !PassesLocalFilter(card) {
					continue
				}
				results = append(results, card)
			}

			if len(payload.Jobs) < 100 {
				break
			}
		}
	}

	if !anyOK && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}
