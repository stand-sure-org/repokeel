package specguard

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type docKind int

const (
	kindOther docKind = iota
	kindConstitution
	kindPlan    // plan.md and tasks.md: track completion
	kindFeature // other feature documents
)

// maxReported bounds how many findings of one kind are listed in a message.
const maxReported = 5

// maxCells bounds the block comparison; larger changes go to the human.
const maxCells = 25_000_000

// classify decides whether a path is a guarded document. It ignores case, for
// case-insensitive filesystems, and looks through symlinks.
func classify(path string) docKind {
	if k := classifyPath(path); k != kindOther {
		return k
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return classifyPath(resolved)
	}
	return kindOther
}

func classifyPath(path string) docKind {
	parts := strings.Split(strings.ToLower(filepath.ToSlash(filepath.Clean(path))), "/")
	n := len(parts)
	at := func(back int) string { // at(1) is the file name
		if back > n {
			return ""
		}
		return parts[n-back]
	}
	if at(1) == "constitution.md" && at(2) == "memory" && at(3) == ".specify" {
		return kindConstitution
	}
	// <root>/<feature>/<file>, where <root> is specs or .specify/features.
	if at(3) != "specs" && (at(3) != "features" || at(4) != ".specify") {
		return kindOther
	}
	switch at(1) {
	case "plan.md", "tasks.md":
		return kindPlan
	case "decision.md", "spec.md", "design.md":
		return kindFeature
	}
	return kindOther
}

func compare(kind docKind, before, after string) (Result, error) {
	var res Result
	var err error
	if kind == kindConstitution {
		res, err = compareConstitution(before, after)
	} else {
		res, err = compareWitnesses(before, after)
	}
	if err != nil {
		return Result{}, err
	}
	if kind == kindPlan {
		res.Ask = append(res.Ask, unprovenCompletions(before, after)...)
	}
	return res, nil
}

// compareConstitution asks about any existing text that is removed, reworded or
// moved. Constitutions have no common format, so this doesn't try to tell rules
// from prose. New text only warns, unless it could hide what follows it.
func compareConstitution(before, after string) (Result, error) {
	removed, added, err := diffBlocks(blocks(before), blocks(after))
	if err != nil {
		return Result{}, err
	}
	var res Result
	if len(removed) > 0 {
		res.Ask = append(res.Ask, "changes or removes constitution text, which only the owner may do: "+list(removed))
	}
	if before == "" {
		return res, nil
	}
	var hiding, plain []string
	for _, b := range added {
		if strings.Contains(b, "<!--") || strings.Contains(b, "-->") || fenceRE.MatchString(b) {
			hiding = append(hiding, b)
		} else {
			plain = append(plain, b)
		}
	}
	if len(hiding) > 0 {
		res.Ask = append(res.Ask, "adds a comment or code block that could hide constitution text: "+list(hiding))
	}
	if len(removed) == 0 && len(plain) > 0 {
		res.Warn = append(res.Warn, "adds to the constitution: "+list(plain))
	}
	return res, nil
}

// compareWitnesses asks about witness rows or bullets (W1, W-2) that are
// removed or reworded in a feature document.
func compareWitnesses(before, after string) (Result, error) {
	removed, _, err := diffBlocks(witnesses(before), witnesses(after))
	if err != nil || len(removed) == 0 {
		return Result{}, err
	}
	return Result{Ask: []string{"changes or removes a witness, which only the owner may do: " + list(removed)}}, nil
}

var (
	fenceRE     = regexp.MustCompile("^(?:```|~~~)")
	listItemRE  = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s`)
	headingRE   = regexp.MustCompile(`^#{1,6}\s`)
	metadataRE  = regexp.MustCompile(`(?i)^\**(?:version|date|changes)\b\**:`)
	boldFieldRE = regexp.MustCompile(`^\*\*[^*]+:\*\*`)
	witnessRE   = regexp.MustCompile("^(?:[-*+]\\s+|\\|\\s*|#{1,6}\\s+|\\d+[.)]\\s+)?[*_`]*W-?\\d+[a-z]?\\b")

	doneRE    = regexp.MustCompile(`(?i)^[-*+]\s+\[x\]|✅|^#{1,6}\s.*(?:\(done\)|[:—-]\s*(?:done|completed?)\W*$)|\|\s*\**(?:done|completed?)\**\s*\||^\**(?:status|state)\b\**:?\**:?\s*(?:✓\s*)?(?:done|completed?)\b`)
	commandRE = regexp.MustCompile(`^\$\s+\S`)
)

// blocks splits Markdown into headings, list items, table rows, paragraphs and
// code blocks, with whitespace collapsed so that reflowing text isn't a change.
// Lines holding a version, date or changes field are dropped.
func blocks(text string) []string {
	var out, cur []string
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.Join(strings.Fields(strings.Join(cur, " ")), " "))
			cur = nil
		}
	}
	fence := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			cur = append(cur, line)
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				flush()
				fence = ""
			}
			continue
		}
		switch {
		case line == "":
			flush()
		case fenceRE.MatchString(line):
			flush()
			fence = line[:3]
			cur = append(cur, line)
		case metadataRE.MatchString(line):
			flush()
		case headingRE.MatchString(line), strings.HasPrefix(line, "|"):
			flush()
			cur = append(cur, line)
			flush()
		case listItemRE.MatchString(line), boldFieldRE.MatchString(line):
			flush()
			cur = append(cur, line)
		default:
			cur = append(cur, line)
		}
	}
	flush()
	return out
}

func witnesses(text string) []string {
	return slices.DeleteFunc(blocks(text), func(b string) bool { return !witnessRE.MatchString(b) })
}

// diffBlocks returns the blocks of before that don't survive, in order, in
// after, and the blocks of after that are new.
func diffBlocks(before, after []string) (removed, added []string, err error) {
	for len(before) > 0 && len(after) > 0 && before[0] == after[0] {
		before, after = before[1:], after[1:]
	}
	for len(before) > 0 && len(after) > 0 && before[len(before)-1] == after[len(after)-1] {
		before, after = before[:len(before)-1], after[:len(after)-1]
	}
	if len(before)*len(after) > maxCells {
		return nil, nil, errors.New("the change is too large to compare")
	}
	// Longest common subsequence, so that a moved block counts as changed.
	width := len(after) + 1
	lcs := make([]int, (len(before)+1)*width)
	for i := len(before) - 1; i >= 0; i-- {
		for j := len(after) - 1; j >= 0; j-- {
			if before[i] == after[j] {
				lcs[i*width+j] = lcs[(i+1)*width+j+1] + 1
			} else {
				lcs[i*width+j] = max(lcs[(i+1)*width+j], lcs[i*width+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(before) && j < len(after) {
		switch {
		case before[i] == after[j]:
			i, j = i+1, j+1
		case lcs[(i+1)*width+j] >= lcs[i*width+j+1]:
			removed = append(removed, before[i])
			i++
		default:
			added = append(added, after[j])
			j++
		}
	}
	return append(removed, before[i:]...), append(added, after[j:]...), nil
}

// section is the text under one heading, split into prose lines and evidence.
type section struct {
	lines       []string // outside code blocks, whitespace collapsed
	hasEvidence bool     // a code block with a "$ command" line and its output
}

func sections(text string) []section {
	out := []section{{}}
	fence, sawCommand := "", false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.Join(strings.Fields(raw), " ")
		cur := &out[len(out)-1]
		switch {
		case fence != "":
			switch {
			case strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "":
				fence = ""
			case commandRE.MatchString(line):
				sawCommand = true
			case line != "" && sawCommand:
				cur.hasEvidence = true
			}
		case fenceRE.MatchString(line):
			fence, sawCommand = line[:3], false
		case headingRE.MatchString(line):
			out = append(out, section{lines: []string{line}})
		case line != "":
			cur.lines = append(cur.lines, line)
		}
	}
	return out
}

// unprovenCompletions reports lines newly marked done in a section that records
// no command and output.
func unprovenCompletions(before, after string) []string {
	was := map[string]int{}
	for _, s := range sections(before) {
		for _, l := range s.lines {
			was[l]++
		}
	}
	var found []string
	for _, s := range sections(after) {
		for _, l := range s.lines {
			if was[l] > 0 {
				was[l]--
				continue
			}
			if doneRE.MatchString(l) && !s.hasEvidence {
				found = append(found, l)
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	return []string{"marks work done, but its section has no code block showing a `$ command` and its output: " + list(found)}
}

func list(items []string) string {
	shown := make([]string, 0, maxReported)
	for _, it := range items[:min(len(items), maxReported)] {
		if r := []rune(it); len(r) > 120 {
			it = string(r[:120]) + "…"
		}
		shown = append(shown, fmt.Sprintf("%q", it))
	}
	s := strings.Join(shown, ", ")
	if extra := len(items) - maxReported; extra > 0 {
		s += fmt.Sprintf(" and %d more", extra)
	}
	return s
}
