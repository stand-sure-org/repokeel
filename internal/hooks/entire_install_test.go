package hooks_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/hooks"
)

const entireWrapper = "#!/bin/sh\n# Entire CLI hooks\nentire hooks git post-commit || true\n\"$(dirname \"$0\")/post-commit.pre-entire\" \"$@\"\n"

func installAll(t *testing.T, dir string) {
	t.Helper()
	var out bytes.Buffer
	if _, err := hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir: dir,
		Getenv:    func(string) string { return "" },
		IsTTY:     func() bool { return true },
		In:        strings.NewReader("y\n"),
		Out:       &out,
	}); err != nil {
		t.Fatal(err)
	}
}

// entireWrap does what `entire enable` does to one global hook.
func entireWrap(t *testing.T, dir, hook string) {
	t.Helper()
	if err := os.Rename(filepath.Join(dir, hook), filepath.Join(dir, hook+".pre-entire")); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(dir, hook), entireWrapper)
}

func TestDiffGlobalComparesTheHookEntireWraps(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hooks")
	installAll(t, dir)
	entireWrap(t, dir, "post-commit")

	diffs, err := hooks.DiffGlobal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 0 {
		t.Fatalf("an Entire-wrapped hook whose .pre-entire copy is canonical is up to date, got %+v", diffs)
	}
}

func TestInstallGlobalUpdatesTheWrappedHookAndKeepsEntire(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hooks")
	installAll(t, dir)
	entireWrap(t, dir, "post-commit")
	stale := filepath.Join(dir, "post-commit.pre-entire")
	writeExec(t, stale, "#!/bin/sh\n# old dispatcher\n")

	diffs, err := hooks.DiffGlobal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].InstalledAs != "post-commit.pre-entire" {
		t.Fatalf("expected one diff against post-commit.pre-entire, got %+v", diffs)
	}

	installAll(t, dir)

	wrapper, _ := os.ReadFile(filepath.Join(dir, "post-commit"))
	if string(wrapper) != entireWrapper {
		t.Fatalf("install-global overwrote Entire's wrapper:\n%s", wrapper)
	}
	templates, _ := hooks.CanonicalTemplates()
	var want []byte
	for _, tmpl := range templates {
		if tmpl.RelPath == "post-commit" {
			want = tmpl.Content
		}
	}
	got, _ := os.ReadFile(stale)
	if !bytes.Equal(got, want) {
		t.Fatalf("post-commit.pre-entire was not updated to the canonical dispatcher")
	}
}
