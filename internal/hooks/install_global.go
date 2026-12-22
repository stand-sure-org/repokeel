package hooks

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"github.com/stand-sure-org/repokeel/internal/output"
)

// AgentEnvVars are environment variables that identify an AI coding agent or CI caller.
// Agents and automated CI sessions are blocked from mutating global Git hooks directly.
var AgentEnvVars = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_SESSION_ID",
	"CLAUDE_SESSION_ID",
	"GEMINI_SESSION_ID",
	"CODEX_SANDBOX",
	"OPENAI_CODEX",
	"CODEX_CI",
	"ANTIGRAVITY_AGENT",
	"ANTIGRAVITY_CLI_ALIAS",
	"CURSOR_AGENT",
	"CURSOR_TRACE_ID",
	"WINDSURF",
	"AIDER",
	"OPENCODE",
	"GITHUB_ACTIONS",
	"CI",
}

// DetectAgentCaller returns the first agent environment variable found, if any.
func DetectAgentCaller(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, key := range AgentEnvVars {
		if strings.TrimSpace(getenv(key)) != "" {
			return key
		}
	}
	return ""
}

// IsFileTTY reports whether f is a real interactive terminal (returns false for /dev/null).
func IsFileTTY(f *os.File) bool {
	if f == nil {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

// IsStdinTTY reports whether os.Stdin is a real interactive terminal.
func IsStdinTTY() bool {
	return IsFileTTY(os.Stdin)
}

// InstallGlobalOptions configures `hooks install-global`.
type InstallGlobalOptions struct {
	TargetDir     string
	PrintCommands bool
	DryRun        bool
	Getenv        func(string) string
	IsTTY         func() bool
	In            io.Reader
	Out           io.Writer
}

// InstallGlobalResult reports what `hooks install-global` wrote or proposed.
type InstallGlobalResult struct {
	TargetDir string     `json:"target_dir"`
	Written   []string   `json:"written,omitempty"`
	Diffs     []FileDiff `json:"diffs,omitempty"`
	Skipped   bool       `json:"skipped"`
	Reason    string     `json:"reason,omitempty"`
}

// InstallGlobal installs canonical embedded global hooks into TargetDir.
// Strictly enforces an interactive human-only security boundary: refuses with
// ExitPolicyRefused (6) whenever an agent env var is set or stdin is not a real
// interactive TTY, unless PrintCommands or DryRun is requested.
func InstallGlobal(opts InstallGlobalOptions) (InstallGlobalResult, error) {
	targetDir := opts.TargetDir
	if targetDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return InstallGlobalResult{}, err
		}
		targetDir = filepath.Join(home, ".config", "git", "hooks")
	}
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	in := opts.In
	if in == nil {
		in = os.Stdin
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	isTTY := opts.IsTTY
	if isTTY == nil {
		isTTY = IsStdinTTY
	}

	diffs, err := DiffGlobal(targetDir)
	if err != nil {
		return InstallGlobalResult{}, err
	}

	if opts.PrintCommands || opts.DryRun {
		if len(diffs) == 0 {
			fmt.Fprintf(out, "# %s is already up to date with canonical templates.\n", targetDir)
			return InstallGlobalResult{TargetDir: targetDir, Skipped: true, Reason: "up-to-date"}, nil
		}
		fmt.Fprintf(out, "# %d file(s) differ from canonical templates in %s\n", len(diffs), targetDir)
		fmt.Fprintf(out, "# Run interactively as a human in your terminal:\n")
		fmt.Fprintf(out, "repokeel hooks install-global\n\n")
		for _, d := range diffs {
			fmt.Fprintf(out, "# [%s] %s\n%s\n", d.Status, d.RelPath, d.Diff)
		}
		return InstallGlobalResult{TargetDir: targetDir, Diffs: diffs, Skipped: true, Reason: "dry-run"}, nil
	}

	// Hard security boundary: refuse agent callers and non-TTY invocations.
	if agentVar := DetectAgentCaller(getenv); agentVar != "" {
		return InstallGlobalResult{}, output.WithCode(
			output.ExitPolicyRefused,
			fmt.Errorf("refusing to write to %s from agent environment (%s is set); run `repokeel hooks install-global --print-commands` instead and have a human apply it", targetDir, agentVar),
		)
	}
	if !isTTY() {
		return InstallGlobalResult{}, output.WithCode(
			output.ExitPolicyRefused,
			fmt.Errorf("refusing to write to %s without an interactive TTY; run `repokeel hooks install-global` directly in a terminal or use `--print-commands`", targetDir),
		)
	}

	if len(diffs) == 0 {
		fmt.Fprintf(out, "%s is already up to date.\n", targetDir)
		return InstallGlobalResult{TargetDir: targetDir, Skipped: true, Reason: "up-to-date"}, nil
	}

	fmt.Fprintf(out, "Pending changes for %s:\n", targetDir)
	for _, d := range diffs {
		if d.InstalledAs != "" {
			fmt.Fprintf(out, "  [%s] %s (as %s; Entire's wrapper is kept)\n", d.Status, d.RelPath, d.InstalledAs)
			continue
		}
		fmt.Fprintf(out, "  [%s] %s\n", d.Status, d.RelPath)
	}
	fmt.Fprintf(out, "Apply these changes? [y/N]: ")

	reader := bufio.NewReader(in)
	answer, _ := reader.ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer != "y" && answer != "yes" {
		return InstallGlobalResult{TargetDir: targetDir, Skipped: true, Reason: "cancelled"}, nil
	}

	templates, err := CanonicalTemplates()
	if err != nil {
		return InstallGlobalResult{}, err
	}
	// Write each changed file where DiffGlobal found it (<hook>.pre-entire for
	// a hook Entire wraps, so Entire's wrapper stays in place).
	diffSet := make(map[string]string, len(diffs))
	for _, d := range diffs {
		target := d.RelPath
		if d.InstalledAs != "" {
			target = d.InstalledAs
		}
		diffSet[d.RelPath] = target
	}

	// Refuse symlink at targetDir itself before writing
	if fi, err := os.Lstat(targetDir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return InstallGlobalResult{}, fmt.Errorf("refusing to install global hooks: %s is a symlink or not a directory", targetDir)
		}
	} else if os.IsNotExist(err) {
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return InstallGlobalResult{}, err
		}
	} else {
		return InstallGlobalResult{}, err
	}

	root, err := os.OpenRoot(targetDir)
	if err != nil {
		return InstallGlobalResult{}, err
	}
	defer root.Close()

	var written []string
	for _, tmpl := range templates {
		target, changed := diffSet[tmpl.RelPath]
		if !changed {
			continue
		}
		if symPath, isSym, err := hasSymlinkComponent(targetDir, target); err != nil {
			return InstallGlobalResult{}, err
		} else if isSym {
			return InstallGlobalResult{}, fmt.Errorf("refusing to write hook %s: symlink detected at %s", target, symPath)
		}

		rel := filepath.FromSlash(target)
		if parent := filepath.Dir(rel); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return InstallGlobalResult{}, fmt.Errorf("refusing/failed mkdir %s under %s: %w", parent, targetDir, err)
			}
		}

		// Atomic write confined to targetDir via root.OpenFile + root.Rename
		tmpName := filepath.Join(filepath.Dir(rel), fmt.Sprintf(".repokeel-tmp-%d-%s", os.Getpid(), filepath.Base(rel)))
		tmpFile, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
		if err != nil {
			return InstallGlobalResult{}, err
		}
		if _, err := tmpFile.Write(tmpl.Content); err != nil {
			tmpFile.Close()
			_ = root.Remove(tmpName)
			return InstallGlobalResult{}, err
		}
		if err := tmpFile.Chmod(0o755); err != nil {
			tmpFile.Close()
			_ = root.Remove(tmpName)
			return InstallGlobalResult{}, err
		}
		if err := tmpFile.Close(); err != nil {
			_ = root.Remove(tmpName)
			return InstallGlobalResult{}, err
		}
		if err := root.Rename(tmpName, rel); err != nil {
			_ = root.Remove(tmpName)
			return InstallGlobalResult{}, err
		}
		written = append(written, target)
	}

	return InstallGlobalResult{
		TargetDir: targetDir,
		Written:   written,
	}, nil
}
