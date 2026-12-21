package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

func mustPolicy(t *testing.T, owners, actions, exempt []string) *audit.WorkflowPolicy {
	t.Helper()
	p, err := audit.NewWorkflowPolicy(owners, actions, exempt, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p == nil {
		t.Fatal("expected a non-nil policy")
	}
	return p
}

func TestNewWorkflowPolicyValidation(t *testing.T) {
	p, err := audit.NewWorkflowPolicy(nil, nil, nil, nil)
	if err != nil || p != nil {
		t.Fatalf("empty settings must disable the check, got policy=%v err=%v", p, err)
	}
	// Entries that could never match must be rejected, not silently ignored.
	for name, args := range map[string][3][]string{
		"owner with repo":    {{"acme-org/ci"}, nil, nil},
		"blank owner":        {{""}, nil, nil},
		"action without org": {nil, {"deploy-action"}, nil},
		"action with ref":    {nil, {"vendor/deploy-action@v1"}, nil},
		"exempt bare name":   {{"acme-org"}, nil, {"ci"}},
	} {
		if _, err := audit.NewWorkflowPolicy(args[0], args[1], args[2], nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestWorkflowPolicyCheckFile(t *testing.T) {
	policy := mustPolicy(t, []string{"acme-org"}, []string{"vendor/deploy-action"}, []string{"acme-org/ci"})
	const path = ".github/workflows/x.yml"

	cases := []struct {
		name string
		repo string
		yaml string
		want []audit.WorkflowFinding
	}{
		{
			name: "direct action use, in every step and job",
			repo: "demo",
			yaml: `
on: [push]
jobs:
  b:
    steps:
      - uses: actions/checkout@v4
      - run: echo hi
      - uses: vendor/deploy-action@v1
  a:
    steps:
      - uses: Vendor/Deploy-Action@0123abc # v1
`,
			want: []audit.WorkflowFinding{
				{Path: path, Job: "a", Step: 1, Kind: audit.FindingDirectAction, Uses: "Vendor/Deploy-Action@0123abc"},
				{Path: path, Job: "b", Step: 3, Kind: audit.FindingDirectAction, Uses: "vendor/deploy-action@v1"},
			},
		},
		{
			name: "action in a subdirectory of a restricted repo",
			repo: "demo",
			yaml: "jobs: {a: {steps: [{uses: vendor/deploy-action/base@v1}]}}",
			want: []audit.WorkflowFinding{
				{Path: path, Job: "a", Step: 1, Kind: audit.FindingDirectAction, Uses: "vendor/deploy-action/base@v1"},
			},
		},
		{
			name: "similar names, comments, scripts, local and docker refs are not flagged",
			repo: "demo",
			yaml: `
# uses: vendor/deploy-action@v1
jobs:
  a:
    steps:
      - uses: vendor/deploy-action-extra@v1
      - uses: ./.github/actions/vendor/deploy-action
      - uses: docker://vendor/deploy-action:1
      - run: "echo 'uses: vendor/deploy-action@v1'"
  local:
    uses: ./.github/workflows/other.yml
  allowed:
    uses: Acme-Org/ci/.github/workflows/review.yml@main
`,
		},
		{
			name: "reusable workflow from an owner outside the allowlist",
			repo: "demo",
			yaml: "jobs: {review: {uses: other-org/ci/.github/workflows/review.yml@main}}",
			want: []audit.WorkflowFinding{
				{Path: path, Job: "review", Kind: audit.FindingReusableOwner, Uses: "other-org/ci/.github/workflows/review.yml@main"},
			},
		},
		{
			name: "exempt repo may use the action directly but not a foreign reusable workflow",
			repo: "CI",
			yaml: `
jobs:
  a: {steps: [{uses: vendor/deploy-action@v1}]}
  b: {uses: other-org/ci/.github/workflows/review.yml@main}
`,
			want: []audit.WorkflowFinding{
				{Path: path, Job: "b", Kind: audit.FindingReusableOwner, Uses: "other-org/ci/.github/workflows/review.yml@main"},
			},
		},
		{
			name: "invalid YAML is reported, never passed",
			repo: "demo",
			yaml: "jobs: [unclosed",
			want: []audit.WorkflowFinding{{Path: path, Kind: audit.FindingUnscanned, Detail: "invalid workflow YAML"}},
		},
		{name: "empty file", repo: "demo", yaml: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := policy.CheckFile("acme-org", tc.repo, ghclient.WorkflowFile{Path: path, Text: tc.yaml})
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}

	got := policy.CheckFile("acme-org", "demo", ghclient.WorkflowFile{Path: path, Unreadable: "truncated by GitHub"})
	if len(got) != 1 || got[0].Kind != audit.FindingUnscanned || got[0].Detail != "truncated by GitHub" {
		t.Fatalf("unreadable file must be reported as unscanned, got %+v", got)
	}
}

func TestWorkflowPolicySettingsAreIndependent(t *testing.T) {
	file := ghclient.WorkflowFile{Path: "x.yml", Text: `
jobs:
  a: {steps: [{uses: vendor/deploy-action@v1}]}
  b: {uses: other-org/ci/.github/workflows/review.yml@main}
`}
	got := mustPolicy(t, []string{"acme-org"}, nil, nil).CheckFile("acme-org", "demo", file)
	if len(got) != 1 || got[0].Kind != audit.FindingReusableOwner {
		t.Fatalf("owners only: %+v", got)
	}
	got = mustPolicy(t, nil, []string{"vendor/deploy-action"}, nil).CheckFile("acme-org", "demo", file)
	if len(got) != 1 || got[0].Kind != audit.FindingDirectAction {
		t.Fatalf("actions only: %+v", got)
	}
}

func TestWorkflowFindingsAreSanitized(t *testing.T) {
	policy := mustPolicy(t, []string{"acme-org"}, nil, nil)
	got := policy.CheckFile("acme-org", "demo", ghclient.WorkflowFile{
		Path: "x\u202e.yml",
		Text: `jobs: {"a\e[31m\nb": {uses: "evil\e[2J\u200b\n` + strings.Repeat("x", 5000) + `"}}`,
	})
	if len(got) != 1 {
		t.Fatalf("expected one finding, got %+v", got)
	}
	for _, s := range []string{got[0].Path, got[0].Job, got[0].Uses} {
		if strings.ContainsAny(s, "\x1b\n\u200b\u202e") || len([]rune(s)) > 200 {
			t.Fatalf("unsanitized value %q", s)
		}
	}
}

// withWorkflows layers a GraphQL workflow response over the standard fixture.
func withWorkflows(base *execx.FakeRunner, res execx.Result, err error) *execx.FakeRunner {
	return &execx.FakeRunner{Handler: func(ctx context.Context, call execx.Call) (execx.Result, error) {
		if call.Args[len(call.Args)-1] == "graphql" {
			return res, err
		}
		return base.Handler(ctx, call)
	}}
}

func graphqlCalls(f *execx.FakeRunner) int {
	n := 0
	for _, c := range f.SnapshotCalls() {
		if c.Args[len(c.Args)-1] == "graphql" {
			n++
		}
	}
	return n
}

func TestAuditRepoWorkflowPolicy(t *testing.T) {
	ctx := context.Background()
	policy := mustPolicy(t, []string{"acme-org"}, nil, nil)
	const found = `{"data":{"repository":{"object":{"entries":[
		{"name":"r.yml","type":"blob","object":{"text":"jobs: {r: {uses: other-org/ci/.github/workflows/r.yml@main}}"}}]}}}}`

	fake := withWorkflows(buildFixtureRunner(), execx.Result{Stdout: found}, nil)
	rep, err := audit.NewAuditor(ghclient.New(fake)).AuditRepo(ctx, audit.Options{Org: "acme-org", Workflows: policy}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.WorkflowFindings) != 1 || rep.WorkflowFindings[0].Path != ".github/workflows/r.yml" {
		t.Fatalf("unexpected findings: %+v", rep.WorkflowFindings)
	}

	// Without a policy the audit must not read workflows at all.
	fake = withWorkflows(buildFixtureRunner(), execx.Result{Stdout: found}, nil)
	rep, err = audit.NewAuditor(ghclient.New(fake)).AuditRepo(ctx, audit.Options{Org: "acme-org"}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if n := graphqlCalls(fake); n != 0 || rep.WorkflowFindings != nil || rep.WorkflowScanError != "" {
		t.Fatalf("expected no workflow scan without a policy: calls=%d rep=%+v", n, rep)
	}
}

func TestWorkflowResultsDriveDrift(t *testing.T) {
	ctx := context.Background()
	policy := mustPolicy(t, []string{"acme-org"}, nil, nil)
	// A repo with no drift of any other kind, so HasDrift can only come from workflows.
	clean := &execx.FakeRunner{Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
		switch call.Args[len(call.Args)-1] {
		case "repos/acme-org/clean":
			return execx.Result{Stdout: `{"name":"clean","default_branch":"main","visibility":"private",
				"delete_branch_on_merge":true,"allow_auto_merge":true,"allow_update_branch":true,"web_commit_signoff_required":true}`}, nil
		case "repos/acme-org/clean/vulnerability-alerts":
			return execx.Result{}, nil
		case "repos/acme-org/clean/code-security-configuration":
			return execx.Result{ExitCode: 1, Stderr: "HTTP 404"}, errors.New("exit 1")
		default:
			return execx.Result{Stdout: "[]"}, nil
		}
	}}
	entry := func(uses string) string {
		text, _ := json.Marshal("jobs: {r: {uses: " + uses + "}}")
		return `{"data":{"repository":{"object":{"entries":[{"name":"r.yml","type":"blob","object":{"text":` + string(text) + `}}]}}}}`
	}
	for _, tc := range []struct {
		name          string
		res           execx.Result
		err           error
		drift, failed bool
	}{
		{name: "no workflows directory", res: execx.Result{Stdout: `{"data":{"repository":{"object":null}}}`}},
		{name: "allowed caller", res: execx.Result{Stdout: entry("acme-org/ci/.github/workflows/r.yml@main")}},
		{name: "foreign caller", res: execx.Result{Stdout: entry("other-org/ci/.github/workflows/r.yml@main")}, drift: true},
		{name: "scan failure", res: execx.Result{ExitCode: 1, Stderr: "gh: rate limited"}, err: errors.New("exit 1"), drift: true, failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			aud := audit.NewAuditor(ghclient.New(withWorkflows(clean, tc.res, tc.err)))
			reps, err := aud.AuditRepos(ctx, audit.Options{Org: "acme-org", Workflows: policy}, []string{"clean"})
			if err != nil {
				t.Fatal(err)
			}
			rep := reps[0]
			if rep.HasDrift != tc.drift || (rep.WorkflowScanError != "") != tc.failed || rep.Error != "" {
				t.Fatalf("drift=%v scanErr=%q err=%q, want drift=%v failed=%v", rep.HasDrift, rep.WorkflowScanError, rep.Error, tc.drift, tc.failed)
			}
		})
	}
}
