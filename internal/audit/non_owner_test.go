package audit_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// These tests cover running as an account that does not own the organization. GitHub then
// answers 404 for the organization's own ruleset endpoints and hides bypass_actors.

const (
	svcRulesets = "repos/acme-org/svc/rulesets"
	svcOrgRule  = "repos/acme-org/svc/rulesets/1"
	svcRepoRule = "repos/acme-org/svc/rulesets/20"
	orgRule     = "orgs/acme-org/rulesets/1"
	svcRepo     = "repos/acme-org/svc"

	orgAndRepoRulesets = `[{"id": 1, "name": "main", "target": "branch", "source_type": "Organization"},
		{"id": 20, "name": "main", "target": "branch", "source_type": "Repository"}]`
)

// svcRunner serves one repo, "svc", with an org ruleset (1) and a repo ruleset (20) that
// requires "old". Its merged PR ran "lint" and "old". Entries in change replace an answer;
// "" means 404.
func svcRunner(admin string, change map[string]string) *execx.FakeRunner {
	answers := map[string]string{
		svcRepo: `{"name": "svc", "default_branch": "main", "delete_branch_on_merge": true,
			"allow_auto_merge": true, "allow_update_branch": true, "web_commit_signoff_required": true,
			"permissions": {"admin": ` + admin + `}}`,
		svcRepo + "/vulnerability-alerts": `{}`,
		svcRulesets:                       orgAndRepoRulesets,
		svcOrgRule: `{"id": 1, "name": "main", "target": "branch", "enforcement": "active",
			"source_type": "Organization", "rules": [{"type": "deletion"}, {"type": "pull_request"}]}`,
		svcRepoRule: `{"id": 20, "name": "main", "target": "branch", "enforcement": "active",
			"source_type": "Repository", "bypass_actors": [], "rules": [{"type": "deletion"}, {"type": "pull_request"},
			{"type": "required_status_checks", "parameters": {"required_status_checks": [{"context": "old"}]}}]}`,
		svcRepo + "/pulls?state=closed&sort=updated&direction=desc&per_page=20": `[{"number": 3, "merged_at": "2026-12-20T00:00:00Z", "head": {"sha": "def5678"}}]`,
		svcRepo + "/commits/def5678/check-runs?per_page=100":                    `{"check_runs": [{"name": "lint", "app": {"id": 15368}}, {"name": "old", "app": {"id": 15368}}]}`,
	}
	for k, v := range change {
		answers[k] = v
	}
	return &execx.FakeRunner{Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
		if isWrite(call) {
			return execx.Result{Stdout: "{}"}, nil
		}
		if out := answers[call.Args[len(call.Args)-1]]; out != "" {
			return execx.Result{Stdout: out}, nil
		}
		return execx.Result{ExitCode: 1, Stderr: "HTTP 404"}, errors.New("exit 1")
	}}
}

func isWrite(call execx.Call) bool {
	return strings.Contains(strings.Join(call.Args, " "), "-X ")
}

func writes(fake *execx.FakeRunner) []execx.Call {
	var out []execx.Call
	for _, c := range fake.SnapshotCalls() {
		if isWrite(c) {
			out = append(out, c)
		}
	}
	return out
}

func svcOptions() audit.Options {
	return audit.Options{Org: "acme-org", RepoChecks: map[string]audit.RepoCheckPolicy{"svc": {Required: []string{"lint", "old"}}}}
}

func fixSvc(fake *execx.FakeRunner, apply bool) (audit.GovernancePlan, error) {
	return audit.NewAuditor(ghclient.New(fake)).ApplyFix(context.Background(),
		audit.FixOptions{Options: svcOptions(), Checks: true, PruneRedundantRulesets: true, Apply: apply}, "svc")
}

func TestAuditClassifiesRulesetsWithoutOrgOwner(t *testing.T) {
	const repoOnlyBaseline = `{"id": 20, "name": "main", "target": "branch", "enforcement": "active", "source_type": "Repository", "rules": [{"type": "deletion"}]}`
	cases := map[string]struct {
		change    map[string]string
		status    string
		redundant int
	}{
		"org rules are not called custom": {nil, "required-checks", 0},
		"redundant ruleset is found":      {map[string]string{svcRepoRule: repoOnlyBaseline}, "baseline-only (redundant)", 1},
		"an org ruleset that isn't enforced makes nothing redundant": {map[string]string{
			svcRepoRule: repoOnlyBaseline,
			svcOrgRule:  `{"id": 1, "target": "branch", "enforcement": "evaluate", "rules": [{"type": "deletion"}]}`,
		}, "custom (deletion)", 0},
		"unreadable list":         {map[string]string{svcRulesets: ""}, "unknown", 0},
		"unreadable org ruleset":  {map[string]string{svcOrgRule: ""}, "unknown", 0},
		"unreadable repo ruleset": {map[string]string{svcRepoRule: ""}, "unknown", 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rep, err := audit.NewAuditor(ghclient.New(svcRunner("false", tc.change))).AuditRepo(context.Background(), svcOptions(), "svc")
			if err != nil {
				t.Fatal(err)
			}
			if rep.RulesetStatus != tc.status || len(rep.RedundantRulesets) != tc.redundant {
				t.Fatalf("status %q, redundant %v; want %q, %d", rep.RulesetStatus, rep.RedundantRulesets, tc.status, tc.redundant)
			}
			if tc.status == "unknown" && !rep.HasDrift {
				t.Fatal("rulesets that can't be read must not pass as clean")
			}
		})
	}
}

func TestFixWithoutAdminWritesNothing(t *testing.T) {
	fake := svcRunner("false", nil)
	plan, err := fixSvc(fake, false)
	if err != nil || !plan.NeedsAdmin || len(plan.ChecksToAdd) != 1 {
		t.Fatalf("a dry run must still plan and say admin is needed: %+v, %v", plan, err)
	}
	if _, err = fixSvc(fake, true); err == nil || !strings.Contains(err.Error(), "admin") {
		t.Fatalf("expected a refusal naming admin, got %v", err)
	}
	if w := writes(fake); len(w) != 0 {
		t.Fatalf("nothing may be written: %v", w)
	}
}

func TestFixChecksSkippedWhenRulesetsUnknown(t *testing.T) {
	fake := svcRunner("true", map[string]string{svcOrgRule: ""})
	plan, err := fixSvc(fake, true)
	if err != nil || plan.HasChanges() || !strings.Contains(strings.Join(plan.Skipped, "\n"), "could not be read") {
		t.Fatalf("plan %+v, err %v", plan, err)
	}
	if w := writes(fake); len(w) != 0 {
		t.Fatalf("nothing may be written: %v", w)
	}
}

func TestFixKeepsBypassActors(t *testing.T) {
	const orgOnly = `[{"id": 1, "name": "main", "target": "branch", "source_type": "Organization"}]`
	const actor = `{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always"}`
	cases := map[string]struct {
		change  map[string]string
		wantErr string // empty means the write must contain want
		want    string
	}{
		"update refused when hidden": {map[string]string{svcRepoRule: `{"id": 20, "name": "main", "target": "branch", "enforcement": "active",
			"source_type": "Repository", "rules": [{"type": "required_status_checks", "parameters": {"required_status_checks": [{"context": "old"}]}}]}`}, "bypass", ""},
		"update when nobody may bypass":                     {nil, "", `"bypass_actors":[]`},
		"create refused when the org ruleset can't be read": {map[string]string{svcRulesets: orgOnly}, "organization owner", ""},
		"create refused when hidden":                        {map[string]string{svcRulesets: orgOnly, orgRule: `{"id": 1, "rules": []}`}, "bypass", ""},
		"create copies the org's": {map[string]string{svcRulesets: orgOnly, orgRule: `{"id": 1, "bypass_actors": [` + actor + `]}`}, "",
			`"bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]`},
		"create without org rulesets": {map[string]string{svcRulesets: `[]`}, "", `"bypass_actors":[]`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := svcRunner("true", tc.change)
			_, err := fixSvc(fake, true)
			w := writes(fake)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || len(w) != 0 {
					t.Fatalf("want an error with %q and no writes; got %v, %v", tc.wantErr, err, w)
				}
				return
			}
			if err != nil || len(w) != 1 || !strings.Contains(w[0].Stdin, tc.want) {
				t.Fatalf("err %v, writes %+v", err, w)
			}
		})
	}
}
