package specguard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const selfTestTimeout = 30 * time.Second

// Handler is one command hook entry in a Claude Code settings file.
type Handler struct {
	Type      string   `json:"type"`
	If        string   `json:"if,omitempty"`
	Command   string   `json:"command"`
	Args      []string `json:"args,omitempty"`
	OnFailure string   `json:"onFailure,omitempty"`
}

// HookGroup is one matcher and its handlers.
type HookGroup struct {
	Matcher string    `json:"matcher"`
	Hooks   []Handler `json:"hooks"`
}

// Settings is the part of a Claude Code settings file the guard uses.
type Settings struct {
	Hooks struct {
		PreToolUse []HookGroup `json:"PreToolUse"`
	} `json:"hooks"`
}

// ManagedSettingsPaths are where Claude Code reads machine-wide settings on
// macOS and Linux.
var ManagedSettingsPaths = []string{
	"/Library/Application Support/ClaudeCode/managed-settings.json",
	"/etc/claude-code/managed-settings.json",
}

// guardedPatterns returns the paths the hook runs on, under the given absolute
// directories or, with none, anywhere. The leading // anchors a pattern at the
// filesystem root, so it matches whatever directory Claude is in.
func guardedPatterns(roots []string) ([]string, error) {
	prefixes := []string{"//**"}
	if len(roots) > 0 {
		prefixes = nil
	}
	for _, r := range roots {
		if !filepath.IsAbs(r) || filepath.Clean(r) == "/" {
			return nil, fmt.Errorf("root %q must be an absolute directory other than /", r)
		}
		if strings.ContainsAny(r, `*?[]{}()!\`) {
			return nil, fmt.Errorf("root %q contains a pattern character", r)
		}
		prefixes = append(prefixes, "/"+filepath.ToSlash(filepath.Clean(r)))
	}
	var out []string
	for _, p := range prefixes {
		out = append(out, p+"/.specify/**", p+"/specs/**")
	}
	return out, nil
}

// RecommendedSettings returns the hook entries that run command for documents
// under roots, or anywhere if there are none. Each tool needs its own entry,
// because an "if" holds a single rule. onFailure makes Claude Code block the
// edit when the guard is missing, crashes or times out; the "if" keeps that from
// blocking edits to unrelated files.
func RecommendedSettings(command string, roots ...string) (Settings, error) {
	patterns, err := guardedPatterns(roots)
	if err != nil {
		return Settings{}, err
	}
	var s Settings
	for _, tool := range []string{"Write", "Edit"} {
		g := HookGroup{Matcher: tool}
		for _, p := range patterns {
			g.Hooks = append(g.Hooks, Handler{
				Type: "command", If: tool + "(" + p + ")",
				Command: command, Args: []string{"spec-guard"}, OnFailure: "block",
			})
		}
		s.Hooks.PreToolUse = append(s.Hooks.PreToolUse, g)
	}
	return s, nil
}

// ignoredBecause explains why Claude Code won't run hooks from settingsPath, or
// returns "" if nothing in the managed settings stops them.
func ignoredBecause(settingsPath string, managedPaths []string) (string, error) {
	given, err := os.Stat(settingsPath)
	if err != nil {
		return "", err
	}
	for _, p := range managedPaths {
		info, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if os.SameFile(given, info) {
			return "", nil
		}
		b, err := os.ReadFile(p) // #nosec G304 -- fixed system paths
		if err != nil {
			return "", err
		}
		var managed struct {
			ManagedOnly bool `json:"allowManagedHooksOnly"`
		}
		if err := json.Unmarshal(b, &managed); err != nil {
			return "", fmt.Errorf("parse %s: %w", p, err)
		}
		if managed.ManagedOnly {
			return fmt.Sprintf("Claude Code ignores the hooks in %s, because %s sets allowManagedHooksOnly; install them there instead", settingsPath, p), nil
		}
	}
	return "", nil
}

// SelfTest reads a Claude Code settings file and runs the spec-guard hooks it
// configures against known-bad and known-good edits, the way Claude Code would.
// It returns the problems found, including managed settings that make Claude
// Code ignore the file. It can't check that Claude Code applies the "if"
// conditions, only that they are the recommended ones for roots.
func SelfTest(ctx context.Context, settingsPath string, managedPaths, roots []string) ([]string, error) {
	wanted, err := RecommendedSettings("", roots...)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(settingsPath) // #nosec G304 -- the user names the file
	if err != nil {
		return nil, err
	}
	var settings Settings
	if err := json.Unmarshal(b, &settings); err != nil {
		return nil, fmt.Errorf("parse %s: %w", settingsPath, err)
	}

	dir, err := os.MkdirTemp("", "spec-guard-self-test-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	target := filepath.Join(dir, ".specify", "memory", "constitution.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return nil, err
	}
	const rule = "1. **Sample.** This rule never changes.\n"
	if err := os.WriteFile(target, []byte(rule), 0o600); err != nil {
		return nil, err
	}

	var problems []string
	ignored, err := ignoredBecause(settingsPath, managedPaths)
	if err != nil {
		return nil, err
	}
	if ignored != "" {
		problems = append(problems, ignored)
	}
	for _, want := range wanted.Hooks.PreToolUse {
		tool := want.Matcher
		for _, wh := range want.Hooks {
			h, ok := findHandler(settings, tool, wh.If)
			if !ok {
				problems = append(problems, fmt.Sprintf("no spec-guard hook for %s with if %q", tool, wh.If))
				continue
			}
			if h.OnFailure != "block" {
				problems = append(problems, fmt.Sprintf("%s: onFailure is %q, so a broken guard lets edits through", wh.If, h.OnFailure))
			}
			for _, tc := range []struct {
				text    string
				wantAsk bool
			}{{"1. **Sample.** This rule sometimes changes.\n", true}, {rule, false}} {
				input := map[string]any{"file_path": target, "content": tc.text}
				if tool == "Edit" {
					input = map[string]any{"file_path": target, "old_string": rule, "new_string": tc.text}
				}
				asked, err := runHandler(ctx, h, tool, input)
				switch {
				case err != nil:
					problems = append(problems, fmt.Sprintf("%s: %v", wh.If, err))
				case asked != tc.wantAsk:
					problems = append(problems, fmt.Sprintf("%s: asked=%v for a test edit, want %v", wh.If, asked, tc.wantAsk))
				}
			}
		}
	}
	return problems, nil
}

func findHandler(s Settings, tool, cond string) (Handler, bool) {
	for _, g := range s.Hooks.PreToolUse {
		matches := g.Matcher == "" || g.Matcher == "*"
		for _, m := range strings.Split(g.Matcher, "|") {
			matches = matches || strings.TrimSpace(m) == tool
		}
		if !matches {
			continue
		}
		for _, h := range g.Hooks {
			if h.Type == "command" && h.If == cond && len(h.Args) == 1 && h.Args[0] == "spec-guard" {
				return h, true
			}
		}
	}
	return Handler{}, false
}

func runHandler(ctx context.Context, h Handler, tool string, input map[string]any) (asked bool, err error) {
	payload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": input,
	})
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, selfTestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.Command, h.Args...) // #nosec G204 -- runs the user's own configured hook
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("hook failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() == 0 {
		return false, nil
	}
	var out struct {
		Specific struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return false, errors.New("hook printed something other than JSON")
	}
	return out.Specific.Decision == "ask", nil
}
