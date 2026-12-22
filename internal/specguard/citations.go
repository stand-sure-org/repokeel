package specguard

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Rule 5, warn only: an edit to a feature document newly cites an ID that its
// home document doesn't define, or a version of a sibling document later than
// that document's current one. Nothing here may ask: a sibling that can't be
// read only means that part isn't checked.

// docSource returns a sibling document by role: "DECISION.md", "SPEC.md",
// "DESIGN.md" or "PLAN.md" (any case), or "constitution". ok is false when the
// document is missing or unreadable.
type docSource func(role string) (text string, ok bool)

// family is an ID prefix and the documents that define it.
type family struct {
	prefix string
	homes  []string
}

var families = []family{
	{"D", []string{"DECISION.md"}},
	{"W", []string{"constitution", "SPEC.md"}},
	{"FR", []string{"SPEC.md"}},
	{"NFR", []string{"SPEC.md"}},
}

var (
	citeRE = regexp.MustCompile(`\b(NFR|FR|D|W)-?(\d+[a-z]?)\b`)
	// A definition starts a table row, list item or heading, or opens with bold.
	defRE     = regexp.MustCompile("^(?:(?:[-*+]\\s+|\\|\\s*|#{1,6}\\s+|\\d+[.)]\\s+)[*_`]*|[*_`]+)(NFR|FR|D|W)-?(\\d+[a-z]?)\\b")
	versionRE = regexp.MustCompile(`(?i)^\*{0,2}version\*{0,2}:\*{0,2}\s*v?(\d+(?:\.\d+)+)`)
	docVerRE  = regexp.MustCompile(`\b(DECISION|SPEC|DESIGN|PLAN)(?:\.md)?\s+v?(\d+(?:\.\d+)+)\b`)
	// Outside the header a bare "DESIGN 9.1" is usually a section, so a version
	// there must say so: "DESIGN v1.2" or "DESIGN version 1.2".
	bodyVerRE   = regexp.MustCompile(`\b(DECISION|SPEC|DESIGN|PLAN)(?:\.md)?\s+(?:v|version\s+)(\d+(?:\.\d+)+)\b`)
	changesLine = regexp.MustCompile(`(?i)^\**changes\b\**:`)
)

// checkCitations returns rule 5 warnings for the edit of path from before to after.
func checkCitations(path, before, after string, read docSource) []string {
	self := strings.ToUpper(filepath.Base(path))
	get := func(role string) (string, bool) {
		if strings.EqualFold(role, self) {
			return after, true
		}
		return read(role)
	}

	var warns []string
	if w := danglingIDs(before, after, get); w != "" {
		warns = append(warns, w)
	}
	if w := futureVersions(self, before, after, get); w != "" {
		warns = append(warns, w)
	}
	if w := unsourcedRequirements(before, after, get); w != "" {
		warns = append(warns, w)
	}
	return warns
}

// Rule 4, warn only: a new requirement names no source. A source is another
// ID (D, W, FR, NFR), an owner answer (Q3), a constitution rule ("rule 3"), or
// a "source:" note, in the requirement or in its section heading. The rule is
// on only when the feature's DECISION defines D IDs, so that there is
// something to cite.
var (
	reqDefRE = regexp.MustCompile("^(?:(?:[-*+]\\s+|\\|\\s*|#{1,6}\\s+|\\d+[.)]\\s+)[*_`]*|[*_`]+)(N?FR)-?(\\d+[a-z]?)\\b")
	sourceRE = regexp.MustCompile(`(?i)\bQ-?\d+\b|\brule\s+(?:\d+|[IVXLC]+)\b|\bsource:`)
)

func unsourcedRequirements(before, after string, get docSource) string {
	decision, ok := get("DECISION.md")
	if !ok || !definesPrefix(definedIDs(decision), "D") {
		return ""
	}
	had := map[string]bool{}
	for _, r := range requirements(before) {
		had[r.key] = true
	}
	var missing []string
	for _, r := range requirements(after) {
		if !had[r.key] && !r.sourced {
			missing = append(missing, r.text)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "new requirements name no source (a D, W, FR or Q ID, a constitution rule, or a `source:` note): " +
		strings.Join(missing, ", ")
}

type requirement struct {
	key, text string
	sourced   bool
}

func requirements(text string) []requirement {
	var out []requirement
	heading := ""
	for _, b := range blocks(text) {
		m := reqDefRE.FindStringSubmatchIndex(b)
		if headingRE.MatchString(b) && m == nil {
			heading = b
			continue
		}
		if m == nil {
			continue
		}
		key := b[m[2]:m[3]] + b[m[4]:m[5]]
		rest := b[:m[0]] + b[m[1]:] // the block without its own ID
		sourced := sourceRE.MatchString(rest) || sourceRE.MatchString(heading) ||
			citesOther(rest, key) || citesOther(heading, key)
		out = append(out, requirement{key: key, text: b[m[2]:m[5]], sourced: sourced})
	}
	return out
}

// citesOther reports whether text cites an ID other than self.
func citesOther(text, self string) bool {
	for _, m := range citeRE.FindAllStringSubmatch(text, -1) {
		if normID(m[1], m[2]) != self {
			return true
		}
	}
	return false
}

func definesPrefix(ids map[string]bool, prefix string) bool {
	for id := range ids {
		if idPrefix(id) == prefix {
			return true
		}
	}
	return false
}

func danglingIDs(before, after string, get docSource) string {
	had := map[string]bool{}
	for _, c := range citedIDs(before) {
		had[c.key] = true
	}
	defined := map[string]map[string]bool{} // home -> ids
	definesAny := func(home, prefix string) bool {
		for id := range defined[home] {
			if idPrefix(id) == prefix {
				return true
			}
		}
		return false
	}
	load := func(home string) bool {
		if _, done := defined[home]; done {
			return true
		}
		text, ok := get(home)
		if !ok {
			return false
		}
		defined[home] = definedIDs(text)
		return true
	}

	var missing []string
	seen := map[string]bool{}
	for _, c := range citedIDs(after) {
		id := c.key
		if had[id] || seen[id] {
			continue
		}
		seen[id] = true
		fam := familyOf(idPrefix(id))
		checked, found := false, false
		for _, home := range fam.homes {
			if !load(home) || !definesAny(home, fam.prefix) {
				continue
			}
			checked = true
			if defined[home][id] {
				found = true
				break
			}
		}
		if checked && !found {
			missing = append(missing, fmt.Sprintf("%s (%s)", c.text, homeNames(fam, defined)))
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "cites IDs that are not defined (yet): " + strings.Join(missing, ", ")
}

func homeNames(fam family, defined map[string]map[string]bool) string {
	var names []string
	for _, h := range fam.homes {
		if _, ok := defined[h]; ok {
			if h == "constitution" {
				h = "constitution.md"
			}
			names = append(names, h)
		}
	}
	return strings.Join(names, " or ")
}

func familyOf(prefix string) family {
	for _, f := range families {
		if f.prefix == prefix {
			return f
		}
	}
	return family{}
}

func idPrefix(id string) string {
	return strings.TrimRight(id, "0123456789abcdefghijklmnopqrstuvwxyz-")
}

// normID writes an ID without its hyphen, so D-5 and D5 are the same.
func normID(prefix, num string) string { return prefix + num }

// proseLines returns the lines outside code blocks and outside the
// **Changes:** paragraph, where old IDs are mentioned in passing.
func proseLines(text string) []string {
	var out []string
	fence, inChanges := "", false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case fence != "":
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		case fenceRE.MatchString(line):
			fence = line[:3]
			continue
		case changesLine.MatchString(line):
			inChanges = true
			continue
		case line == "" || headingRE.MatchString(line) || metadataRE.MatchString(line):
			inChanges = false
		}
		if !inChanges {
			out = append(out, line)
		}
	}
	return out
}

// cite is one citation: key is the normalized ID, text as written.
type cite struct{ key, text string }

func citedIDs(text string) []cite {
	var ids []cite
	for _, line := range proseLines(text) {
		for _, m := range citeRE.FindAllStringSubmatch(line, -1) {
			ids = append(ids, cite{normID(m[1], m[2]), m[0]})
		}
	}
	return ids
}

func definedIDs(text string) map[string]bool {
	ids := map[string]bool{}
	for _, line := range proseLines(text) {
		if m := defRE.FindStringSubmatch(line); m != nil {
			ids[normID(m[1], m[2])] = true
		}
	}
	return ids
}

// futureVersions warns when the edit newly cites a version of a sibling that
// is later than the sibling's own **Version:** line.
func futureVersions(self, before, after string, get docSource) string {
	had := map[string]bool{}
	for _, c := range docVersionCites(before) {
		had[c[0]+" "+c[1]] = true
	}
	var found []string
	for _, c := range docVersionCites(after) {
		doc, ver := c[0], c[1]
		key := doc + " " + ver
		if had[key] || doc+".MD" == self {
			continue
		}
		had[key] = true
		text, ok := get(doc + ".md")
		if !ok {
			continue
		}
		cur := docVersion(text)
		if cur != "" && compareVersions(ver, cur) > 0 {
			found = append(found, fmt.Sprintf("%s %s (%s.md is at %s)", doc, ver, doc, cur))
		}
	}
	if len(found) == 0 {
		return ""
	}
	sort.Strings(found)
	return "cites a version later than the document's own: " + strings.Join(found, ", ")
}

func docVersionCites(text string) [][2]string {
	var out [][2]string
	fence, inHeader := "", false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if fenceRE.MatchString(line) {
			fence = line[:3]
			continue
		}
		switch {
		case metadataRE.MatchString(line):
			inHeader = true
		case line == "" || headingRE.MatchString(line):
			inHeader = false
		}
		re := bodyVerRE
		if inHeader {
			re = docVerRE
		}
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			out = append(out, [2]string{m[1], m[2]})
		}
	}
	return out
}

func docVersion(text string) string {
	for _, raw := range strings.Split(text, "\n") {
		if m := versionRE.FindStringSubmatch(strings.TrimSpace(raw)); m != nil {
			return m[1]
		}
	}
	return ""
}

// compareVersions compares dotted numbers numerically, so 0.11 > 0.7.
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(as), len(bs)); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

// featureDocs returns the feature folder and constitution path for a guarded
// feature document, in any of the three layouts.
func featureDocs(path string) (featureDir, constitution string) {
	featureDir = filepath.Dir(path)
	root := filepath.Dir(featureDir) // specs or features
	parent := filepath.Dir(root)
	if strings.EqualFold(filepath.Base(parent), ".specify") {
		return featureDir, filepath.Join(parent, "memory", "constitution.md")
	}
	return featureDir, filepath.Join(parent, ".specify", "memory", "constitution.md")
}
