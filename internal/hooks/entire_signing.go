package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/gitexec"
)

// signKey is Entire's setting for signing the commits it writes to checkpoint
// refs. Left on, every import and push runs gitsign, which waits for an OIDC
// login that never comes under launchd. Only the checkpoint repository itself
// may sign.
const signKey = "sign_checkpoint_commits"

// EntireSigning describes one clone's Entire checkpoint-signing setting.
type EntireSigning struct {
	Path           string `json:"path"`
	Enabled        bool   `json:"enabled"`
	CheckpointRepo bool   `json:"checkpoint_repo,omitempty"`
	// Sign is the effective value: settings.local.json wins over the tracked
	// settings.json, and an absent key means Entire's default (sign).
	Sign     bool   `json:"sign"`
	Source   string `json:"source,omitempty"`
	NeedsFix bool   `json:"needs_fix"`
	Err      string `json:"error,omitempty"`
}

func entireLocalPath(repoDir string) string {
	return filepath.Join(repoDir, ".entire", "settings.local.json")
}

func entireSharedPath(repoDir string) string {
	return filepath.Join(repoDir, ".entire", "settings.json")
}

// readEntireSettings returns nil, nil for a missing file.
func readEntireSettings(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// pick returns the local value of key if set, else the shared one.
func pick(local, shared map[string]any, key string) (any, string, bool) {
	if v, ok := local[key]; ok {
		return v, "settings.local.json", true
	}
	if v, ok := shared[key]; ok {
		return v, "settings.json", true
	}
	return nil, "", false
}

func checkpointRepoName(local, shared map[string]any) string {
	v, _, _ := pick(local, shared, "strategy_options")
	so, _ := v.(map[string]any)
	cr, _ := so["checkpoint_remote"].(map[string]any)
	name, _ := cr["repo"].(string)
	return name
}

// originRepoName turns git@github.com:o/r.git or https://github.com/o/r into o/r.
func originRepoName(url string) string {
	u := strings.TrimSuffix(strings.TrimSpace(url), "/")
	u = strings.TrimSuffix(u, ".git")
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
		if j := strings.Index(u, "/"); j >= 0 {
			u = u[j+1:]
		}
	} else if i := strings.Index(u, ":"); i >= 0 {
		u = u[i+1:]
	}
	return strings.ToLower(u)
}

// CheckEntireSigning reports whether an Entire-enabled clone signs its
// checkpoint commits. originURL is the clone's remote.origin.url.
func CheckEntireSigning(repoDir, originURL string) EntireSigning {
	st := EntireSigning{Path: filepath.Clean(repoDir)}
	local, err := readEntireSettings(entireLocalPath(repoDir))
	if err != nil {
		st.Err = err.Error()
		return st
	}
	shared, err := readEntireSettings(entireSharedPath(repoDir))
	if err != nil {
		st.Err = err.Error()
		return st
	}
	enabled, _, _ := pick(local, shared, "enabled")
	st.Enabled = enabled == true
	if !st.Enabled {
		return st
	}
	if cp := checkpointRepoName(local, shared); cp != "" && originRepoName(originURL) == strings.ToLower(cp) {
		st.CheckpointRepo = true
	}
	st.Sign = true
	if v, src, ok := pick(local, shared, signKey); ok {
		st.Source = src
		st.Sign = v != false
	}
	st.NeedsFix = st.Sign && !st.CheckpointRepo
	return st
}

// FixEntireSigning sets sign_checkpoint_commits to false in the clone's
// untracked .entire/settings.local.json when CheckEntireSigning says it is
// needed. It never touches the tracked settings.json, keeps the file's other
// keys and mode, and writes atomically. With apply false it only reports
// whether it would change anything.
func FixEntireSigning(repoDir, originURL string, apply bool) (EntireSigning, bool, error) {
	st := CheckEntireSigning(repoDir, originURL)
	if st.Err != "" {
		return st, false, errors.New(st.Err)
	}
	if !st.NeedsFix {
		return st, false, nil
	}
	if !apply {
		return st, true, nil
	}
	path := entireLocalPath(repoDir)
	local, err := readEntireSettings(path)
	if err != nil {
		return st, false, err
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if local == nil {
		local = map[string]any{}
	}
	local[signKey] = false
	data, err := json.MarshalIndent(local, "", "  ")
	if err != nil {
		return st, false, err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings.local.json.*")
	if err != nil {
		return st, false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return st, false, err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return st, false, err
	}
	if err := tmp.Close(); err != nil {
		return st, false, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return st, false, err
	}
	return CheckEntireSigning(repoDir, originURL), true, nil
}

// EntireFixResult is one repo's outcome from FixEntireInRepos.
type EntireFixResult struct {
	EntireSigning
	Changed bool `json:"changed"`
	// Skipped means a folder scan left the repo out, so it was not checked.
	Skipped bool `json:"skipped,omitempty"`
}

// FixEntireInRepos runs FixEntireSigning on every repo found under paths (a
// repo, or a directory of repos, as `hooks doctor` takes them). Folder scans
// leave out origins in skipRepos. It returns Entire-enabled repos and skipped
// ones.
func FixEntireInRepos(ctx context.Context, runner execx.Runner, paths, skipRepos []string, apply bool) ([]EntireFixResult, error) {
	if runner == nil {
		runner = execx.OSRunner{}
	}
	git := gitexec.New(runner)
	var out []EntireFixResult
	var errs []error
	repoDirs, skipped := repoTargets(ctx, git, paths, skipRepos)
	for _, repoDir := range skipped {
		out = append(out, EntireFixResult{EntireSigning: EntireSigning{Path: repoDir}, Skipped: true})
	}
	for _, repoDir := range repoDirs {
		originURL, _, _ := git.ConfigGet(ctx, repoDir, "local", "remote.origin.url")
		st, changed, err := FixEntireSigning(repoDir, originURL, apply)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", repoDir, err))
		}
		if st.Enabled || st.Err != "" {
			out = append(out, EntireFixResult{EntireSigning: st, Changed: changed})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, errors.Join(errs...)
}
