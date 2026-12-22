package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// checksFixture serves one repo, "bridge", whose active ruleset 20 requires the
// given checks (with integration ids) and whose disabled ruleset 21 requires
// "disabled-check". observed lists check-run names seen on its one merged PR;
// nil means no merged PRs at all.
func checksFixture(required string, observed []string) *execx.FakeRunner {
	return &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			for i, a := range call.Args {
				if a == "-X" && i+1 < len(call.Args) && call.Args[i+1] != "GET" {
					return execx.Result{Stdout: "{}"}, nil
				}
			}
			endpoint := call.Args[len(call.Args)-1]
			switch endpoint {
			case "orgs/acme-org/rulesets":
				return execx.Result{Stdout: `[]`}, nil
			case "repos/acme-org/bridge":
				return execx.Result{Stdout: `{"name": "bridge", "default_branch": "main"}`}, nil
			case "repos/acme-org/bridge/rulesets":
				return execx.Result{Stdout: `[
					{"id": 20, "name": "required-checks", "target": "branch", "source_type": "Repository"},
					{"id": 21, "name": "old", "target": "branch", "source_type": "Repository"}
				]`}, nil
			case "repos/acme-org/bridge/rulesets/20":
				return execx.Result{Stdout: `{
					"id": 20, "name": "required-checks", "target": "branch", "enforcement": "active",
					"source_type": "Repository", "bypass_actors": [],
					"conditions": {"ref_name": {"include": ["~DEFAULT_BRANCH"], "exclude": []}},
					"rules": [{"type": "required_status_checks", "parameters": {
						"strict_required_status_checks_policy": false,
						"required_status_checks": ` + required + `}}]
				}`}, nil
			case "repos/acme-org/bridge/rulesets/21":
				return execx.Result{Stdout: `{
					"id": 21, "name": "old", "target": "branch", "enforcement": "disabled",
					"source_type": "Repository", "bypass_actors": [],
					"rules": [{"type": "required_status_checks", "parameters": {
						"required_status_checks": [{"context": "disabled-check"}]}}]
				}`}, nil
			case "repos/acme-org/bridge/pulls?state=closed&sort=updated&direction=desc&per_page=20":
				if observed == nil {
					return execx.Result{Stdout: `[]`}, nil
				}
				return execx.Result{Stdout: `[{"number": 3, "merged_at": "2026-12-20T00:00:00Z", "head": {"sha": "def5678"}}]`}, nil
			case "repos/acme-org/bridge/commits/def5678/check-runs?per_page=100":
				runs := make([]map[string]any, 0, len(observed))
				for _, n := range observed {
					runs = append(runs, map[string]any{"name": n, "app": map[string]int{"id": 15368}})
				}
				b, _ := json.Marshal(map[string]any{"check_runs": runs})
				return execx.Result{Stdout: string(b)}, nil
			}
			if strings.HasPrefix(endpoint, "repos/acme-org/bridge/") {
				return execx.Result{ExitCode: 1, Stderr: "HTTP 404"}, errors.New("exit 1")
			}
			return execx.Result{ExitCode: 1, Stderr: "unexpected: " + endpoint}, errors.New("unexpected")
		},
	}
}

func bridgeOptions() audit.Options {
	matcher, _ := audit.CompileCheckMatcher([]string{`^merge-checks / `})
	return audit.Options{
		Org:     "acme-org",
		Matcher: matcher,
		RepoChecks: map[string]audit.RepoCheckPolicy{
			"Bridge": { // case-insensitive, like GitHub repo names
				Required: []string{"test"},
				Ignored:  []string{"merge-checks / outdated"},
			},
		},
	}
}

func TestDeclaredCheckNotRequiredIsDrift(t *testing.T) {
	fake := checksFixture(`[{"context": "lint", "integration_id": 15368}]`,
		[]string{"lint", "test", "merge-checks / outdated", "merge-checks / sast"})
	rep, err := audit.NewAuditor(ghclient.New(fake)).AuditRepo(context.Background(), bridgeOptions(), "bridge")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.DeclaredNotRequired, []string{"test"}) {
		t.Fatalf("DeclaredNotRequired = %v, want [test]", rep.DeclaredNotRequired)
	}
	if !slices.Equal(rep.UnrequiredChecks, []string{"merge-checks / sast"}) {
		t.Fatalf("ignored and declared checks must not be proposed as unrequired, got %v", rep.UnrequiredChecks)
	}
	if !rep.HasDrift {
		t.Fatal("a declared check that is not required must count as drift")
	}
}

func TestDeclaredCheckRequiredButUnobservedIsKept(t *testing.T) {
	fake := checksFixture(`[{"context": "test", "integration_id": 15368}]`, []string{"lint"})
	rep, err := audit.NewAuditor(ghclient.New(fake)).AuditRepo(context.Background(), bridgeOptions(), "bridge")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.MissingChecks) != 0 {
		t.Fatalf("a declared check must never be proposed for removal, got MissingChecks %v", rep.MissingChecks)
	}
	if !slices.Equal(rep.DeclaredNotObserved, []string{"test"}) {
		t.Fatalf("DeclaredNotObserved = %v, want [test]", rep.DeclaredNotObserved)
	}
	if len(rep.DeclaredNotRequired) != 0 || len(rep.UnrequiredChecks) != 0 {
		t.Fatalf("declared, required and not yet observed is not check drift: %+v", rep)
	}
}

func TestDisabledRulesetDoesNotCountAsRequired(t *testing.T) {
	fake := checksFixture(`[]`, []string{"disabled-check"})
	opts := bridgeOptions()
	opts.RepoChecks = map[string]audit.RepoCheckPolicy{"bridge": {Required: []string{"disabled-check"}}}
	rep, err := audit.NewAuditor(ghclient.New(fake)).AuditRepo(context.Background(), opts, "bridge")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(rep.RequiredChecks, "disabled-check") {
		t.Fatalf("checks in a disabled ruleset are not required: %v", rep.RequiredChecks)
	}
	if !slices.Equal(rep.DeclaredNotRequired, []string{"disabled-check"}) {
		t.Fatalf("DeclaredNotRequired = %v", rep.DeclaredNotRequired)
	}
}

func TestDeclaredCheckReportedWithNoCI(t *testing.T) {
	fake := checksFixture(`[]`, nil)
	auditor := audit.NewAuditor(ghclient.New(fake))
	rep, err := auditor.AuditRepo(context.Background(), bridgeOptions(), "bridge")
	if err != nil {
		t.Fatal(err)
	}
	if !rep.NoCIObserved || !slices.Equal(rep.DeclaredNotRequired, []string{"test"}) || !rep.HasDrift {
		t.Fatalf("declared drift must be reported even with no CI observed: %+v", rep)
	}

	plan, _, err := auditor.PlanFix(context.Background(), audit.FixOptions{Options: bridgeOptions(), Checks: true}, "bridge")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.ChecksToAdd) != 0 {
		t.Fatalf("an unobserved declared check must not be required (it would block every PR): %v", plan.ChecksToAdd)
	}
	if !slices.ContainsFunc(plan.Skipped, func(s string) bool { return strings.Contains(s, `"test"`) }) {
		t.Fatalf("expected a Skipped entry naming test, got %v", plan.Skipped)
	}
}

func TestFixAddsDeclaredCheckAndKeepsIntegrationIDs(t *testing.T) {
	// "legacy" is required with an integration id but was not seen on the sampled PR.
	fake := checksFixture(`[{"context": "legacy", "integration_id": 57789}]`, []string{"test", "merge-checks / outdated"})
	opts := bridgeOptions()
	opts.RepoChecks = map[string]audit.RepoCheckPolicy{"bridge": {
		Required: []string{"test", "legacy"},
		Ignored:  []string{"merge-checks / outdated"},
	}}
	auditor := audit.NewAuditor(ghclient.New(fake))
	start := len(fake.SnapshotCalls())
	plan, err := auditor.ApplyFix(context.Background(), audit.FixOptions{Options: opts, Checks: true, Apply: true}, "bridge")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.ChecksToAdd) != 1 || plan.ChecksToAdd[0] != (audit.CheckRunRef{Name: "test", AppID: 15368}) {
		t.Fatalf("ChecksToAdd = %v", plan.ChecksToAdd)
	}
	if len(plan.ChecksToRemove) != 0 {
		t.Fatalf("declared legacy must not be removed: %v", plan.ChecksToRemove)
	}
	var body string
	for _, c := range fake.SnapshotCalls()[start:] {
		joined := strings.Join(c.Args, " ")
		if strings.Contains(joined, "-X PUT") && strings.HasSuffix(joined, "repos/acme-org/bridge/rulesets/20") {
			body = c.Stdin
		}
	}
	if body == "" {
		t.Fatal("expected a PUT to ruleset 20")
	}
	for _, want := range []string{
		`{"context":"legacy","integration_id":57789}`,
		`{"context":"test","integration_id":15368}`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("ruleset payload missing %s: %s", want, body)
		}
	}
	if strings.Contains(body, "merge-checks / outdated") {
		t.Fatalf("ignored check was required: %s", body)
	}
}

func TestFixStopsOnUnreadableRuleset(t *testing.T) {
	base := checksFixture(`[{"context": "lint", "integration_id": 15368}]`, []string{"lint", "test"})
	auditRead := true
	fake := &execx.FakeRunner{Handler: func(ctx context.Context, call execx.Call) (execx.Result, error) {
		// The audit reads ruleset 21 fine; the later read inside applyRequiredChecks fails.
		if call.Args[len(call.Args)-1] == "repos/acme-org/bridge/rulesets/21" && !auditRead {
			return execx.Result{ExitCode: 1, Stderr: "HTTP 502"}, errors.New("exit 1")
		}
		if call.Args[len(call.Args)-1] == "repos/acme-org/bridge/rulesets/21" {
			auditRead = false
		}
		return base.Handler(ctx, call)
	}}
	_, err := audit.NewAuditor(ghclient.New(fake)).ApplyFix(context.Background(),
		audit.FixOptions{Options: bridgeOptions(), Checks: true, Apply: true}, "bridge")
	if err == nil || !strings.Contains(err.Error(), "ruleset 21") {
		t.Fatalf("expected an error naming ruleset 21, got %v", err)
	}
	for _, c := range fake.SnapshotCalls() {
		joined := strings.Join(c.Args, " ")
		if strings.Contains(joined, "-X POST") || strings.Contains(joined, "-X PUT") {
			t.Fatalf("no ruleset may be written after a failed read: %v", c.Args)
		}
	}
}
