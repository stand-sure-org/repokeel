package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingDefaultReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "missing.yaml"), false)
	if err != nil {
		t.Fatalf("expected nil error for missing default config, got %v", err)
	}
	if cfg.Org != "" || len(cfg.Hooks.ExtraGitignore) != 0 {
		t.Fatalf("expected empty config, got %+v", cfg)
	}
}

func TestLoadMissingExplicitReturnsError(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "missing.yaml"), true); err == nil {
		t.Fatalf("expected error for missing explicit config")
	}
}

func TestLoadValidYAML(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	content := `org: acme-org
audit:
  standard_checks:
    - "^ci / test$"
  skip_repos:
    - demo-repo
  workflow_policy:
    reusable_workflow_owners: [acme-org]
    restricted_actions: [vendor/deploy-action]
    exempt_repos: [acme-org/ci]
hooks:
  extra_gitignore:
    - ".secrets.local"
pr:
  trusted_bots:
    - "acme-bot[bot]"
init:
  reusable_workflows:
    go: "acme-org/ci/.github/workflows/go.yml@0123456789abcdef0123456789abcdef01234567"
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p, true)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Org != "acme-org" {
		t.Errorf("Org=%q, want acme-org", cfg.Org)
	}
	if len(cfg.Audit.StandardChecks) != 1 || cfg.Audit.StandardChecks[0] != "^ci / test$" {
		t.Errorf("unexpected StandardChecks: %+v", cfg.Audit.StandardChecks)
	}
	wp := cfg.Audit.WorkflowPolicy
	if len(wp.ReusableWorkflowOwners) != 1 || len(wp.RestrictedActions) != 1 || len(wp.ExemptRepos) != 1 {
		t.Errorf("unexpected WorkflowPolicy: %+v", wp)
	}
	if len(cfg.Hooks.ExtraGitignore) != 1 || cfg.Hooks.ExtraGitignore[0] != ".secrets.local" {
		t.Errorf("unexpected ExtraGitignore: %+v", cfg.Hooks.ExtraGitignore)
	}
	if len(cfg.PR.TrustedBots) != 1 || cfg.PR.TrustedBots[0] != "acme-bot[bot]" {
		t.Errorf("unexpected TrustedBots: %+v", cfg.PR.TrustedBots)
	}
	if cfg.Init.ReusableWorkflows["go"] == "" {
		t.Errorf("expected go reusable workflow")
	}
}

func TestResolveOrgPriority(t *testing.T) {
	cfg := Config{Org: "from-config"}
	t.Setenv("REPOKEEL_ORG", "")
	if got := ResolveOrg("", cfg); got != "from-config" {
		t.Errorf("got %q, want from-config", got)
	}
	t.Setenv("REPOKEEL_ORG", "from-env")
	if got := ResolveOrg("", cfg); got != "from-env" {
		t.Errorf("got %q, want from-env", got)
	}
	if got := ResolveOrg("from-flag", cfg); got != "from-flag" {
		t.Errorf("got %q, want from-flag", got)
	}
}

func TestLoadAuditRepos(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	content := `audit:
  repos:
    mcp-langchain-bridge:
      required_checks: ["test"]
      ignored_checks: ["merge-checks / outdated"]
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	rc := cfg.Audit.Repos["mcp-langchain-bridge"]
	if len(rc.RequiredChecks) != 1 || rc.RequiredChecks[0] != "test" ||
		len(rc.IgnoredChecks) != 1 || rc.IgnoredChecks[0] != "merge-checks / outdated" {
		t.Fatalf("unexpected repos entry: %+v", rc)
	}
}

func TestLoadAuditReposRejectsConflicts(t *testing.T) {
	cases := map[string]string{
		"required and ignored": `audit:
  repos:
    demo:
      required_checks: ["test"]
      ignored_checks: ["test"]
`,
		"same repo twice": `audit:
  repos:
    Demo:
      required_checks: ["a"]
    demo:
      required_checks: ["b"]
`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p, true); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}

func TestLoadHooksSkipRepos(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	write := func(entry string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("hooks:\n  skip_repos: ["+entry+"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`"upstream/vendored"`)
	cfg, err := Load(p, true)
	if err != nil || len(cfg.Hooks.SkipRepos) != 1 || cfg.Hooks.SkipRepos[0] != "upstream/vendored" {
		t.Fatalf("SkipRepos=%v err=%v", cfg.Hooks.SkipRepos, err)
	}
	// A bare name or a URL would never match, so the repo would quietly not be skipped.
	for _, bad := range []string{`"vendored"`, `"https://github.com/upstream/vendored"`, `"upstream/"`} {
		write(bad)
		if _, err := Load(p, true); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}

func TestTagCommandNeedsVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for content, ok := range map[string]bool{
		"release:\n  tag_command: \"owner-tag {version}\"\n": true,
		"release:\n  tag_command: owner-tag\n":               false,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path, true); (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok = %v", content, err, ok)
		}
	}
}
