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

// skipFixture lists two org repos and answers any per-repo call with empty data.
func skipFixture() *execx.FakeRunner {
	return &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			endpoint := call.Args[len(call.Args)-1]
			switch {
			case endpoint == "orgs/acme-org/repos?per_page=100":
				return execx.Result{Stdout: `[[{"name": "keep-me"}, {"name": "Data-Store"}]]`}, nil
			case endpoint == "orgs/acme-org/rulesets":
				return execx.Result{Stdout: `[]`}, nil
			case strings.HasPrefix(endpoint, "repos/acme-org/"):
				rest := strings.TrimPrefix(endpoint, "repos/acme-org/")
				if !strings.Contains(rest, "/") {
					return execx.Result{Stdout: `{"name": "` + rest + `", "default_branch": "main"}`}, nil
				}
				if strings.HasSuffix(rest, "/rulesets") || strings.Contains(rest, "/pulls?") {
					return execx.Result{Stdout: `[]`}, nil
				}
				return execx.Result{ExitCode: 1, Stderr: "HTTP 404"}, errors.New("exit 1")
			default:
				return execx.Result{ExitCode: 1, Stderr: "unexpected: " + endpoint}, errors.New("unexpected")
			}
		},
	}
}

func reportNames(reports []audit.RepoAuditReport) []string {
	names := make([]string, 0, len(reports))
	for _, r := range reports {
		names = append(names, r.Repo)
	}
	return names
}

func TestAuditOrgSkipsConfiguredRepos(t *testing.T) {
	auditor := audit.NewAuditor(ghclient.New(skipFixture()))
	reports, err := auditor.AuditRepos(context.Background(), audit.Options{
		Org:       "acme-org",
		SkipRepos: []string{"data-store"}, // case-insensitive, like GitHub repo names
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := reportNames(reports); len(got) != 1 || got[0] != "keep-me" {
		t.Fatalf("expected only keep-me, got %v", got)
	}
}

func TestAuditNamedRepoIgnoresSkipList(t *testing.T) {
	auditor := audit.NewAuditor(ghclient.New(skipFixture()))
	reports, err := auditor.AuditRepos(context.Background(), audit.Options{
		Org:       "acme-org",
		SkipRepos: []string{"Data-Store"},
	}, []string{"Data-Store"})
	if err != nil {
		t.Fatal(err)
	}
	if got := reportNames(reports); len(got) != 1 || got[0] != "Data-Store" {
		t.Fatalf("a repo named on the command line must still be audited, got %v", got)
	}
}
