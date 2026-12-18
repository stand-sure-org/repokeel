package hooks_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runSpecKitHook creates a throwaway repo, writes files, stages the named ones,
// and runs the 50-speckit template there. It returns the exit code and stderr.
func runSpecKitHook(t *testing.T, files, staged []string) (int, string) {
	t.Helper()
	for _, bin := range []string{"python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not available", bin)
		}
	}
	hook, err := filepath.Abs("templates/pre-commit.d/50-speckit")
	if err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		// Keep __pycache__ out of templates/: go:embed would bundle it.
		"PYTHONDONTWRITEBYTECODE=1",
	}
	run := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = repo
		cmd.Env = env
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		return stderr.String(), err
	}

	if out, err := run("git", "init", "-q"); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	for _, f := range append([]string{".specify/memory/constitution.md"}, files...) {
		p := filepath.Join(repo, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := run("git", append([]string{"add", "--"}, staged...)...); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}

	stderr, err := run("python3", hook)
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, stderr
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), stderr
	default:
		t.Fatalf("run hook: %v", err)
		return -1, ""
	}
}

func TestSpecKitHookSyncAcrossLayouts(t *testing.T) {
	tests := []struct {
		name     string
		files    []string
		staged   []string
		wantCode int
		want     string // substring of stderr; empty means no output at all
	}{
		{
			name:     "specs blocks spec without plan",
			files:    []string{"specs/x/spec.md", "specs/x/plan.md"},
			staged:   []string{"specs/x/spec.md"},
			wantCode: 1,
			want:     "specs/x: spec.md is staged, but existing plan.md is not staged.",
		},
		{
			name:     "specs blocks uppercase names",
			files:    []string{"specs/x/SPEC.md", "specs/x/PLAN.md"},
			staged:   []string{"specs/x/SPEC.md"},
			wantCode: 1,
			want:     "specs/x: SPEC.md is staged, but existing PLAN.md is not staged.",
		},
		{
			name:     "specs blocks tasks without spec or plan",
			files:    []string{"specs/x/tasks.md"},
			staged:   []string{"specs/x/tasks.md"},
			wantCode: 1,
			want:     "specs/x: tasks.md exists without spec.md, plan.md.",
		},
		{
			name:   ".specify/specs warns",
			files:  []string{".specify/specs/x/spec.md", ".specify/specs/x/plan.md"},
			staged: []string{".specify/specs/x/spec.md"},
			want:   ".specify/specs/x: spec.md is staged, but existing plan.md is not staged.",
		},
		{
			name:   ".specify/features warns on uppercase names",
			files:  []string{".specify/features/x/SPEC.md", ".specify/features/x/PLAN.md"},
			staged: []string{".specify/features/x/SPEC.md"},
			want:   ".specify/features/x: SPEC.md is staged, but existing PLAN.md is not staged.",
		},
		{
			name:   ".specify/features warns on plan without tasks",
			files:  []string{".specify/features/x/plan.md", ".specify/features/x/tasks.md", ".specify/features/x/spec.md"},
			staged: []string{".specify/features/x/plan.md"},
			want:   ".specify/features/x: plan.md is staged, but existing tasks.md is not staged.",
		},
		{
			name:   "in sync is silent",
			files:  []string{".specify/features/x/SPEC.md", ".specify/features/x/PLAN.md"},
			staged: []string{".specify/features/x/SPEC.md", ".specify/features/x/PLAN.md"},
		},
		{
			name:   "nested review named like an artifact is not the artifact",
			files:  []string{".specify/features/x/reviews/spec.md", ".specify/features/x/PLAN.md"},
			staged: []string{".specify/features/x/reviews/spec.md"},
		},
		{
			name:   "file directly in the features folder is ignored",
			files:  []string{".specify/features/README.md"},
			staged: []string{".specify/features/README.md"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stderr := runSpecKitHook(t, tt.files, tt.staged)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d; stderr:\n%s", code, tt.wantCode, stderr)
			}
			if tt.want == "" && stderr != "" {
				t.Errorf("want no output, got:\n%s", stderr)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr missing %q, got:\n%s", tt.want, stderr)
			}
		})
	}
}

func TestSpecKitHookWarningsDoNotHideBlockingErrors(t *testing.T) {
	code, stderr := runSpecKitHook(t,
		[]string{
			"specs/a/spec.md", "specs/a/plan.md",
			".specify/features/b/SPEC.md", ".specify/features/b/PLAN.md",
		},
		[]string{"specs/a/spec.md", ".specify/features/b/SPEC.md"},
	)
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"specs/a: spec.md", ".specify/features/b: SPEC.md"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q, got:\n%s", want, stderr)
		}
	}
}
