package ghclient_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

func TestAPIValidationAndDashDashTerminator(t *testing.T) {
	ctx := context.Background()
	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			return execx.Result{Stdout: `{"name":"demo"}`}, nil
		},
	}
	c := ghclient.New(fake)

	// Path traversal and flag injection MUST be rejected before invoking gh
	for _, tc := range [][2]string{
		{"../other", "demo"},
		{".org", "demo"},
		{"acme-org", "."},
		{"acme-org", ".."},
		{"acme-org", "..github"},
		{"acme-org", "../other/repo"},
		{"-F", "demo"},
		{"acme-org", "demo?foo=bar"},
		{"acme-org", "demo/branches"},
	} {
		if _, err := c.GetRepo(ctx, tc[0], tc[1]); err == nil {
			t.Errorf("GetRepo(%q, %q) should have been rejected", tc[0], tc[1])
		}
	}
	if _, err := c.ListCommitCheckRuns(ctx, "org", "repo", "../../evil"); err == nil {
		t.Error("ListCommitCheckRuns with non-hex SHA should have been rejected")
	}
	if len(fake.SnapshotCalls()) != 0 {
		t.Fatalf("expected 0 gh calls for invalid inputs, got %d", len(fake.SnapshotCalls()))
	}

	// Special org-level dot-repos like ".github" MUST be allowed
	if _, err := c.GetRepo(ctx, "example-org", ".github"); err != nil {
		t.Fatalf("valid GetRepo(.github) failed: %v", err)
	}

	// Valid call MUST place "--" immediately before endpoint
	if _, err := c.GetRepo(ctx, "example-org", "demo"); err != nil {
		t.Fatalf("valid GetRepo failed: %v", err)
	}
	calls := fake.SnapshotCalls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(calls))
	}
	args := calls[1].Args
	if len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != "repos/example-org/demo" {
		t.Fatalf("expected '-- repos/example-org/demo' at end of gh args, got: %s", strings.Join(args, " "))
	}
}
