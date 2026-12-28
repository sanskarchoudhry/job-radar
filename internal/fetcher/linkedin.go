package fetcher

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
	"golang.org/x/net/html"
)

type LinkedInQuery struct {
	Keywords string
	Location string
	Pages    int // Number of 10-item pages to scan (defaults to 1)
}

type LinkedInFetcher struct {
	queries     []LinkedInQuery
	dedup       domain.DedupRepository
	baseURL     string
	maxAge      time.Duration
	client      *http.Client
	pageDelay   time.Duration
	detailDelay time.Duration
}

var _ domain.JobFetcher = (*LinkedInFetcher)(nil)

func NewLinkedInFetcher(
	queries []LinkedInQuery,
	dedup domain.DedupRepository,
	baseURL string,
	maxAge time.Duration,
	client *http.Client,
) *LinkedInFetcher {
	if baseURL == "" {
		baseURL = "https://www.linkedin.com"
	}
	if maxAge <= 0 {
		maxAge = time.Hour
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &LinkedInFetcher{
		queries:     queries,
		dedup:       dedup,
		baseURL:     strings.TrimRight(baseURL, "/"),
		maxAge:      maxAge,
		client:      client,
		pageDelay:   600 * time.Millisecond,
		detailDelay: 1000 * time.Millisecond,
	}
}

func (l *LinkedInFetcher) Name() string { return "linkedin:guest" }

func (l *LinkedInFetcher) Fetch(ctx context.Context) ([]domain.RawJob, error) {
	var (
		results   []domain.RawJob
		seenBatch = make(map[string]struct{})
		lastErr   error
		anyOK     bool
	)

	queryLoop:
	for _, q := range l.queries {
		pages := q.Pages
		if pages < 1 {
			pages = 1
		}

		for page := 0; page < pages; page++ {
			if page > 0 && l.pageDelay > 0 {
				select {
				case <-ctx.Done():
					return results, ctx.Err()
				case <-time.After(l.pageDelay):
				}
			}

			cards, err := l.searchGuest(ctx, q, page*10)
			if err != nil {
				log.Printf("[warn] linkedin search failed keywords=%q location=%q start=%d: %v\n", q.Keywords, q.Location, page*10, err)
				lastErr = err
				if strings.Contains(err.Error(), "HTTP 429") || strings.Contains(err.Error(), "HTTP 999") {
					break queryLoop
				}
				break
			}
			anyOK = true

			if len(cards) == 0 {
				break
			}

			for _, card := range cards {
				if _, dup := seenBatch[card.URL]; dup {
					continue
				}
				seenBatch[card.URL] = struct{}{}

				if (l.dedup != nil && l.dedup.Has(card.URL)) || !PassesLocalFilter(card) {
					continue
				}

				if l.detailDelay > 0 {
					select {
					case <-ctx.Done():
						return results, ctx.Err()
					case <-time.After(l.detailDelay):
					}
				}

				desc, err := l.fetchJobDescription(ctx, card.ID)
				if err != nil {
					log.Printf("[warn] linkedin detail failed id=%s title=%q: %v\n", card.ID, card.Title, err)
					lastErr = err
					if strings.Contains(err.Error(), "HTTP 429") || strings.Contains(err.Error(), "HTTP 999") {
						break queryLoop
					}
					continue
				}
				card.Description = desc
				results = append(results, card)
			}
		}
	}

	if !anyOK && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func (l *LinkedInFetcher) searchGuest(ctx context.Context, q LinkedInQuery, start int) ([]domain.RawJob, error) {
	params := url.Values{}
	params.Set("keywords", q.Keywords)
	params.Set("location", q.Location)
	params.Set("f_TPR", fmt.Sprintf("r%d", int(l.maxAge.Seconds())))
	params.Set("f_JT", "F")
	params.Set("sortBy", "DD")
	params.Set("start", strconv.Itoa(start))

	endpoint := l.baseURL + "/jobs-guest/jobs/api/seeMoreJobPostings/search?" + params.Encode()
	body, err := l.getHTML(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	return parseLinkedInCards(body), nil
}

func (l *LinkedInFetcher) fetchJobDescription(ctx context.Context, jobID string) (string, error) {
	endpoint := fmt.Sprintf("%s/jobs-guest/jobs/api/jobPosting/%s", l.baseURL, jobID)
	body, err := l.getHTML(ctx, endpoint)
	if err != nil {
		return "", err
	}
	return extractLinkedInDescription(body, 8000), nil
}

func (l *LinkedInFetcher) getHTML(ctx context.Context, targetURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := l.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("linkedin HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func parseLinkedInCards(rawHTML string) []domain.RawJob {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return nil
	}

	var jobs []domain.RawJob
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "base-card") {
			if job, ok := extractLinkedInCard(n); ok {
				jobs = append(jobs, job)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return jobs
}

func extractLinkedInCard(card *html.Node) (domain.RawJob, bool) {
	job := domain.RawJob{
		Source:    "linkedin",
		FetchedAt: time.Now().UTC(),
	}

	for _, attr := range card.Attr {
		if attr.Key == "data-entity-urn" {
			parts := strings.Split(attr.Val, ":")
			job.ID = parts[len(parts)-1]
		}
	}

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch {
			case n.Data == "a" && hasClass(n, "base-card__full-link"):
				for _, attr := range n.Attr {
					if attr.Key == "href" {
						job.URL = strings.Split(attr.Val, "?")[0]
					}
				}
			case hasClass(n, "base-search-card__title"):
				job.Title = strings.TrimSpace(textContent(n))
			case hasClass(n, "base-search-card__subtitle"):
				job.Company = strings.TrimSpace(textContent(n))
			case hasClass(n, "job-search-card__location"):
				job.Location = strings.TrimSpace(textContent(n))
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(card)

	if job.ID == "" || job.Title == "" || job.URL == "" {
		return domain.RawJob{}, false
	}
	return job, true
}

func hasClass(n *html.Node, target string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, cls := range strings.Fields(a.Val) {
				if cls == target {
					return true
				}
			}
		}
	}
	return false
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(curr *html.Node) {
		if curr.Type == html.TextNode {
			b.WriteString(curr.Data)
		}
		for c := curr.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func extractLinkedInDescription(rawHTML string, maxLen int) string {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return CleanText(rawHTML, maxLen)
	}
	var findClass func(*html.Node, string) *html.Node
	findClass = func(n *html.Node, cls string) *html.Node {
		if n.Type == html.ElementNode && hasClass(n, cls) {
			return n
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if hit := findClass(c, cls); hit != nil {
				return hit
			}
		}
		return nil
	}
	target := findClass(doc, "show-more-less-html__markup")
	if target == nil {
		target = findClass(doc, "description__text")
	}
	if target == nil {
		return CleanText(rawHTML, maxLen)
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(curr *html.Node) {
		if curr.Type == html.ElementNode && (curr.Data == "script" || curr.Data == "style") {
			return
		}
		if curr.Type == html.TextNode {
			b.WriteString(curr.Data)
			b.WriteByte(' ')
		}
		for c := curr.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(target)
	collapsed := strings.Join(strings.Fields(b.String()), " ")
	if maxLen > 0 && len(collapsed) > maxLen {
		return collapsed[:maxLen]
	}
	return collapsed
}
