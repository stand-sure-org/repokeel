package hooks_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/hooks"
)

// Entire wraps global hooks by moving each to <hook>.pre-entire and putting
// its own wrapper in place, which then runs <hook>.pre-entire with
// ENTIRE_CHAINING_<HOOK>=1 set. These tests run each canonical dispatcher
// that way.

func chainingVar(hook string) string {
	return "ENTIRE_CHAINING_" + strings.ToUpper(strings.ReplaceAll(hook, "-", "_"))
}

func topLevelHookTemplates(t *testing.T) map[string][]byte {
	t.Helper()
	templates, err := hooks.CanonicalTemplates()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, tmpl := range templates {
		if !strings.Contains(tmpl.RelPath, "/") {
			out[tmpl.RelPath] = tmpl.Content
		}
	}
	if len(out) == 0 {
		t.Fatal("no top-level hook templates")
	}
	return out
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// runAsPreEntire installs content as <global>/<hook>.pre-entire, makes a repo
// whose local hooks are set up by setup, and runs the dispatcher there.
func runAsPreEntire(t *testing.T, hook string, content []byte, setup func(localHooks, marks string)) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	global := t.TempDir()
	dispatcher := filepath.Join(global, hook+".pre-entire")
	writeExec(t, dispatcher, string(content))

	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	marks := t.TempDir()
	setup(filepath.Join(repo, ".git", "hooks"), marks)

	msg := filepath.Join(repo, "MSG")
	if err := os.WriteFile(msg, []byte("subject\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(dispatcher, msg)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), chainingVar(hook)+"=1")
	cmd.Stdin = strings.NewReader("")
	_ = cmd.Run() // some hooks exit non-zero on an empty repo; the marks are what matter
	return marks
}

func marked(marks, name string) bool {
	_, err := os.Stat(filepath.Join(marks, name))
	return err == nil
}

func TestDispatcherRunsLocalHookWhenEntireWrapsIt(t *testing.T) {
	for hook, content := range topLevelHookTemplates(t) {
		t.Run(hook, func(t *testing.T) {
			marks := runAsPreEntire(t, hook, content, func(localHooks, marks string) {
				writeExec(t, filepath.Join(localHooks, hook), "#!/bin/sh\ntouch '"+marks+"/local'\n")
			})
			if !marked(marks, "local") {
				t.Fatalf("%s: repo-local hook did not run when the dispatcher runs as %s.pre-entire", hook, hook)
			}
		})
	}
}

func TestDispatcherSkipsLocalEntireWrapperWhenEntireAlreadyRan(t *testing.T) {
	for hook, content := range topLevelHookTemplates(t) {
		t.Run(hook, func(t *testing.T) {
			marks := runAsPreEntire(t, hook, content, func(localHooks, marks string) {
				writeExec(t, filepath.Join(localHooks, hook), "#!/bin/sh\n# Entire CLI hooks\ntouch '"+marks+"/entire-again'\n")
				writeExec(t, filepath.Join(localHooks, hook+".pre-entire"), "#!/bin/sh\ntouch '"+marks+"/inner'\n")
			})
			if marked(marks, "entire-again") {
				t.Fatalf("%s: the repo's Entire wrapper ran although the global Entire wrapper already had", hook)
			}
			if !marked(marks, "inner") {
				t.Fatalf("%s: the repo hook that Entire wraps (%s.pre-entire) did not run", hook, hook)
			}
		})
	}
}
