package fetcher

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

var (
	htmlTagRe     = regexp.MustCompile(`<[^>]*>`)
	blockedWordRe = regexp.MustCompile(`(?i)\b(?:intern|internship|staff|lead|ios|qa)\b`)
	allowedWordRe = regexp.MustCompile(`(?i)\b(?:swe|mts)\b`)
	nonAlnumRe    = regexp.MustCompile(`[^a-z0-9]+`)
)

var blockedOpenings = []struct {
	company       string
	titleContains string
}{
	{company: "cs for all"},
	{company: "nutrola"},
}

func normalizeFilterText(s string) string {
	return strings.TrimSpace(nonAlnumRe.ReplaceAllString(strings.ToLower(s), " "))
}

func isBlockedOpening(company, title string) bool {
	compNorm := " " + normalizeFilterText(company) + " "
	titleNorm := normalizeFilterText(title)
	for _, rule := range blockedOpenings {
		c := normalizeFilterText(rule.company)
		if c == "" || !strings.Contains(compNorm, " "+c+" ") {
			continue
		}
		t := normalizeFilterText(rule.titleContains)
		if t == "" || strings.Contains(titleNorm, t) {
			return true
		}
	}
	return false
}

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
	for _, field := range strings.Fields(s) {
		if days, err := strconv.Atoi(field); err == nil && days > 0 {
			return time.Duration(days)*24*time.Hour <= maxAge
		}
	}
	return false
}

// PassesLocalFilter drops over-leveled titles, non-backend noise, and non-India locations
// before deduplication or LLM scoring to save API quota.
func PassesLocalFilter(j domain.RawJob) bool {
	if isBlockedOpening(j.Company, j.Title) {
		return false
	}
	title := strings.ToLower(j.Title)
	loc := strings.ToLower(strings.TrimSpace(j.Location))

	if blockedWordRe.MatchString(title) {
		return false
	}
	blocked := []string{
		"fresher", "entry level", "entry-level", "graduate", "trainee",
		"principal", "architect", "distinguished", "fellow",
		"director", "vp ", "head of", "manager", "mgr",
		"software engineer 3", "software engineer iii", "swe 3", "swe-3", "sde 3", "sde-3", "sde iii",
		"android", "flutter", "sdet", "data scientist",
		"recruiter", "sales", "marketing", "product designer", "finance",
		"php", "ruby", "sap ", "mainframe", "embedded", "firmware", "angular", "wordpress",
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
		"member of technical staff", "application engineer",
	}
	titleMatch := allowedWordRe.MatchString(title)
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
		outOfScope := []string{
			"united states", "usa", "u.s.", " - us", "-us", "(us)", "san francisco", "new york",
			"seattle", "austin", "lehi", "brooklyn park", "santa clara", "missouri",
			"london", "uk", "united kingdom", "ireland", "dublin",
			"germany", "berlin", "poland", "czech", "prague", "lisbon",
			"israel", "canada", "toronto", "korea", "seoul",
			"uae", "dubai", "turkey", "ankara", "mexico", "australia", "japan",
		}
		hasIndiaOrAPAC := strings.Contains(loc, "india") || strings.Contains(loc, "apac") || strings.Contains(loc, "anywhere")
		if !hasIndiaOrAPAC {
			for _, badLoc := range outOfScope {
				if strings.Contains(loc, badLoc) {
					return false
				}
			}
		}

		inScope := []string{
			"india", "bengaluru", "bangalore", "hyderabad", "pune", "chennai",
			"mumbai", "delhi", "ncr", "gurgaon", "gurugram", "noida",
			"jaipur", "kolkata", "ahmedabad", "kochi", "trivandrum", "thiruvananthapuram",
			"chandigarh", "indore", "coimbatore", "bhubaneswar", "nagpur", "vadodara",
			"karnataka", "maharashtra", "telangana", "tamil nadu", "haryana",
			"uttar pradesh", "rajasthan", "kerala", "gujarat", "west bengal",
			"remote", "apac", "anywhere",
		}
		for _, okLoc := range inScope {
			if strings.Contains(loc, okLoc) {
				return true
			}
		}
		return false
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
