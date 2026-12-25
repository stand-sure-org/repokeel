package hooks_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/hooks"
)

const checkpointRemote = `"strategy_options":{"checkpoint_remote":{"provider":"github","repo":"stand-sure-org/entire-checkpoints"}}`

// entireRepo makes a repo dir with optional .entire/settings.local.json and
// .entire/settings.json bodies ("" leaves the file out).
func entireRepo(t *testing.T, local, shared string) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if local == "" && shared == "" {
		return repo
	}
	if err := os.MkdirAll(filepath.Join(repo, ".entire"), 0o755); err != nil {
		t.Fatal(err)
	}
	if local != "" {
		if err := os.WriteFile(filepath.Join(repo, ".entire", "settings.local.json"), []byte(local), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if shared != "" {
		if err := os.WriteFile(filepath.Join(repo, ".entire", "settings.json"), []byte(shared), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func readLocal(t *testing.T, repo string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".entire", "settings.local.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

const origin = "git@github.com:stand-sure-org/demo.git"

func TestEntireSigning_local_false_is_fine(t *testing.T) {
	repo := entireRepo(t, `{"enabled":true,"sign_checkpoint_commits":false}`, "")
	st := hooks.CheckEntireSigning(repo, origin)
	if !st.Enabled || st.NeedsFix || st.Err != "" {
		t.Fatalf("got %+v", st)
	}
}

func TestEntireSigning_shared_false_with_no_local_key_is_fine(t *testing.T) {
	repo := entireRepo(t, `{"telemetry":false}`, `{"enabled":true,"sign_checkpoint_commits":false}`)
	st := hooks.CheckEntireSigning(repo, origin)
	if !st.Enabled || st.NeedsFix {
		t.Fatalf("got %+v", st)
	}
}

func TestEntireSigning_local_true_overrides_shared_false(t *testing.T) {
	repo := entireRepo(t, `{"sign_checkpoint_commits":true}`, `{"enabled":true,"sign_checkpoint_commits":false}`)
	if st := hooks.CheckEntireSigning(repo, origin); !st.NeedsFix {
		t.Fatalf("got %+v", st)
	}
}

func TestEntireSigning_absent_in_both_needs_fix(t *testing.T) {
	repo := entireRepo(t, `{"enabled":true}`, "")
	if st := hooks.CheckEntireSigning(repo, origin); !st.NeedsFix {
		t.Fatalf("got %+v", st)
	}
}

func TestEntireSigning_not_enabled_is_skipped(t *testing.T) {
	for name, repo := range map[string]string{
		"no .entire":    entireRepo(t, "", ""),
		"enabled false": entireRepo(t, `{"enabled":false}`, ""),
	} {
		st := hooks.CheckEntireSigning(repo, origin)
		if st.Enabled || st.NeedsFix {
			t.Fatalf("%s: got %+v", name, st)
		}
		if _, changed, err := hooks.FixEntireSigning(repo, origin, true); err != nil || changed {
			t.Fatalf("%s: fix changed=%v err=%v", name, changed, err)
		}
	}
	if _, err := os.Stat(filepath.Join(entireRepo(t, "", ""), ".entire")); !os.IsNotExist(err) {
		t.Fatalf("fix must not create .entire in a repo without Entire")
	}
}

func TestEntireSigning_checkpoint_repo_is_exempt(t *testing.T) {
	repo := entireRepo(t, `{"enabled":true,`+checkpointRemote+`}`, "")
	for _, url := range []string{
		"git@github.com:stand-sure-org/entire-checkpoints.git",
		"https://github.com/stand-sure-org/entire-checkpoints",
		"https://github.com/Stand-Sure-Org/Entire-Checkpoints.git",
	} {
		st := hooks.CheckEntireSigning(repo, url)
		if !st.CheckpointRepo || st.NeedsFix {
			t.Fatalf("%s: got %+v", url, st)
		}
	}
	if st := hooks.CheckEntireSigning(repo, "git@github.com:stand-sure-org/entire-checkpoints-old.git"); st.CheckpointRepo {
		t.Fatalf("a different repo with a longer name is not the checkpoint repo: %+v", st)
	}
}

func TestEntireSigning_malformed_json_is_reported_and_left_alone(t *testing.T) {
	bad := `{"enabled":true,`
	repo := entireRepo(t, bad, "")
	st := hooks.CheckEntireSigning(repo, origin)
	if st.Err == "" || st.NeedsFix {
		t.Fatalf("got %+v", st)
	}
	if _, _, err := hooks.FixEntireSigning(repo, origin, true); err == nil {
		t.Fatal("fix must refuse a malformed settings file")
	}
	data, _ := os.ReadFile(filepath.Join(repo, ".entire", "settings.local.json"))
	if string(data) != bad {
		t.Fatalf("malformed file was changed: %q", data)
	}
}

func TestFixEntireSigning_sets_false_and_keeps_other_keys_and_mode(t *testing.T) {
	repo := entireRepo(t, `{"enabled":true,"telemetry":false,`+checkpointRemote+`}`, "")
	if _, changed, err := hooks.FixEntireSigning(repo, origin, true); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	m := readLocal(t, repo)
	if m["sign_checkpoint_commits"] != false || m["telemetry"] != false || m["enabled"] != true || m["strategy_options"] == nil {
		t.Fatalf("got %v", m)
	}
	info, _ := os.Stat(filepath.Join(repo, ".entire", "settings.local.json"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", info.Mode().Perm())
	}
	if st := hooks.CheckEntireSigning(repo, origin); st.NeedsFix {
		t.Fatalf("still needs fix: %+v", st)
	}
	if _, changed, err := hooks.FixEntireSigning(repo, origin, true); err != nil || changed {
		t.Fatalf("second run: changed=%v err=%v", changed, err)
	}
}

func TestFixEntireSigning_creates_local_file_when_only_shared_exists(t *testing.T) {
	repo := entireRepo(t, "", `{"enabled":true}`)
	if _, changed, err := hooks.FixEntireSigning(repo, origin, true); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if m := readLocal(t, repo); len(m) != 1 || m["sign_checkpoint_commits"] != false {
		t.Fatalf("got %v", m)
	}
	shared, _ := os.ReadFile(filepath.Join(repo, ".entire", "settings.json"))
	if string(shared) != `{"enabled":true}` {
		t.Fatalf("tracked settings.json was changed: %s", shared)
	}
}

func TestFixEntireSigning_dry_run_changes_nothing(t *testing.T) {
	body := `{"enabled":true}`
	repo := entireRepo(t, body, "")
	if _, changed, err := hooks.FixEntireSigning(repo, origin, false); err != nil || !changed {
		t.Fatalf("dry run should report the change: changed=%v err=%v", changed, err)
	}
	data, _ := os.ReadFile(filepath.Join(repo, ".entire", "settings.local.json"))
	if string(data) != body {
		t.Fatalf("dry run wrote %q", data)
	}
}

func TestFixEntireSigning_leaves_checkpoint_repo_alone(t *testing.T) {
	body := `{"enabled":true,` + checkpointRemote + `}`
	repo := entireRepo(t, body, "")
	if _, changed, err := hooks.FixEntireSigning(repo, "git@github.com:stand-sure-org/entire-checkpoints.git", true); err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestFixEntireInRepos_reports_each_repo_once(t *testing.T) {
	repo := entireRepo(t, `{"enabled":true}`, "")
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(repo), link); err != nil {
		t.Fatal(err)
	}
	res, err := hooks.FixEntireInRepos(context.Background(), &execx.FakeRunner{}, []string{filepath.Dir(repo), link, repo}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Fatalf("want 1 result, got %d: %+v", len(res), res)
	}
}
