package fetcher

import (
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

// IsWithinAge returns true if maxAge <= 0, if postedAt is unknown, or if postedAt is within maxAge.
func IsWithinAge(postedAt time.Time, maxAge time.Duration) bool {
	if maxAge <= 0 || postedAt.IsZero() {
		return true
	}
	return time.Since(postedAt) <= maxAge
}

// PassesLocalFilter drops clearly irrelevant roles and non-India/non-remote locations
// before deduplication or LLM scoring to save API quota.
func PassesLocalFilter(j domain.RawJob) bool {
	title := strings.ToLower(j.Title)
	loc := strings.ToLower(j.Location)

	blocked := []string{
		"intern", "principal", "director", "vp ", "head of", "manager",
		"android", "ios", "flutter", "qa", "sdet", "data scientist",
		"recruiter", "sales", "marketing", "product designer", "finance",
	}
	for _, b := range blocked {
		if strings.Contains(title, b) {
			return false
		}
	}

	allowed := []string{
		"software", "backend", "back-end", "full stack", "fullstack",
		"sde", "golang", "go ", "platform", "systems", "distributed", "product engineer",
	}
	titleMatch := false
	for _, a := range allowed {
		if strings.Contains(title, a) {
			titleMatch = true
			break
		}
	}
	if !titleMatch {
		return false
	}

	if loc != "" {
		inScope := []string{
			"india", "bengaluru", "bangalore", "delhi",
			"gurgaon", "gurugram", "noida", "remote", "anywhere",
		}
		for _, okLoc := range inScope {
			if strings.Contains(loc, okLoc) {
				return true
			}
		}

		outOfScope := []string{
			"united states", "usa", "san francisco", "new york",
			"seattle", "austin", "london", "uk", "berlin", "canada", "toronto",
		}
		for _, badLoc := range outOfScope {
			if strings.Contains(loc, badLoc) {
				return false
			}
		}
	}

	return true
}

// CleanText strips HTML tags, decodes entities, collapses whitespace, and caps length.
func CleanText(raw string, maxLen int) string {
	stripped := htmlTagRe.ReplaceAllString(raw, " ")
	unescaped := html.UnescapeString(stripped)
	collapsed := strings.Join(strings.Fields(unescaped), " ")
	if maxLen > 0 && len(collapsed) > maxLen {
		return collapsed[:maxLen]
	}
	return collapsed
}
