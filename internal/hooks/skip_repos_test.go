package hooks_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/hooks"
)

// skipFixture makes a folder with two Entire clones that both sign: "vendored"
// (origin github.com/Upstream/Vendored) and "mine" (origin github.com/me/mine).
func skipFixture(t *testing.T) (root string, runner *execx.FakeRunner) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vendored", "mine"} {
		for _, d := range []string{".git", ".entire"} {
			if err := os.MkdirAll(filepath.Join(root, name, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, name, ".entire", "settings.local.json"), []byte(`{"enabled":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			switch strings.Join(call.Args, " ") {
			case "rev-parse --git-common-dir":
				return execx.Result{Stdout: ".git\n"}, nil
			case "config --local --get remote.origin.url":
				if filepath.Base(call.Dir) == "vendored" {
					return execx.Result{Stdout: "https://github.com/Upstream/Vendored.git\n"}, nil
				}
				return execx.Result{Stdout: "git@github.com:me/mine.git\n"}, nil
			}
			return execx.Result{}, nil
		},
	}
}

func skipDoctor(t *testing.T, runner execx.Runner, paths ...string) hooks.DoctorReport {
	t.Helper()
	rep, err := hooks.RunDoctor(context.Background(), runner, hooks.DoctorOptions{
		HomeDir:         t.TempDir(),
		GlobalHooksDir:  t.TempDir(),
		GitignoreGlobal: filepath.Join(t.TempDir(), "none"),
		RepoPaths:       paths,
		SkipRepos:       []string{"upstream/vendored"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestDoctor_folder_scan_leaves_out_skipped_repos(t *testing.T) {
	root, runner := skipFixture(t)
	rep := skipDoctor(t, runner, root)
	if len(rep.Repos) != 1 || rep.Repos[0].Path != filepath.Join(root, "mine") {
		t.Errorf("Repos = %+v, want only mine", rep.Repos)
	}
	if len(rep.SkippedRepos) != 1 || rep.SkippedRepos[0] != filepath.Join(root, "vendored") {
		t.Errorf("SkippedRepos = %v, want vendored", rep.SkippedRepos)
	}
	data, err := json.Marshal(rep)
	if err != nil || !strings.Contains(string(data), `"skipped_repos"`) {
		t.Errorf("JSON does not report the skip: %s (%v)", data, err)
	}
}

func TestDoctor_still_checks_a_skipped_repo_named_directly(t *testing.T) {
	root, runner := skipFixture(t)
	vendored := filepath.Join(root, "vendored")
	// Named after the folder that skipped it: it is checked, not also listed as skipped.
	rep := skipDoctor(t, runner, root, vendored)
	if len(rep.Repos) != 2 || len(rep.SkippedRepos) != 0 {
		t.Fatalf("Repos = %+v, SkippedRepos = %v", rep.Repos, rep.SkippedRepos)
	}
}

func TestFixEntireInRepos_folder_scan_never_writes_to_skipped_repos(t *testing.T) {
	root, runner := skipFixture(t)
	res, err := hooks.FixEntireInRepos(context.Background(), runner, []string{root}, []string{"upstream/vendored"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Path != filepath.Join(root, "mine") || !res[0].Changed || !res[1].Skipped || res[1].Changed {
		t.Fatalf("results: %+v", res)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "vendored", ".entire", "settings.local.json")); string(data) != `{"enabled":true}` {
		t.Fatalf("wrote to a skipped repo: %s", data)
	}
}

func TestFixEntireInRepos_fixes_a_skipped_repo_named_directly(t *testing.T) {
	root, runner := skipFixture(t)
	vendored := filepath.Join(root, "vendored")
	for _, paths := range [][]string{{root, vendored}, {vendored, root}} {
		res, err := hooks.FixEntireInRepos(context.Background(), runner, paths, []string{"upstream/vendored"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(res) != 2 || res[1].Path != vendored || !res[1].Changed || res[1].Skipped {
			t.Fatalf("paths %v: results: %+v", paths, res)
		}
	}
}
