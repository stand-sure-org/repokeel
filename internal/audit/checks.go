package audit

import (
	"bufio"
	"os"
	"regexp"
	"sort"
	"strings"
)

// DefaultStandardCheckPatterns matches common CI security and quality check names.
// Organizations with custom workflow job names can override these via `--checks-file`
// or `audit.standard_checks` in ~/.config/repokeel/config.yaml.
var DefaultStandardCheckPatterns = []string{
	`^SAST \(Semgrep\)$`,
	`^Secrets? (Detection )?\(Git[Ll]eaks\)$`,
	`^CodeQL`,
	`^Semgrep`,
	`^Git[Ll]eaks`,
}

// CheckMatcher evaluates whether a check-run name matches org standard merge gates.
type CheckMatcher struct {
	regexps []*regexp.Regexp
}

// CompileCheckMatcher compiles regex patterns (ignoring blank lines and # comments).
func CompileCheckMatcher(patterns []string) (*CheckMatcher, error) {
	var res []*regexp.Regexp
	for _, raw := range patterns {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		re, err := regexp.Compile(line)
		if err != nil {
			return nil, err
		}
		res = append(res, re)
	}
	return &CheckMatcher{regexps: res}, nil
}

// LoadCheckMatcherFile loads regex patterns from path; if path is empty, falls back to
// fallbackPatterns (or DefaultStandardCheckPatterns when fallbackPatterns is empty).
func LoadCheckMatcherFile(path string, fallbackPatterns ...string) (*CheckMatcher, error) {
	if path == "" {
		if len(fallbackPatterns) > 0 {
			return CompileCheckMatcher(fallbackPatterns)
		}
		return CompileCheckMatcher(DefaultStandardCheckPatterns)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return CompileCheckMatcher(lines)
}

// Matches reports whether name matches any configured standard-check pattern.
func (m *CheckMatcher) Matches(name string) bool {
	for _, re := range m.regexps {
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

// CheckRunRef identifies a check run by context name and GitHub App ID.
type CheckRunRef struct {
	Name  string `json:"name"`
	AppID int    `json:"app_id,omitempty"`
}

// DiffChecks computes missing required checks and unrequired standard checks.
// When observed is empty (no CI observed), missing and unrequired are both nil
// so we never require checks on repos with no CI.
func DiffChecks(required []string, observed []CheckRunRef, matcher *CheckMatcher) (missing []string, unrequired []string) {
	if len(observed) == 0 {
		return nil, nil
	}
	obsMap := make(map[string]CheckRunRef, len(observed))
	for _, o := range observed {
		obsMap[o.Name] = o
	}
	reqSet := make(map[string]bool, len(required))
	for _, r := range required {
		reqSet[r] = true
		if _, ok := obsMap[r]; !ok {
			missing = append(missing, r)
		}
	}
	for name := range obsMap {
		if !reqSet[name] && matcher != nil && matcher.Matches(name) {
			unrequired = append(unrequired, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(unrequired)
	return missing, unrequired
}
