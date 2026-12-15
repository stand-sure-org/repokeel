package repoinit_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/repoinit"
)

func TestInitRejectsPathTraversalAndDanglingSymlink(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Path traversal in repo name MUST be rejected
	for _, badName := range []string{"../escape", "a/b", "-flag", "..", "."} {
		if _, err := repoinit.Run(ctx, &execx.FakeRunner{}, repoinit.Spec{
			Org:         "example-org",
			Name:        badName,
			ProjectType: "go",
			SkipRemote:  true,
			Apply:       false,
		}); err == nil {
			t.Errorf("init with bad name %q should have failed", badName)
		}
	}

	// 2. Dangling symlink at .gitignore inside target dir MUST NOT write outside target dir
	target := filepath.Join(tmp, "repo")
	outside := filepath.Join(tmp, "outside-pwned")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(target, ".gitignore")); err != nil {
		t.Fatal(err)
	}

	_, err := repoinit.Run(ctx, execx.OSRunner{}, repoinit.Spec{
		Org:         "example-org",
		Name:        "repo",
		TargetDir:   target,
		ProjectType: "go",
		Here:        true,
		SkipRemote:  true,
		Apply:       true,
	})
	if err == nil {
		t.Fatal("expected init to refuse dangling symlink .gitignore")
	}
	if _, statErr := os.Stat(outside); !os.IsNotExist(statErr) {
		t.Fatalf("init followed dangling symlink and created %s", outside)
	}
}
