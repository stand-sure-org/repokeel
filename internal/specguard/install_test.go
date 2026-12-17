package specguard_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/specguard"
)

// TestMain lets the test binary stand in for an installed guard, so the
// self-test runs a real process.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "spec-guard" {
		in, err := io.ReadAll(os.Stdin)
		if err != nil {
			os.Exit(2)
		}
		res, err := specguard.Evaluate(in)
		if err != nil {
			os.Exit(2)
		}
		out, err := res.HookOutput()
		if err != nil {
			os.Exit(2)
		}
		_, _ = os.Stdout.Write(out)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// skipRaceExitDelay stops race-enabled guard processes from sleeping for a
// second each as they exit.
func skipRaceExitDelay(t *testing.T) {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
}

func recommended(t *testing.T, command string, roots ...string) specguard.Settings {
	t.Helper()
	s, err := specguard.RecommendedSettings(command, roots...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func writeSettings(t *testing.T, s specguard.Settings) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, t.TempDir(), "settings.json", string(b))
}

func TestSelfTest(t *testing.T) {
	skipRaceExitDelay(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := []string{"/work/widgets"}
	noFailClosed := recommended(t, exe)
	noFailClosed.Hooks.PreToolUse[0].Hooks[0].OnFailure = ""
	noEdit := recommended(t, exe)
	noEdit.Hooks.PreToolUse = noEdit.Hooks.PreToolUse[:1]

	tests := []struct {
		name     string
		settings specguard.Settings
		roots    []string
		want     string // substring of a problem; empty means healthy
	}{
		{name: "recommended", settings: recommended(t, exe)},
		{name: "recommended for a root", settings: recommended(t, exe, root...), roots: root},
		{name: "installed for another root", settings: recommended(t, exe, "/work/other"), roots: root, want: "no spec-guard hook for Write"},
		{name: "empty", want: "no spec-guard hook for Write"},
		{name: "Edit not covered", settings: noEdit, want: "no spec-guard hook for Edit"},
		{name: "not fail closed", settings: noFailClosed, want: "onFailure"},
		{name: "program missing", settings: recommended(t, "/nonexistent/repokeel"), want: "hook failed"},
		{name: "guard never objects", settings: recommended(t, "/usr/bin/true"), want: "asked=false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := specguard.SelfTest(context.Background(), writeSettings(t, tt.settings), nil, tt.roots)
			if err != nil {
				t.Fatal(err)
			}
			check(t, "problems", got, tt.want)
		})
	}
}

func TestSelfTestReportsIgnoredHooks(t *testing.T) {
	skipRaceExitDelay(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	project := writeSettings(t, recommended(t, exe))
	b, err := os.ReadFile(project)
	if err != nil {
		t.Fatal(err)
	}
	managed := writeFile(t, t.TempDir(), "managed.json", strings.Replace(string(b), "{", `{"allowManagedHooksOnly":true,`, 1))
	open := writeFile(t, t.TempDir(), "managed.json", `{}`)
	missing := filepath.Join(t.TempDir(), "none.json")

	for _, tc := range []struct{ name, settings, managed, want string }{
		{"project hooks under managed-only", project, managed, "allowManagedHooksOnly"},
		{"hooks in the managed file itself", managed, managed, ""},
		{"managed settings allow project hooks", project, open, ""},
		{"no managed settings", project, missing, ""},
	} {
		got, err := specguard.SelfTest(context.Background(), tc.settings, []string{tc.managed}, nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		check(t, tc.name, got, tc.want)
	}

	bad := writeFile(t, t.TempDir(), "managed.json", "{")
	if _, err := specguard.SelfTest(context.Background(), project, []string{bad}, nil); err == nil {
		t.Error("unreadable managed settings must be an error, not a pass")
	}
}
