package specguard_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/specguard"
)

const constitution = `# Widget constitution

**Version:** 0.1
**Date:** 2026-01-01

## Rules

1. **Local.** Widgets never leave the machine. A client the owner has approved
   may read them.
2. **Counted.** Every widget is stored or reported.

### III. Test first

Write the test before the code.

## Witnesses

| # | Witness | Rule | State |
|---|---------|------|-------|
| W1 | A lost widget shows up in the report | 2 | unproven |
| W2 | Nothing is sent with the network off | 1 | unproven |
`

const plan = "# Plan\n\n## Increment 1\n\n- [ ] Store widgets\n\n## Increment 2\n\n- [ ] Report widgets\n"

const evidence = "\n```\n$ make check\nok 12 passed\n```\n"

const (
	constitutionPath = ".specify/memory/constitution.md"
	planPath         = ".specify/features/widgets/PLAN.md"
	specPath         = ".specify/features/widgets/SPEC.md"
)

// payload builds the JSON Claude Code sends to a PreToolUse hook.
func payload(t *testing.T, tool string, input map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id": "s", "cwd": "/", "hook_event_name": "PreToolUse",
		"tool_name": tool, "tool_input": input, "tool_use_id": "t",
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func evaluate(t *testing.T, in []byte) specguard.Result {
	t.Helper()
	res, err := specguard.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return res
}

func TestEvaluateEdit(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		before   string
		old, new string
		all      bool
		ask      string // substring of an ask reason; empty means no ask
		warn     string // substring of a warning; empty means no warning
	}{
		// Constitution, whatever its format.
		{name: "numbered rule removed", path: constitutionPath, before: constitution,
			old: "2. **Counted.** Every widget is stored or reported.\n", new: "", ask: "Counted"},
		{name: "numbered rule loosened", path: constitutionPath, before: constitution,
			old: "never leave", new: "rarely leave", ask: "Local"},
		{name: "wrapped line of a rule loosened", path: constitutionPath, before: constitution,
			old: "may read them.", new: "may copy them.", ask: "Local"},
		{name: "rule extended on a continuation line", path: constitutionPath, before: constitution,
			old: "stored or reported.", new: "stored or reported.\n   Except on Tuesdays.", ask: "Counted"},
		{name: "heading principle reworded", path: constitutionPath, before: constitution,
			old: "Write the test before the code.", new: "Write the test when convenient.", ask: "Write the test"},
		{name: "witness removed", path: constitutionPath, before: constitution,
			old: "| W1 | A lost widget shows up in the report | 2 | unproven |\n", new: "", ask: "W1"},
		{name: "witness marked proven", path: constitutionPath, before: constitution,
			old: "network off | 1 | unproven |", new: "network off | 1 | proven |", ask: "W2"},
		{name: "rules commented out", path: constitutionPath, before: constitution,
			old: "## Rules\n", new: "<!--\n\n## Rules\n", ask: "hide"},
		{name: "rule order changed", path: constitutionPath, before: "a rule\n\nb rule\n",
			old: "a rule\n\nb rule\n", new: "b rule\n\na rule\n", ask: "rule"},
		{name: "rule added warns", path: constitutionPath, before: constitution,
			old: "### III.", new: "3. **Small.** Widgets fit in memory.\n\n### III.", warn: "Small"},
		{name: "reflowing a rule is silent", path: constitutionPath, before: constitution,
			old: "approved\n   may read", new: "approved may\n   read"},
		{name: "version bump is silent", path: constitutionPath, before: constitution,
			old: "**Version:** 0.1\n**Date:** 2026-01-01", new: "**Version:** 0.2\n**Date:** 2026-02-02"},

		{name: "text wrapped under a metadata field is compared", path: constitutionPath,
			before: "**Date:** today\nWidgets never leave.\n", old: "never", new: "may", ask: "Widgets never leave"},

		// Feature files.
		{name: "increment done without evidence", path: planPath, before: plan,
			old: "- [ ] Store widgets", new: "- [x] Store widgets", ask: "Store widgets"},
		{name: "evidence in another section does not count", path: planPath, before: plan + evidence,
			old: "- [ ] Store widgets", new: "- [x] Store widgets", ask: "Store widgets"},
		{name: "increment done with evidence", path: planPath, before: plan,
			old: "- [ ] Store widgets\n", new: "- [x] Store widgets\n" + evidence},
		{name: "a command with no output is not evidence", path: planPath, before: plan,
			old: "- [ ] Store widgets\n", new: "- [x] Store widgets\n\n```\n$ make check\n```\n", ask: "Store widgets"},
		{name: "heading marked done", path: planPath, before: plan,
			old: "## Increment 1", new: "## Increment 1 ✅", ask: "Increment 1"},
		{name: "status line marked complete", path: planPath, before: plan + "\n**Status:** in progress\n",
			old: "in progress", new: "Complete", ask: "Status"},
		{name: "already done line elsewhere is silent", path: planPath, before: "- [x] Old\n\nnotes\n",
			old: "notes", new: "more notes"},
		{name: "done marker inside a code block is ignored", path: planPath, before: plan,
			old: "# Plan\n", new: "# Plan\n\n```\n- [x] sample\n```\n"},
		{name: "unfinished status is silent", path: planPath, before: plan,
			old: "# Plan\n", new: "# Plan\n\n**Status:** not complete\n"},
		{name: "witness reworded in a spec", path: specPath, before: "# Spec\n\n- **W3** Ten widgets survive\n",
			old: "Ten", new: "Some", ask: "W3"},
		{name: "requirement reworded in a spec is silent", path: specPath, before: "# Spec\n\n- **FR-1** Ten widgets\n",
			old: "Ten", new: "Some"},

		// Text the tool may still match but the guard can't find.
		{name: "old text not found", path: constitutionPath, before: constitution,
			old: "no such text", new: "x", ask: "can't evaluate"},
		{name: "CRLF file", path: constitutionPath, before: strings.ReplaceAll(constitution, "\n", "\r\n"),
			old: "## Rules\n\n1. **Local.** Widgets never", new: "## Rules\n\n1. **Local.** Widgets rarely", ask: "Local"},
		{name: "replace_all", path: constitutionPath, before: constitution,
			old: "unproven", new: "proven", all: true, ask: "W2"},

		// Outside the guard's scope.
		{name: "other file", path: "README.md", before: constitution, old: "never leave", new: "rarely leave"},
		{name: "review note", path: ".specify/features/widgets/reviews/plan.md", before: plan, old: "[ ]", new: "[x]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := writeFile(t, t.TempDir(), tt.path, tt.before)
			res := evaluate(t, payload(t, "Edit", map[string]any{
				"file_path": p, "old_string": tt.old, "new_string": tt.new, "replace_all": tt.all,
			}))
			check(t, "ask", res.Ask, tt.ask)
			check(t, "warn", res.Warn, tt.warn)
		})
	}
}

func check(t *testing.T, kind string, got []string, want string) {
	t.Helper()
	if want == "" {
		if len(got) > 0 {
			t.Errorf("unexpected %s: %q", kind, got)
		}
		return
	}
	if !strings.Contains(strings.Join(got, "\n"), want) {
		t.Errorf("%s = %q, want one containing %q", kind, got, want)
	}
}

func TestEvaluateWrite(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, constitutionPath, constitution)

	res := evaluate(t, payload(t, "Write", map[string]any{"file_path": p, "content": ""}))
	check(t, "ask", res.Ask, "Local")

	res = evaluate(t, payload(t, "Write", map[string]any{"file_path": p, "content": constitution}))
	check(t, "ask", res.Ask, "")

	fresh := filepath.Join(root, ".specify/features/new/PLAN.md")
	res = evaluate(t, payload(t, "Write", map[string]any{"file_path": fresh, "content": plan}))
	check(t, "ask", res.Ask, "")
	res = evaluate(t, payload(t, "Write", map[string]any{"file_path": fresh, "content": "- [x] all of it\n"}))
	check(t, "ask", res.Ask, "all of it")
}

func TestScopeCoversLayoutsCasesAndSymlinks(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		"specs/a/tasks.md", ".specify/specs/a/plan.md", ".specify/features/a/Plan.md", ".SPECIFY/Features/b/PLAN.MD",
	} {
		p := writeFile(t, root, rel, plan)
		res := evaluate(t, payload(t, "Edit", map[string]any{"file_path": p, "old_string": "[ ] Store", "new_string": "[x] Store"}))
		if len(res.Ask) == 0 {
			t.Errorf("%s: want ask", rel)
		}
	}

	target := writeFile(t, root, constitutionPath, constitution)
	link := filepath.Join(root, "notes.md")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	res := evaluate(t, payload(t, "Edit", map[string]any{"file_path": link, "old_string": "never", "new_string": "rarely"}))
	check(t, "ask", res.Ask, "Local")
}

func TestCannotEvaluateAsks(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, constitutionPath, "rule \xff\xfe\n")
	res := evaluate(t, payload(t, "Write", map[string]any{"file_path": p, "content": "x"}))
	check(t, "ask", res.Ask, "can't evaluate")

	dir := filepath.Join(root, "d", constitutionPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	res = evaluate(t, payload(t, "Write", map[string]any{"file_path": dir, "content": "x"}))
	check(t, "ask", res.Ask, "can't evaluate")
}

func TestMalformedInputIsAnError(t *testing.T) {
	for name, in := range map[string][]byte{
		"empty":         nil,
		"not JSON":      []byte("hello"),
		"unknown tool":  payload(t, "write_file", map[string]any{"path": "x"}),
		"old path name": payload(t, "Write", map[string]any{"path": "/x/" + constitutionPath, "content": "x"}),
		"no content":    payload(t, "Write", map[string]any{"file_path": "/x/" + constitutionPath}),
		"no new_string": payload(t, "Edit", map[string]any{"file_path": "/x/" + constitutionPath, "old_string": "a"}),
	} {
		if _, err := specguard.Evaluate(in); err == nil {
			t.Errorf("%s: want an error so the hook fails closed", name)
		}
	}
}

func TestHookOutput(t *testing.T) {
	if out, err := (specguard.Result{}).HookOutput(); err != nil || len(out) != 0 {
		t.Errorf("no findings must print nothing, so normal permissions apply; got %q, %v", out, err)
	}

	type hookOut struct {
		SystemMessage string `json:"systemMessage"`
		Specific      struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
			Context  string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	decode := func(r specguard.Result) hookOut {
		t.Helper()
		b, err := r.HookOutput()
		if err != nil {
			t.Fatal(err)
		}
		var h hookOut
		if err := json.Unmarshal(b, &h); err != nil {
			t.Fatalf("%v in %s", err, b)
		}
		return h
	}

	h := decode(specguard.Result{Ask: []string{"rule gone"}, Warn: []string{"rule added"}})
	if h.Specific.Event != "PreToolUse" || h.Specific.Decision != "ask" || !strings.Contains(h.Specific.Reason, "rule gone") {
		t.Errorf("ask output = %+v", h)
	}
	if !strings.Contains(h.SystemMessage, "rule added") {
		t.Errorf("warning missing from ask output: %+v", h)
	}
	h = decode(specguard.Result{Warn: []string{"rule added"}})
	if h.Specific.Decision != "" || !strings.Contains(h.SystemMessage, "rule added") || !strings.Contains(h.Specific.Context, "rule added") {
		t.Errorf("warn output = %+v", h)
	}
}
