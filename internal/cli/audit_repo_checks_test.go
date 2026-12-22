package cli

import (
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/config"
)

func TestRepoCheckPoliciesCarriesConfig(t *testing.T) {
	got := repoCheckPolicies(config.AuditConfig{Repos: map[string]config.RepoAuditConfig{
		"bridge": {RequiredChecks: []string{"test"}, IgnoredChecks: []string{"merge-checks / outdated"}},
	}})
	p := got["bridge"]
	if len(p.Required) != 1 || p.Required[0] != "test" || len(p.Ignored) != 1 || p.Ignored[0] != "merge-checks / outdated" {
		t.Fatalf("unexpected policy: %+v", got)
	}
	if repoCheckPolicies(config.AuditConfig{}) != nil {
		t.Fatal("no repos config should give a nil policy map")
	}
}

func TestFormatChecksDriftShowsDeclaredWithNoCI(t *testing.T) {
	out := formatChecksDrift(audit.RepoAuditReport{NoCIObserved: true, DeclaredNotRequired: []string{"test"}})
	if !strings.Contains(out, "DECLARED NOT REQUIRED: test") || !strings.Contains(out, "no CI observed") {
		t.Fatalf("declared drift hidden behind no-CI: %q", out)
	}
}
