package repoinit_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/repoinit"
)

func TestInitDryRunAndNonDestructiveHere(t *testing.T) {
	ctx := context.Background()
	target := filepath.Join(t.TempDir(), "my-svc")

	// Dry-run performs zero filesystem writes
	res, err := repoinit.Run(ctx, &execx.FakeRunner{}, repoinit.Spec{
		Org:         "acme-org",
		Name:        "my-svc",
		TargetDir:   target,
		ProjectType: "go",
		Apply:       false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied || len(res.PlannedSteps) == 0 {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create directory %s", target)
	}

	// Apply --here --skip-remote preserves existing README.md
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	existingReadme := filepath.Join(target, "README.md")
	if err := os.WriteFile(existingReadme, []byte("custom readme\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err = repoinit.Run(ctx, execx.OSRunner{}, repoinit.Spec{
		Org:         "acme-org",
		Name:        "my-svc",
		TargetDir:   target,
		ProjectType: "go",
		Here:        true,
		SkipRemote:  true,
		Apply:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied {
		t.Fatal("expected Applied=true")
	}

	gotReadme, _ := os.ReadFile(existingReadme)
	if string(gotReadme) != "custom readme\n" {
		t.Fatalf("README.md was overwritten: %q", string(gotReadme))
	}
	wf, err := os.ReadFile(filepath.Join(target, ".github/workflows/ci.yaml"))
	if err != nil || !strings.Contains(string(wf), "go test -race") || !strings.Contains(string(wf), "gitleaks/gitleaks-action@") {
		t.Fatalf("missing or invalid ci.yaml: err=%v content=%s", err, wf)
	}
}
