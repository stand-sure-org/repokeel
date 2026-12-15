package execx_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

func TestOSRunnerSuccessAndStderrInError(t *testing.T) {
	r := execx.OSRunner{}
	ctx := context.Background()

	res, err := r.Run(ctx, execx.Spec{}, "git", "--version")
	if err != nil {
		t.Fatalf("git --version failed: %v", err)
	}
	if !strings.Contains(res.Stdout, "git version") || res.ExitCode != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Non-zero exit includes stderr detail in error message
	res, err = r.Run(ctx, execx.Spec{Dir: t.TempDir()}, "git", "rev-parse", "--show-toplevel")
	if err == nil {
		t.Fatal("expected error outside git repo")
	}
	if res.ExitCode == 0 {
		t.Fatalf("expected non-zero exit code, got %d", res.ExitCode)
	}
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("expected stderr detail in error, got: %v", err)
	}
}
