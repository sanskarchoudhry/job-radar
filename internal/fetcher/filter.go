package fetcher

import (
	"html"
	"regexp"
	"strconv"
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

// IsWorkdayWithinAge evaluates Workday's relative strings ("Posted Today", "Posted Yesterday", "Posted 3 Days Ago").
func IsWorkdayWithinAge(postedOn string, maxAge time.Duration) bool {
	if maxAge <= 0 {
		return true
	}
	s := strings.ToLower(strings.TrimSpace(postedOn))
	if s == "" || s == "posted today" {
		return true
	}
	if s == "posted yesterday" {
		return maxAge >= 24*time.Hour
	}
	if strings.Contains(s, "30+") {
		return false
	}
	// Parse "posted N days ago"
	for _, field := range strings.Fields(s) {
		if days, err := strconv.Atoi(field); err == nil && days > 0 {
			return time.Duration(days)*24*time.Hour <= maxAge
		}
	}
	return false
}

// PassesLocalFilter drops irrelevant roles, excluded primary stacks, and out-of-scope locations
// before deduplication or LLM scoring to save API quota.
func PassesLocalFilter(j domain.RawJob) bool {
	title := strings.ToLower(j.Title)
	loc := strings.ToLower(j.Location)

	blocked := []string{
		"intern", "principal", "director", "vp ", "head of", "manager",
		"android", "ios", "flutter", "qa", "sdet", "data scientist",
		"recruiter", "sales", "marketing", "product designer", "finance",
		"java ", "java/", "spring boot", ".net", "c#", "php", "ruby",
		"sap ", "mainframe", "embedded", "firmware", "angular", "wordpress",
	}
	for _, b := range blocked {
		if strings.Contains(title, b) {
			return false
		}
	}

	allowed := []string{
		"software", "backend", "back-end", "full stack", "fullstack", "full-stack",
		"sde", "golang", "go ", "-go", "node", "react", "typescript",
		"platform", "systems", "distributed", "product engineer",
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
			"india", "bengaluru", "bangalore", "delhi", "gurgaon", "gurugram",
			"noida", "hyderabad", "pune", "chennai", "mumbai", "kolkata",
			"remote", "anywhere",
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
