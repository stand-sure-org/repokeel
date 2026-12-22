package specguard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const decisionDoc = `# Decisions

**Version:** 0.3 (two rows)
**Date:** 2026-01-01
**Changes:** 0.3: D2 added. 0.2: cites SPEC 0.9 and D77 in passing,
which a changelog may do.

| ID | Decision |
| --- | --- |
| D1 | Use one process. |
| D-2 | Keep data local. |
`

const constitutionDoc = `# Constitution

**Version:** 1.0

| ID | Witness |
| --- | --- |
| W1 | Search finds an old page. |
`

const specDoc = `# Spec

**Version:** 0.4

- **FR-001** Ingest every memo (D1).
- **FR-002a** Forget is final (W1).
`

// docs returns a reader over a fake feature folder, keyed by name as on disk.
func docs(files map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		for k, v := range files {
			if strings.EqualFold(k, name) {
				return v, true
			}
		}
		return "", false
	}
}

func feature() map[string]string {
	return map[string]string{"DECISION.md": decisionDoc, "SPEC.md": specDoc, "constitution": constitutionDoc}
}

func warnsFor(t *testing.T, before, after string, files map[string]string) string {
	t.Helper()
	return strings.Join(checkCitations("DESIGN.md", before, after, docs(files)), "\n")
}

func TestCitationsDefinedAreSilent(t *testing.T) {
	after := "# Design\n\nWe follow D1, D2, D-1, W1, FR-001 and FR-002a. HS256 and BM25 are not IDs.\n"
	if got := warnsFor(t, "", after, feature()); got != "" {
		t.Fatalf("expected no warnings, got %q", got)
	}
}

func TestCitationDangling(t *testing.T) {
	got := warnsFor(t, "", "# Design\n\nPer D9 and W4 and FR-002 and NFR-001.\n", feature())
	for _, want := range []string{"D9 (DECISION.md)", "W4 (constitution", "FR-002 (SPEC.md)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	// SPEC defines no NFR at all, so that family is not checked.
	if strings.Contains(got, "NFR-001") {
		t.Fatalf("a family its home document never defines must be skipped: %q", got)
	}
	if !strings.Contains(got, "(yet)") {
		t.Fatalf("the wording should allow the definition to come later: %q", got)
	}
}

func TestCitationOnlyNewOnesWarn(t *testing.T) {
	before := "# Design\n\nPer D9.\n"
	if got := warnsFor(t, before, before+"\nMore text.\n", feature()); got != "" {
		t.Fatalf("a citation that was already there must not warn again: %q", got)
	}
}

func TestCitationIgnoresChangesAndCode(t *testing.T) {
	after := "# Design\n\n**Version:** 0.2\n**Changes:** 0.2: dropped D9 and\nW8 from the plan.\n\n```\nD10 in code\n```\n"
	if got := warnsFor(t, "", after, feature()); got != "" {
		t.Fatalf("changelog and code citations must not warn: %q", got)
	}
}

func TestCitationDefinitionNeedsARowOrBullet(t *testing.T) {
	files := feature()
	files["constitution"] = constitutionDoc + "\nW2 test is prose, not a definition.\n"
	if got := warnsFor(t, "", "# Design\n\nSee W2.\n", files); !strings.Contains(got, "W2") {
		t.Fatalf("a prose mention must not count as defining W2: %q", got)
	}
}

func TestCitationMissingHomeSkips(t *testing.T) {
	if got := warnsFor(t, "", "# Design\n\nPer D9 and W4.\n", map[string]string{}); got != "" {
		t.Fatalf("without the home documents nothing can be checked: %q", got)
	}
}

func TestCitationFutureVersion(t *testing.T) {
	after := "# Design\n\n**Version:** 0.2\n**Changes:** 0.2: from DECISION 0.11 and SPEC 0.4.\n"
	got := warnsFor(t, "", after, feature())
	if !strings.Contains(got, "DECISION 0.11") || !strings.Contains(got, "0.3") {
		t.Fatalf("0.11 is later than 0.3 and must warn: %q", got)
	}
	if strings.Contains(got, "SPEC 0.4") {
		t.Fatalf("SPEC 0.4 is current: %q", got)
	}
	if got := warnsFor(t, after, after, feature()); got != "" {
		t.Fatalf("an unchanged version citation must not warn again: %q", got)
	}
	if got := warnsFor(t, "", "# Design\n\nBoth orders are asked (DECISION 9.1).\n", feature()); got != "" {
		t.Fatalf("a bare DOC x.y in the body is a section reference: %q", got)
	}
	if got := warnsFor(t, "", "# Design\n\nAs of DECISION v0.9.\n", feature()); !strings.Contains(got, "DECISION 0.9") {
		t.Fatalf("an explicit version in the body must be checked: %q", got)
	}
}

func TestCitationSelfFileUsesAfter(t *testing.T) {
	// Editing SPEC itself: a new FR cited in the same edit is defined by that edit.
	after := specDoc + "- **FR-003** Export nightly (D1), as FR-003 says.\n"
	got := strings.Join(checkCitations("SPEC.md", specDoc, after, docs(feature())), "\n")
	if got != "" {
		t.Fatalf("expected no warnings, got %q", got)
	}
}

func TestCitationsAtEditTime(t *testing.T) {
	root := t.TempDir()
	feat := filepath.Join(root, ".specify", "features", "demo")
	mem := filepath.Join(root, ".specify", "memory")
	for _, d := range []string{feat, mem} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(feat, "decision.md"), decisionDoc) // lower-case name
	write(filepath.Join(mem, "constitution.md"), constitutionDoc)
	design := filepath.Join(feat, "DESIGN.md")
	write(design, "# Design\n")

	res, err := Evaluate(writePayload(design, "# Design\n\nPer D1 and D9 and W1 and W5.\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(res.Warn, "\n")
	if len(res.Ask) != 0 || !strings.Contains(got, "D9") || !strings.Contains(got, "W5") || strings.Contains(got, "D1 ") {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestCitationsUnreadableSiblingNeverAsks(t *testing.T) {
	root := t.TempDir()
	feat := filepath.Join(root, "specs", "demo")
	if err := os.MkdirAll(filepath.Join(feat, "DECISION.md"), 0o755); err != nil { // a directory, not a file
		t.Fatal(err)
	}
	design := filepath.Join(feat, "DESIGN.md")
	res, err := Evaluate(writePayload(design, "# Design\n\nPer D9.\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Ask) != 0 {
		t.Fatalf("rule 5 must never ask: %+v", res)
	}
}

func writePayload(path, content string) []byte {
	b, _ := json.Marshal(map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": path, "content": content}})
	return b
}

func TestRule4NewRequirementWithoutSource(t *testing.T) {
	before := specDoc
	after := specDoc + `- **FR-003** Export nightly.
- **FR-004** Refines FR-001 for retries.
- **FR-005** Owner said so (Q2).
- **FR-006** Ack within 60 s. Source: upstream contract README.
- **FR-007** Per constitution rule 3, keep data local.

## Forget (D2)

- **FR-008** Forget by id.
`
	got := strings.Join(checkCitations("SPEC.md", before, after, docs(feature())), "\n")
	if !strings.Contains(got, "FR-003") {
		t.Fatalf("FR-003 cites nothing and must warn: %q", got)
	}
	for _, ok := range []string{"FR-004", "FR-005", "FR-006", "FR-007", "FR-008"} {
		if strings.Contains(got, ok) {
			t.Fatalf("%s names a source and must not warn: %q", ok, got)
		}
	}
}

func TestRule4OnlyWithDecisionIDs(t *testing.T) {
	files := feature()
	delete(files, "DECISION.md")
	after := specDoc + "- **FR-003** Export nightly.\n"
	if got := strings.Join(checkCitations("SPEC.md", specDoc, after, docs(files)), "\n"); got != "" {
		t.Fatalf("without a DECISION that defines D IDs rule 4 is off: %q", got)
	}
}

func TestRule4RewordIsNotNew(t *testing.T) {
	before := specDoc + "- **FR-003** Export nightly.\n"
	after := specDoc + "- **FR-003** Export every night.\n"
	if got := strings.Join(checkCitations("SPEC.md", before, after, docs(feature())), "\n"); got != "" {
		t.Fatalf("an existing requirement reworded is not new: %q", got)
	}
}
