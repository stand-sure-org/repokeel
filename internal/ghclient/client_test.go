package ghclient_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

func TestClientGetRepoAndSecurity(t *testing.T) {
	ctx := context.Background()
	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			endpoint := call.Args[len(call.Args)-1]
			switch endpoint {
			case "repos/acme-org/demo":
				return execx.Result{Stdout: `{
					"name": "demo",
					"default_branch": "main",
					"visibility": "private",
					"delete_branch_on_merge": true,
					"allow_auto_merge": false,
					"allow_update_branch": true,
					"web_commit_signoff_required": true,
					"security_and_analysis": {
						"secret_scanning": {"status": "enabled"},
						"secret_scanning_push_protection": {"status": "disabled"},
						"dependabot_security_updates": {"status": "enabled"}
					}
				}`}, nil
			case "repos/acme-org/demo/vulnerability-alerts":
				return execx.Result{ExitCode: 1, Stderr: "gh: Not Found (HTTP 404)"}, errors.New("exit 1")
			case "repos/acme-org/demo/code-security-configuration":
				return execx.Result{Stdout: `{
					"status": "attached",
					"configuration": {
						"id": 42,
						"name": "Org Security Baseline",
						"secret_scanning": "enabled",
						"secret_scanning_push_protection": "enabled",
						"code_scanning_delegated_alert_dismissal": true
					}
				}`}, nil
			default:
				return execx.Result{ExitCode: 1, Stderr: "unexpected: " + strings.Join(call.Args, " ")}, errors.New("unexpected")
			}
		},
	}

	c := ghclient.New(fake)

	repo, err := c.GetRepo(ctx, "acme-org", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !repo.DeleteBranchOnMerge || repo.AllowAutoMerge {
		t.Fatalf("unexpected repo settings: %+v", repo)
	}
	if repo.SecurityAndAnalysis == nil || repo.SecurityAndAnalysis.SecretScanningPushProtection.Status != "disabled" {
		t.Fatalf("unexpected security_and_analysis: %+v", repo.SecurityAndAnalysis)
	}

	alerts, err := c.GetVulnerabilityAlerts(ctx, "acme-org", "demo")
	if err != nil || alerts != ghclient.AlertsDisabled {
		t.Fatalf("GetVulnerabilityAlerts = (%q, %v), want (disabled, nil)", alerts, err)
	}

	cfg, err := c.GetCodeSecurityConfig(ctx, "acme-org", "demo")
	if err != nil || cfg == nil || cfg.Configuration == nil || cfg.Configuration.Name != "Org Security Baseline" {
		t.Fatalf("unexpected code security config: %+v, err=%v", cfg, err)
	}
}
