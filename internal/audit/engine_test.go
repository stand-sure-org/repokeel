package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

func buildFixtureRunner() *execx.FakeRunner {
	return &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			method := "GET"
			for i, a := range call.Args {
				if a == "-X" && i+1 < len(call.Args) {
					method = call.Args[i+1]
				}
			}
			endpoint := call.Args[len(call.Args)-1]

			if method != "GET" {
				return execx.Result{Stdout: "{}"}, nil
			}

			switch endpoint {
			case "orgs/acme-org/rulesets":
				return execx.Result{Stdout: `[{"id": 1, "name": "main", "target": "branch", "source_type": "Organization"}]`}, nil
			case "orgs/acme-org/rulesets/1":
				return execx.Result{Stdout: `{
					"id": 1, "name": "main", "target": "branch", "enforcement": "active",
					"bypass_actors": [{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always"}],
					"rules": [{"type": "deletion"}, {"type": "non_fast_forward"}, {"type": "pull_request"}]
				}`}, nil
			case "repos/acme-org/demo":
				return execx.Result{Stdout: `{
					"name": "demo", "default_branch": "main", "visibility": "private",
					"delete_branch_on_merge": false, "allow_auto_merge": true,
					"allow_update_branch": true, "web_commit_signoff_required": true,
					"security_and_analysis": {
						"secret_scanning": {"status": "enabled"},
						"secret_scanning_push_protection": {"status": "disabled"},
						"dependabot_security_updates": {"status": "disabled"}
					}
				}`}, nil
			case "repos/acme-org/demo/vulnerability-alerts":
				return execx.Result{ExitCode: 1, Stderr: "HTTP 404 Not Found"}, errors.New("exit 1")
			case "repos/acme-org/demo/code-security-configuration":
				return execx.Result{Stdout: `{
					"status": "enforced",
					"configuration": {
						"id": 9, "name": "Org Security",
						"secret_scanning": "enabled",
						"secret_scanning_push_protection": "disabled",
						"code_scanning_delegated_alert_dismissal": true
					}
				}`}, nil
			case "repos/acme-org/demo/rulesets":
				return execx.Result{Stdout: `[{"id": 10, "name": "required-checks", "target": "branch", "source_type": "Repository"}]`}, nil
			case "repos/acme-org/demo/rulesets/10":
				return execx.Result{Stdout: `{
					"id": 10, "name": "required-checks", "target": "branch", "enforcement": "active",
					"source_type": "Repository", "bypass_actors": [],
					"conditions": {"ref_name": {"include": ["~DEFAULT_BRANCH"], "exclude": []}},
					"rules": [{
						"type": "required_status_checks",
						"parameters": {
							"strict_required_status_checks_policy": true,
							"required_status_checks": [{"context": "stale-check"}]
						}
					}]
				}`}, nil
			case "repos/acme-org/demo/pulls?state=closed&sort=updated&direction=desc&per_page=20":
				return execx.Result{Stdout: `[{"number": 7, "merged_at": "2026-12-10T00:00:00Z", "head": {"sha": "abc1234"}}]`}, nil
			case "repos/acme-org/demo/commits/abc1234/check-runs?per_page=100":
				return execx.Result{Stdout: `{"check_runs": [
					{"name": "Secrets Detection (Gitleaks)", "app": {"id": 15368}},
					{"name": "go-test", "app": {"id": 15368}}
				]}`}, nil
			default:
				return execx.Result{ExitCode: 1, Stderr: "unexpected: " + endpoint}, errors.New("unexpected")
			}
		},
	}
}

func TestAuditAndFixDryRunAndApply(t *testing.T) {
	ctx := context.Background()
	fake := buildFixtureRunner()
	auditor := audit.NewAuditor(ghclient.New(fake))

	rep, err := auditor.AuditRepo(ctx, audit.Options{Org: "acme-org"}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !rep.HasDrift {
		t.Fatal("expected drift on demo repo")
	}
	if _, ok := rep.SettingsDrift["delete_branch_on_merge"]; !ok {
		t.Fatalf("expected delete_branch_on_merge drift: %+v", rep.SettingsDrift)
	}
	if rep.Security.SecretScanning != audit.StateEnforced {
		t.Fatalf("expected secret_scanning enforced, got %q", rep.Security.SecretScanning)
	}
	if rep.Security.PushProtection != audit.StateDisabled {
		t.Fatalf("expected push_protection disabled, got %q", rep.Security.PushProtection)
	}
	if rep.Security.DependabotAlerts != audit.StateDisabled {
		t.Fatalf("expected dependabot_alerts disabled, got %q", rep.Security.DependabotAlerts)
	}
	if len(rep.MissingChecks) != 1 || rep.MissingChecks[0] != "stale-check" {
		t.Fatalf("unexpected MissingChecks: %v", rep.MissingChecks)
	}
	if len(rep.UnrequiredChecks) != 1 || rep.UnrequiredChecks[0] != "Secrets Detection (Gitleaks)" {
		t.Fatalf("unexpected UnrequiredChecks: %v", rep.UnrequiredChecks)
	}

	// Dry-run fix MUST execute zero mutating calls
	beforeCalls := len(fake.SnapshotCalls())
	plan, err := auditor.ApplyFix(ctx, audit.FixOptions{
		Options:  audit.Options{Org: "acme-org"},
		Apply:    false,
		Settings: true,
		Security: true,
		Checks:   true,
	}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Applied {
		t.Fatal("dry-run plan must not set Applied=true")
	}
	for _, c := range fake.SnapshotCalls()[beforeCalls:] {
		for _, a := range c.Args {
			if a == "PATCH" || a == "PUT" || a == "POST" || a == "DELETE" {
				t.Fatalf("dry-run executed mutating call: %v", c.Args)
			}
		}
	}

	// Apply fix MUST PATCH settings+security, PUT vulnerability-alerts, and PUT ruleset
	applyStart := len(fake.SnapshotCalls())
	applied, err := auditor.ApplyFix(ctx, audit.FixOptions{
		Options:  audit.Options{Org: "acme-org"},
		Apply:    true,
		Settings: true,
		Security: true,
		Checks:   true,
	}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Applied {
		t.Fatal("expected Applied=true")
	}

	var sawPatch, sawAlerts, sawRuleset bool
	for _, c := range fake.SnapshotCalls()[applyStart:] {
		joined := strings.Join(c.Args, " ")
		if strings.Contains(joined, "-X PATCH") && strings.HasSuffix(joined, "repos/acme-org/demo") {
			sawPatch = true
			var body map[string]any
			if err := json.Unmarshal([]byte(c.Stdin), &body); err != nil {
				t.Fatalf("invalid PATCH JSON: %v", err)
			}
			if body["delete_branch_on_merge"] != true {
				t.Fatalf("expected delete_branch_on_merge=true in PATCH: %v", body)
			}
		}
		if strings.Contains(joined, "-X PUT") && strings.HasSuffix(joined, "repos/acme-org/demo/vulnerability-alerts") {
			sawAlerts = true
		}
		if strings.Contains(joined, "-X PUT") && strings.HasSuffix(joined, "repos/acme-org/demo/rulesets/10") {
			sawRuleset = true
			if !strings.Contains(c.Stdin, "Secrets Detection (Gitleaks)") || strings.Contains(c.Stdin, "stale-check") {
				t.Fatalf("unexpected ruleset update payload: %s", c.Stdin)
			}
			if !strings.Contains(c.Stdin, `"strict_required_status_checks_policy":true`) {
				t.Fatalf("applyRequiredChecks dropped strict_required_status_checks_policy=true: %s", c.Stdin)
			}
		}
	}
	if !sawPatch || !sawAlerts || !sawRuleset {
		t.Fatalf("missing expected writes: patch=%v alerts=%v ruleset=%v", sawPatch, sawAlerts, sawRuleset)
	}
}

func TestAuditOrgFetchesFullRepoSettings(t *testing.T) {
	ctx := context.Background()
	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			endpoint := call.Args[len(call.Args)-1]
			switch endpoint {
			case "orgs/acme-org/repos?per_page=100":
				// GitHub's org-list endpoint omits delete_branch_on_merge / allow_auto_merge / allow_update_branch.
				return execx.Result{Stdout: `[[{"name": "clean-repo", "default_branch": "main", "web_commit_signoff_required": true}]]`}, nil
			case "repos/acme-org/clean-repo":
				return execx.Result{Stdout: `{
					"name": "clean-repo", "default_branch": "main", "visibility": "private",
					"delete_branch_on_merge": true, "allow_auto_merge": true,
					"allow_update_branch": true, "web_commit_signoff_required": true,
					"security_and_analysis": {
						"secret_scanning": {"status": "enabled"},
						"secret_scanning_push_protection": {"status": "enabled"},
						"dependabot_security_updates": {"status": "enabled"}
					}
				}`}, nil
			case "repos/acme-org/clean-repo/vulnerability-alerts":
				return execx.Result{}, nil
			case "repos/acme-org/clean-repo/code-security-configuration":
				return execx.Result{ExitCode: 1, Stderr: "HTTP 404"}, errors.New("exit 1")
			case "orgs/acme-org/rulesets", "repos/acme-org/clean-repo/rulesets", "repos/acme-org/clean-repo/pulls?state=closed&sort=updated&direction=desc&per_page=20":
				return execx.Result{Stdout: `[]`}, nil
			default:
				return execx.Result{ExitCode: 1, Stderr: "unexpected: " + endpoint}, errors.New("unexpected")
			}
		},
	}

	auditor := audit.NewAuditor(ghclient.New(fake))
	reports, err := auditor.AuditRepos(ctx, audit.Options{Org: "acme-org"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || len(reports[0].SettingsDrift) != 0 || reports[0].HasDrift {
		t.Fatalf("expected zero drift when full repo settings are true, got: %+v", reports)
	}
}

func TestDefaultStandardCheckMatcher(t *testing.T) {
	m, err := audit.CompileCheckMatcher(audit.DefaultStandardCheckPatterns)
	if err != nil {
		t.Fatal(err)
	}
	for _, wantMatch := range []string{
		"SAST (Semgrep)",
		"Secrets Detection (Gitleaks)",
		"CodeQL / analyze (go)",
		"Semgrep / scan",
		"Gitleaks",
	} {
		if !m.Matches(wantMatch) {
			t.Errorf("expected %q to match DefaultStandardCheckPatterns", wantMatch)
		}
	}
	if m.Matches("Detect Changes") {
		t.Error("expected Detect Changes not to match")
	}
}

func TestAuditRequiresOrg(t *testing.T) {
	aud := audit.NewAuditor(ghclient.New(&execx.FakeRunner{}))
	if _, err := aud.AuditRepos(context.Background(), audit.Options{}, nil); err == nil {
		t.Fatal("expected error when Org is empty")
	}
	if _, err := aud.AuditRepo(context.Background(), audit.Options{}, "demo"); err == nil {
		t.Fatal("expected error when Org is empty")
	}
}

func TestFixPruneRedundantRulesets(t *testing.T) {
	ctx := context.Background()
	var deletedID string
	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			method := "GET"
			for i, a := range call.Args {
				if a == "-X" && i+1 < len(call.Args) {
					method = call.Args[i+1]
				}
			}
			endpoint := call.Args[len(call.Args)-1]
			if method == "DELETE" {
				deletedID = endpoint
				return execx.Result{}, nil
			}
			switch endpoint {
			case "orgs/acme-org/rulesets":
				return execx.Result{Stdout: `[{"id": 1, "name": "main", "target": "branch", "source_type": "Organization"}]`}, nil
			case "orgs/acme-org/rulesets/1":
				return execx.Result{Stdout: `{"id": 1, "name": "main", "target": "branch", "rules": [{"type": "deletion"}, {"type": "non_fast_forward"}]}`}, nil
			case "repos/acme-org/redundant":
				return execx.Result{Stdout: `{
					"name": "redundant", "default_branch": "main", "visibility": "private",
					"delete_branch_on_merge": true, "allow_auto_merge": true,
					"allow_update_branch": true, "web_commit_signoff_required": true,
					"security_and_analysis": {
						"secret_scanning": {"status": "enabled"},
						"secret_scanning_push_protection": {"status": "enabled"},
						"dependabot_security_updates": {"status": "enabled"}
					}
				}`}, nil
			case "repos/acme-org/redundant/vulnerability-alerts":
				return execx.Result{}, nil
			case "repos/acme-org/redundant/code-security-configuration":
				return execx.Result{ExitCode: 1, Stderr: "HTTP 404"}, errors.New("exit 1")
			case "repos/acme-org/redundant/rulesets":
				return execx.Result{Stdout: `[{"id": 99, "name": "old-baseline", "target": "branch", "source_type": "Repository"}]`}, nil
			case "repos/acme-org/redundant/rulesets/99":
				return execx.Result{Stdout: `{"id": 99, "name": "old-baseline", "target": "branch", "source_type": "Repository", "rules": [{"type": "deletion"}]}`}, nil
			case "repos/acme-org/redundant/pulls?state=closed&sort=updated&direction=desc&per_page=20":
				return execx.Result{Stdout: `[]`}, nil
			default:
				return execx.Result{ExitCode: 1, Stderr: "unexpected: " + endpoint}, errors.New("unexpected")
			}
		},
	}

	aud := audit.NewAuditor(ghclient.New(fake))
	plan, err := aud.ApplyFix(ctx, audit.FixOptions{
		Options:                audit.Options{Org: "acme-org"},
		Apply:                  false,
		PruneRedundantRulesets: true,
	}, "redundant")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.RulesetsToPrune) != 1 || plan.RulesetsToPrune[0].ID != 99 || deletedID != "" {
		t.Fatalf("unexpected dry-run prune plan: %+v deleted=%q", plan, deletedID)
	}

	applied, err := aud.ApplyFix(ctx, audit.FixOptions{
		Options:                audit.Options{Org: "acme-org"},
		Apply:                  true,
		PruneRedundantRulesets: true,
	}, "redundant")
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Applied || deletedID != "repos/acme-org/redundant/rulesets/99" {
		t.Fatalf("expected ruleset 99 deleted, applied=%v deletedID=%q", applied.Applied, deletedID)
	}
}
