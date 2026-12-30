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

func TestFixCallersBranchAndScope(t *testing.T) {
	const exists = "gh: Reference already exists (HTTP 422)"
	cases := map[string]struct {
		refErr, compare, user string
		wantErr               string // empty means the PR is opened
		wantBranchTry         bool
	}{
		"leftover branch without commits": {exists, `{"ahead_by":0}`, "", "", true},
		"branch with its own commits":     {exists, `{"ahead_by":2}`, "", "its own commits", true},
		"comparison without a count":      {exists, `{}`, "", "its own commits", true},
		"another 422":                     {"gh: Validation Failed (HTTP 422)", `{"ahead_by":0}`, "", "Validation Failed", true},
		"scope missing":                   {"", "", "HTTP/2.0 200 OK\r\nX-Oauth-Scopes: gist, repo\r\n\r\n{}", "workflow scope", false},
		"scope present":                   {"", "", "HTTP/2.0 200 OK\r\nDate: x\r\nX-Oauth-Scopes: repo, workflow\r\n\r\n{}", "", true},
		"scopes not listed":               {"", "", "HTTP/2.0 200 OK\r\nX-Oauth-Scopes: \r\n\r\n{}", "", true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			base := callerRunner("[]")
			fake := &execx.FakeRunner{Handler: func(ctx context.Context, call execx.Call) (execx.Result, error) {
				joined := strings.Join(call.Args, " ")
				switch {
				case strings.HasSuffix(joined, "/git/refs") && tc.refErr != "":
					return execx.Result{ExitCode: 1, Stderr: tc.refErr}, errors.New("exit 1")
				case strings.HasSuffix(joined, "/compare/main...repokeel/add-review"):
					return execx.Result{Stdout: tc.compare}, nil
				case strings.HasSuffix(joined, "--include -- user") && tc.user != "":
					return execx.Result{Stdout: tc.user}, nil
				}
				return base.Handler(ctx, call)
			}}
			plan, err := audit.NewAuditor(ghclient.New(fake)).ApplyFix(context.Background(), callerFixOptions(t, true, reviewTemplate()), "demo")
			if tried := callBody(t, fake, "POST repos/acme-org/demo/git/refs") != nil; tried != tc.wantBranchTry {
				t.Errorf("tried to create the branch: %v, want %v", tried, tc.wantBranchTry)
			}
			wrote := callBody(t, fake, "PUT repos/acme-org/demo/contents/.github/workflows/review.yml") != nil
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || wrote {
					t.Fatalf("want an error with %q and no file written; got %v, wrote %v", tc.wantErr, err, wrote)
				}
				return
			}
			if err != nil || !wrote || len(plan.CallerPRs) != 1 {
				t.Fatalf("err %v, wrote %v, PRs %v", err, wrote, plan.CallerPRs)
			}
		})
	}
}
