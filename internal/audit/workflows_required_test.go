package audit_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

const reviewRef = "acme-org/ci/.github/workflows/review.yml"

func workflowEntries(files map[string]string) string {
	type obj struct {
		Text string `json:"text"`
	}
	type entry struct {
		Name   string `json:"name"`
		Type   string `json:"type"`
		Object obj    `json:"object"`
	}
	var entries []entry
	for name, text := range files {
		entries = append(entries, entry{Name: name, Type: "blob", Object: obj{Text: text}})
	}
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"repository": map[string]any{"object": map[string]any{"entries": entries}}}})
	return string(b)
}

func TestRequiredReusableWorkflow(t *testing.T) {
	ctx := context.Background()
	policy, err := audit.NewWorkflowPolicy(nil, nil, nil, []string{reviewRef})
	if err != nil || policy == nil {
		t.Fatalf("a required workflow alone must enable the policy: policy=%v err=%v", policy, err)
	}

	missing := []audit.WorkflowFinding{{Kind: audit.FindingMissingRequired, Uses: reviewRef}}
	for _, tc := range []struct {
		name  string
		repo  string
		files map[string]string // nil = no workflows directory
		want  []audit.WorkflowFinding
	}{
		{name: "no workflows directory", repo: "demo", want: missing},
		{name: "other workflows only", repo: "demo",
			files: map[string]string{"ci.yml": "jobs: {b: {uses: acme-org/ci/.github/workflows/build.yml@main}}"}, want: missing},
		{name: "caller under any file name", repo: "demo",
			files: map[string]string{"pr.yaml": "jobs: {review: {uses: acme-org/ci/.github/workflows/review.yml@main}}"}},
		{name: "case-insensitive and pinned to a sha", repo: "demo",
			files: map[string]string{"pr.yml": "jobs: {review: {uses: ACME-org/CI/.github/workflows/review.yml@0123abcd}}"}},
		{name: "a step using the path is not a caller", repo: "demo",
			files: map[string]string{"pr.yml": "jobs: {r: {steps: [{uses: acme-org/ci/.github/workflows/review.yml@main}]}}"}, want: missing},
		{name: "local call elsewhere does not count", repo: "demo",
			files: map[string]string{"pr.yml": "jobs: {review: {uses: ./.github/workflows/review.yml}}"}, want: missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := execx.Result{Stdout: `{"data":{"repository":{"object":null}}}`}
			if tc.files != nil {
				res = execx.Result{Stdout: workflowEntries(tc.files)}
			}
			fake := withWorkflows(buildFixtureRunner(), res, nil)
			rep, err := audit.NewAuditor(ghclient.New(fake)).AuditRepo(ctx, audit.Options{Org: "acme-org", Workflows: policy}, tc.repo)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.WorkflowFindings) != len(tc.want) {
				t.Fatalf("findings = %+v, want %+v", rep.WorkflowFindings, tc.want)
			}
			for i := range tc.want {
				if rep.WorkflowFindings[i] != tc.want[i] {
					t.Fatalf("finding %d = %+v, want %+v", i, rep.WorkflowFindings[i], tc.want[i])
				}
			}
			if len(tc.want) > 0 && !rep.HasDrift {
				t.Fatal("a missing required workflow must count as drift")
			}
		})
	}
}

func TestRequiredReusableWorkflowLocalCall(t *testing.T) {
	// The repo that defines the required workflow may call it with a local path.
	policy, err := audit.NewWorkflowPolicy(nil, nil, nil, []string{"acme-org/demo/.github/workflows/review.yml"})
	if err != nil {
		t.Fatal(err)
	}
	res := execx.Result{Stdout: workflowEntries(map[string]string{"pr.yml": "jobs: {review: {uses: ./.github/workflows/review.yml}}"})}
	fake := withWorkflows(buildFixtureRunner(), res, nil)
	rep, err := audit.NewAuditor(ghclient.New(fake)).AuditRepo(context.Background(), audit.Options{Org: "acme-org", Workflows: policy}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.WorkflowFindings) != 0 {
		t.Fatalf("local call in the defining repo must satisfy the requirement: %+v", rep.WorkflowFindings)
	}
}

func TestRequiredReusableWorkflowValidation(t *testing.T) {
	for name, ref := range map[string]string{
		"owner only":       "acme-org",
		"no workflow path": "acme-org/ci",
		"not a workflow":   "acme-org/ci/action.yml",
		"with ref":         "acme-org/ci/.github/workflows/review.yml@main",
		"outside .github":  "acme-org/ci/workflows/review.yml",
	} {
		if _, err := audit.NewWorkflowPolicy(nil, nil, nil, []string{ref}); err == nil {
			t.Errorf("%s: expected an error for %q", name, ref)
		}
	}
}
