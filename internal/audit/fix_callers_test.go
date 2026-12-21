package audit_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

const callerYAML = "name: PR Code Review\njobs:\n  review:\n    uses: acme-org/ci/.github/workflows/review.yml@main\n"

// callerRunner serves the demo fixture with no workflows directory, plus the
// endpoints used to open a caller PR. openPRs is the reply to the open-PR lookup.
func callerRunner(openPRs string) *execx.FakeRunner {
	base := withWorkflows(buildFixtureRunner(), execx.Result{Stdout: `{"data":{"repository":{"object":null}}}`}, nil)
	return &execx.FakeRunner{Handler: func(ctx context.Context, call execx.Call) (execx.Result, error) {
		method := "GET"
		for i, a := range call.Args {
			if a == "-X" && i+1 < len(call.Args) {
				method = call.Args[i+1]
			}
		}
		switch endpoint := call.Args[len(call.Args)-1]; method + " " + endpoint {
		case "GET repos/acme-org/demo/pulls?state=open&head=acme-org:repokeel/add-review":
			return execx.Result{Stdout: openPRs}, nil
		case "GET repos/acme-org/demo/git/ref/heads/main":
			return execx.Result{Stdout: `{"object":{"sha":"base123"}}`}, nil
		case "POST repos/acme-org/demo/pulls":
			return execx.Result{Stdout: `{"html_url":"https://github.com/acme-org/demo/pull/9"}`}, nil
		}
		return base.Handler(ctx, call)
	}}
}

func callerFixOptions(t *testing.T, apply bool, templates map[string]audit.CallerTemplate) audit.FixOptions {
	t.Helper()
	policy, err := audit.NewWorkflowPolicy(nil, nil, nil, []string{reviewRef})
	if err != nil {
		t.Fatal(err)
	}
	return audit.FixOptions{
		Options:         audit.Options{Org: "acme-org", Workflows: policy},
		Apply:           apply,
		Callers:         true,
		CallerTemplates: templates,
	}
}

func reviewTemplate() map[string]audit.CallerTemplate {
	return map[string]audit.CallerTemplate{reviewRef: {Content: []byte(callerYAML)}}
}

func callBody(t *testing.T, fake *execx.FakeRunner, methodEndpoint string) map[string]any {
	t.Helper()
	for _, c := range fake.SnapshotCalls() {
		method := "GET"
		for i, a := range c.Args {
			if a == "-X" && i+1 < len(c.Args) {
				method = c.Args[i+1]
			}
		}
		if method+" "+c.Args[len(c.Args)-1] == methodEndpoint {
			var body map[string]any
			if err := json.Unmarshal([]byte(c.Stdin), &body); err != nil {
				t.Fatalf("%s: bad body %q: %v", methodEndpoint, c.Stdin, err)
			}
			return body
		}
	}
	return nil
}

func TestFixPlansMissingCaller(t *testing.T) {
	fake := callerRunner("[]")
	plan, err := audit.NewAuditor(ghclient.New(fake)).ApplyFix(context.Background(), callerFixOptions(t, false, reviewTemplate()), "demo")
	if err != nil {
		t.Fatal(err)
	}
	want := audit.CallerAdd{Ref: reviewRef, Path: ".github/workflows/review.yml", Branch: "repokeel/add-review"}
	if len(plan.CallersToAdd) != 1 || plan.CallersToAdd[0] != want {
		t.Fatalf("CallersToAdd = %+v, want [%+v]", plan.CallersToAdd, want)
	}
	if !plan.HasChanges() || plan.Applied {
		t.Fatalf("dry run must report changes without applying: %+v", plan)
	}
	if body := callBody(t, fake, "POST repos/acme-org/demo/git/refs"); body != nil {
		t.Fatal("dry run must not create a branch")
	}
}

func TestFixOpensCallerPR(t *testing.T) {
	fake := callerRunner("[]")
	plan, err := audit.NewAuditor(ghclient.New(fake)).ApplyFix(context.Background(), callerFixOptions(t, true, reviewTemplate()), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Applied || len(plan.CallerPRs) != 1 || plan.CallerPRs[0] != "https://github.com/acme-org/demo/pull/9" {
		t.Fatalf("expected one opened PR: %+v", plan)
	}

	ref := callBody(t, fake, "POST repos/acme-org/demo/git/refs")
	if ref["ref"] != "refs/heads/repokeel/add-review" || ref["sha"] != "base123" {
		t.Fatalf("branch body = %v", ref)
	}
	put := callBody(t, fake, "PUT repos/acme-org/demo/contents/.github/workflows/review.yml")
	if put == nil || put["branch"] != "repokeel/add-review" {
		t.Fatalf("contents body = %v", put)
	}
	raw, _ := base64.StdEncoding.DecodeString(put["content"].(string))
	if string(raw) != callerYAML {
		t.Fatalf("file content = %q", raw)
	}
	pr := callBody(t, fake, "POST repos/acme-org/demo/pulls")
	if pr["head"] != "repokeel/add-review" || pr["base"] != "main" || !strings.Contains(pr["title"].(string), "review.yml") {
		t.Fatalf("pull body = %v", pr)
	}
}

func TestFixSkipsCallerWithOpenPR(t *testing.T) {
	fake := callerRunner(`[{"html_url":"https://github.com/acme-org/demo/pull/5"}]`)
	plan, err := audit.NewAuditor(ghclient.New(fake)).ApplyFix(context.Background(), callerFixOptions(t, true, reviewTemplate()), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.CallerPRs) != 0 || callBody(t, fake, "POST repos/acme-org/demo/git/refs") != nil {
		t.Fatalf("an open caller PR must not be duplicated: %+v", plan)
	}
	if len(plan.Skipped) == 0 || !strings.Contains(strings.Join(plan.Skipped, ";"), "pull/5") {
		t.Fatalf("expected the open PR in Skipped: %v", plan.Skipped)
	}
}

func TestFixSkipsCallerWithoutTemplate(t *testing.T) {
	fake := callerRunner("[]")
	plan, err := audit.NewAuditor(ghclient.New(fake)).ApplyFix(context.Background(), callerFixOptions(t, true, nil), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.CallersToAdd) != 0 || !strings.Contains(strings.Join(plan.Skipped, ";"), "no caller template") {
		t.Fatalf("expected a skip for the missing template: %+v", plan)
	}
}
