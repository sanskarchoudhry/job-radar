package scorer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/sanskarchoudhry/job-radar/internal/domain"
)

// extractedEval is the package-local wire DTO returned by Gemini.
// Keeping extraction fields out of domain.Evaluation prevents API schema churn from leaking outward.
type extractedEval struct {
	MinYOE                 int      `json:"min_yoe"`
	MaxYOE                 int      `json:"max_yoe"`
	PrimaryLanguages       []string `json:"primary_languages"`
	IsBackendOrDistributed bool     `json:"is_backend_or_distributed"`
	IsPeopleManager        bool     `json:"is_people_manager"`
	IsFullTime             bool     `json:"is_full_time"`
	Location               string   `json:"location"`
	WorkMode               string   `json:"work_mode"`
	KeyStack               []string `json:"key_stack"`
	WhyFit                 string   `json:"why_fit"`
	Score                  int      `json:"score"`
}

var (
	coreLangTokens = map[string]bool{
		"go": true, "golang": true,
		"typescript": true, "ts": true,
		"javascript": true, "js": true,
		"node": true, "node.js": true, "nodejs": true,
		"react": true, "react.js": true, "reactjs": true,
		"next.js": true, "nextjs": true,
	}

	nonCoreTitleRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:java|spring\s*boot|core\s+java|c\+\+|cpp|c#|\.net|dotnet|kotlin|scala|rust|python)(?:$|[^a-z0-9])`)
	tokenSplitRe   = regexp.MustCompile(`[\s,/()&]+`)

	// All regexes expose group 1 = low, and optional group 2 = high.
	yoeExplicitRe = regexp.MustCompile(`(?i)\b(\d{1,2})(?:\.\d+)?\s*(?:(?:-|–|—|to)\s*(\d{1,2})(?:\.\d+)?)?\s*\+?\s*(?:yoe\b|y\.o\.e\.?)`)
	yoePrefixRe   = regexp.MustCompile(`(?i)\b(?:experience|exp\.?|looking\s+for|requiring|requires?|required|minimum|min\.?|at\s+least|must\s+have|seeking|overall|total|relevant)\s*(?:[:\-–]|of|is|with|around)?\s*(\d{1,2})(?:\.\d+)?\s*(?:(?:-|–|—|to)\s*(\d{1,2})(?:\.\d+)?)?\s*\+?\s*(?:years?|yrs?)\b`)
	yoeRangeRe    = regexp.MustCompile(`(?i)\b(\d{1,2})(?:\.\d+)?\s*(?:-|–|—|to)\s*(\d{1,2})(?:\.\d+)?\s*\+?\s*(?:years?|yrs?)\b`)
	yoeSuffixRe   = regexp.MustCompile(`(?i)\b(\d{1,2})(?:\.\d+)?\s*(?:(?:-|–|—|to)\s*(\d{1,2})(?:\.\d+)?)?\s*\+?\s*(?:years?|yrs?)\s+(?:of\s+)?(?:an?\s+)?(?:[\w-]+\s+){0,5}(?:experienced?|exp\.?)\b`)
	yoePlusRe     = regexp.MustCompile(`(?i)\b(\d{1,2})(?:\.\d+)?\s*\+\s*(?:years?|yrs?)(?:['’]s?)?\s+(?:of|in|with|building|developing|designing|architecting|leading|working|coding|hands[- ]on|software|backend|full[- ]?stack|engineering|professional|industry|relevant|total|overall|proven|deep|strong|commercial|production|experience|exp\.?)\b`)
	yoeParenRe    = regexp.MustCompile(`(?i)\(\s*(\d{1,2})(?:\.\d+)?\s*(?:(?:-|–|—|to)\s*(\d{1,2})(?:\.\d+)?)?\s*\+?\s*(?:years?|yrs?)\s*\)`)

	boilerplatePrefixRe  = regexp.MustCompile(`(?i)(?:\b(?:founded|established|celebrating)\s*|\bfor\s+(?:over|nearly)\s*|\b(?:in\s+business|serving\s+[\w\s]{0,20})\s+for\s*)$`)
	boilerplateSuffixRe  = regexp.MustCompile(`(?i)\b(?:years?|yrs?)\s+(?:ago\b|in\s+business\b|of\s+(?:history|innovation|excellence|combined|collective)\b)`)
	immediatePreferredRe = regexp.MustCompile(`(?i)^\s*(?:(?:of|in|with)\s+)?(?:[\w-]+\s+){0,2}(?:preferred|is\s+a\s+plus|a\s+plus|bonus|optional|nice\s+to\s+have)\b`)
)

func applyScorePolicy(job domain.RawJob, raw extractedEval) domain.Evaluation {
	score := clampScore(raw.Score)
	reasons := make([]string, 0, 3)

	if raw.IsPeopleManager && score > 2 {
		score = 2
		reasons = append(reasons, "[policy: capped, people-management scope in JD]")
	}

	minYOE := raw.MinYOE
	maxYOE := raw.MaxYOE
	rMin, rMax := extractYOEFromText(job.Title + " " + job.Description)
	if rMin > minYOE {
		minYOE = rMin
	}
	if rMax > maxYOE {
		maxYOE = rMax
	}

	if minYOE >= 5 || maxYOE >= 9 {
		if score > 2 {
			score = 2
			reasons = append(reasons, fmt.Sprintf("[policy: capped, requires %d+ YOE]", maxInt(minYOE, 5)))
		}
	} else if minYOE == 4 || maxYOE >= 8 {
		if score > 5 {
			score = 5
			reasons = append(reasons, "[policy: capped at 5, requires 4+ YOE]")
		}
	} else if maxYOE == 7 {
		if score > 6 {
			score = 6
			reasons = append(reasons, "[policy: capped at 6, upper range 7 YOE]")
		}
	}

	hasCore := hasCoreLanguage(raw.PrimaryLanguages)
	hasDeclaredNonCore := len(raw.PrimaryLanguages) > 0 && !hasCore
	// Only fall back to title language when the JD description did not specify primary languages.
	titleSuggestsNonCore := len(raw.PrimaryLanguages) == 0 && titleHasNonCoreLang(job.Title)

	if hasDeclaredNonCore || titleSuggestsNonCore {
		capVal := 4
		if raw.IsBackendOrDistributed && minYOE <= 3 {
			capVal = 6
		}
		if score > capVal {
			score = capVal
			reasons = append(reasons, fmt.Sprintf("[policy: capped at %d, non-core primary stack]", capVal))
		}
	}

	why := strings.TrimSpace(raw.WhyFit)
	if len(reasons) > 0 {
		if why != "" {
			why += " "
		}
		why += strings.Join(reasons, " ")
	}

	return domain.Evaluation{
		Score:      clampScore(score),
		IsFullTime: raw.IsFullTime,
		Location:   raw.Location,
		WorkMode:   raw.WorkMode,
		KeyStack:   raw.KeyStack,
		WhyFit:     why,
	}
}

func hasCoreLanguage(langs []string) bool {
	for _, entry := range langs {
		for _, tok := range tokenSplitRe.Split(strings.ToLower(entry), -1) {
			if tok != "" && coreLangTokens[tok] {
				return true
			}
		}
	}
	return false
}

func titleHasNonCoreLang(title string) bool {
	return nonCoreTitleRe.MatchString(title)
}

func extractYOEFromText(text string) (minYOE, maxYOE int) {
	minYOE, maxYOE = -1, -1
	patterns := []*regexp.Regexp{
		yoeExplicitRe, yoePrefixRe, yoeRangeRe, yoeSuffixRe, yoePlusRe, yoeParenRe,
	}
	for _, re := range patterns {
		for _, idx := range re.FindAllStringSubmatchIndex(text, -1) {
			// Never slice the fractional digit off a decimal (e.g. "2.5" -> "5").
			if idx[2] >= 2 && text[idx[2]-1] == '.' && text[idx[2]-2] >= '0' && text[idx[2]-2] <= '9' {
				continue
			}
			prefixStart := idx[0] - 32
			if prefixStart < 0 {
				prefixStart = 0
			}
			if boilerplatePrefixRe.MatchString(text[prefixStart:idx[0]]) {
				continue
			}

			tailEnd := idx[1] + 36
			if tailEnd > len(text) {
				tailEnd = len(text)
			}
			if boilerplateSuffixRe.MatchString(text[idx[0]:tailEnd]) {
				continue
			}

			tail := strings.ToLower(text[idx[1]:tailEnd])
			if sep := strings.IndexAny(tail, ".\n;,"); sep != -1 {
				tail = tail[:sep]
			}
			if immediatePreferredRe.MatchString(tail) {
				continue
			}

			low, err := strconv.Atoi(text[idx[2]:idx[3]])
			if err != nil || low < 0 || low > 20 {
				continue
			}
			high := -1
			if len(idx) >= 6 && idx[4] != -1 && idx[5] != -1 {
				if h, err := strconv.Atoi(text[idx[4]:idx[5]]); err == nil && h >= low && h <= 25 {
					high = h
				}
			}

			if low > minYOE {
				minYOE = low
			}
			if high > maxYOE {
				maxYOE = high
			}
		}
	}
	return minYOE, maxYOE
}

func clampScore(s int) int {
	if s < 1 {
		return 1
	}
	if s > 10 {
		return 10
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
