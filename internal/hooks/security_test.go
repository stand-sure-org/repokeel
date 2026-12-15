package hooks_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/hooks"
)

func TestDiffGlobalRefusesSymlinkWithoutLeakingContents(t *testing.T) {
	tmp := t.TempDir()
	secretFile := filepath.Join(tmp, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("SUPER_SECRET_OAUTH_TOKEN_XYZ\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hooksDir := filepath.Join(tmp, "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(hooksDir, "pre-commit")); err != nil {
		t.Fatal(err)
	}

	diffs, err := hooks.DiffGlobal(hooksDir)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, d := range diffs {
		if strings.Contains(d.Diff, "SUPER_SECRET_OAUTH_TOKEN_XYZ") {
			t.Fatalf("DiffGlobal leaked symlink target contents in %+v", d)
		}
		if d.RelPath == "pre-commit" && d.Status == "symlink_refused" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected symlink_refused status for pre-commit, got %+v", diffs)
	}
}

func TestInstallGlobalRefusesSymlinkedSubdirAndDevNullNotTTY(t *testing.T) {
	// /dev/null MUST NOT be treated as an interactive TTY
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	if hooks.IsFileTTY(devNull) {
		t.Fatal("IsFileTTY(/dev/null) returned true; /dev/null is not a TTY")
	}

	// Symlinked subdir inside targetDir must be refused by InstallGlobal
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside")
	hooksDir := filepath.Join(tmp, "hooks")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(hooksDir, "pre-commit.d")); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	_, err = hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir: hooksDir,
		Getenv:    func(string) string { return "" },
		IsTTY:     func() bool { return true },
		In:        strings.NewReader("y\n"),
		Out:       &out,
	})
	if err == nil {
		t.Fatal("expected InstallGlobal to refuse symlinked pre-commit.d directory")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("InstallGlobal wrote into symlinked outside dir: %v", entries)
	}
}

func TestDoctorMarksModifiedHookUnhealthy(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	hooksDir := filepath.Join(home, ".config", "git", "hooks")
	gitignore := filepath.Join(home, ".gitignore_global")
	if err := os.WriteFile(gitignore, []byte(".DS_Store\n.idea/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if _, err := hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir: hooksDir,
		Getenv:    func(string) string { return "" },
		IsTTY:     func() bool { return true },
		In:        strings.NewReader("y\n"),
		Out:       &out,
	}); err != nil {
		t.Fatal(err)
	}

	// Tamper with 20-gitleaks
	if err := os.WriteFile(filepath.Join(hooksDir, "pre-commit.d", "20-gitleaks"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			if call.Name == "git" {
				return execx.Result{Stdout: hooksDir + "\n"}, nil
			}
			if call.Name == "gitleaks" {
				return execx.Result{Stdout: "gitleaks version 8.30.1\n"}, nil
			}
			return execx.Result{}, nil
		},
	}

	rep, err := hooks.RunDoctor(ctx, fake, hooks.DoctorOptions{
		HomeDir:         home,
		GlobalHooksDir:  hooksDir,
		GitignoreGlobal: gitignore,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Healthy {
		t.Fatalf("expected Healthy=false when 20-gitleaks is tampered, got %+v", rep)
	}
}
