package release

import (
	"fmt"
	"io"
	"strings"
)

// WriteMarkdown writes the brief as one page, most important first.
func (b *Brief) WriteMarkdown(w io.Writer) error {
	var s strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&s, format+"\n", a...) }
	list := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		line("\n## %s", title)
		for _, i := range items {
			line("- %s", i)
		}
	}

	line("# Release brief: %s %s", b.Repo, b.Version)
	line("\n**%s**. %s", b.Verdict, map[Verdict]string{
		Hold:     "Fix the blockers first.",
		YourCall: "Nothing blocks this release, but look at the points below before you tag.",
		Go:       "No blockers and nothing unknown.",
	}[b.Verdict])
	line("\n- Commit: `%s`", b.Target)
	if b.From != "" {
		line("- Since: %s, %d merge(s)", b.From, len(b.Merges))
	}
	if b.Version != "" {
		line("- Version: %s (%s)", b.Version, b.VersionWhy)
	}
	if cmd := b.TagCommand(); cmd != "" {
		line("\n```sh\n%s\n```", cmd)
	}

	list("Blockers", b.Blockers)
	list("Look at", b.Attention)
	list("Upgrade notes", trimBullets(b.Upgrade))
	if len(b.Critical) > 0 {
		line("\n## Critical files changed")
		for _, label := range sortedKeys(b.Critical) {
			line("- **%s:** %s", label, some(b.Critical[label], 12))
		}
	}
	line("\n## Evidence")
	if len(b.Passed) == 0 {
		line("- Passed on this exact commit: none")
	} else {
		line("- Passed on this exact commit: %s", strings.Join(b.Passed, ", "))
	}
	for _, e := range b.EarlierOnly {
		line("- Passed only on `%s`: %s. Changed since: %s", short(e.SHA), e.Workflow, orNone(some(e.FilesChanged, 12)))
	}
	if len(b.Merges) > 0 {
		line("\n## Merged since %s", b.From)
		for _, m := range b.Merges {
			line("- %s %s", m.Label(), m.Title)
		}
	}
	line("\n## Rollback")
	if b.From == "" {
		line("- There is no earlier release to go back to.")
	} else {
		line("- The previous release is %s. Check the upgrade notes for changes that going back won't undo.", b.From)
	}
	_, err := io.WriteString(w, s.String())
	return err
}

func some(items []string, limit int) string {
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:limit], ", "), len(items)-limit)
}

func orNone(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}

func trimBullets(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.TrimPrefix(s, "- ")
	}
	return out
}
