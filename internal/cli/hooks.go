package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/hooks"
	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/specguard"
)

func newHooksCmd(gf *GlobalFlags) *cobra.Command {
	hooksCmd := &cobra.Command{
		Use:   "hooks",
		Short: "Inspect, diff, and install local and global Git hooks",
	}

	// hooks doctor
	var (
		doctorHooksDir    string
		specGuardSettings []string
	)
	doctorCmd := &cobra.Command{
		Use:   "doctor [path...]",
		Short: "Verify global ~/.config/git/hooks, gitleaks, global gitignore, and per-repo hook health",
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := hooks.RunDoctor(cmd.Context(), nil, hooks.DoctorOptions{
				GlobalHooksDir:         doctorHooksDir,
				ExtraGitignorePatterns: gf.Config.Hooks.ExtraGitignore,
				RepoPaths:              args,
				SkipRepos:              gf.Config.Hooks.SkipRepos,
			})
			if err != nil {
				return err
			}
			paths := specGuardSettings
			if !cmd.Flags().Changed("spec-guard-settings") {
				paths = append([]string(nil), specguard.ManagedSettingsPaths...)
				if home, err := os.UserHomeDir(); err == nil {
					paths = append(paths, filepath.Join(home, ".claude", "settings.json"))
				}
			}
			rep.SpecGuard = specguard.Doctor(cmd.Context(), paths, specguard.ManagedSettingsPaths)
			for _, sg := range rep.SpecGuard {
				if len(sg.Problems) > 0 {
					rep.Healthy = false
				}
			}
			if gf.JSON {
				if err := output.WriteJSON(cmd.OutOrStdout(), rep); err != nil {
					return err
				}
			} else {
				w := cmd.OutOrStdout()
				fmt.Fprintf(w, "Global hooks path: %s (expected: %s, match=%v)\n", rep.CoreHooksPath, rep.ExpectedHooksPath, rep.CoreHooksMatch)
				fmt.Fprintf(w, "gitleaks version:  %s\n", nonEmpty(rep.GitleaksVersion, "MISSING"))
				if len(rep.MissingFiles) > 0 {
					fmt.Fprintf(w, "Missing global hooks:   %s\n", strings.Join(rep.MissingFiles, ", "))
				}
				if len(rep.ModifiedFiles) > 0 {
					fmt.Fprintf(w, "Drifted global hooks:   %s\n", strings.Join(rep.ModifiedFiles, ", "))
				}
				if len(rep.NonExecutable) > 0 {
					fmt.Fprintf(w, "Non-executable hooks:   %s\n", strings.Join(rep.NonExecutable, ", "))
				}
				if len(rep.SymlinkRefused) > 0 {
					fmt.Fprintf(w, "Symlink hooks refused:  %s\n", strings.Join(rep.SymlinkRefused, ", "))
				}
				writeUnchainedHooks(w, rep.UnchainedHooks)
				if len(rep.GitignoreMissing) > 0 {
					fmt.Fprintf(w, "Global gitignore missing: %s\n", strings.Join(rep.GitignoreMissing, ", "))
				}
				if len(rep.Repos) > 0 {
					rows := make([][]string, 0, len(rep.Repos))
					for _, r := range rep.Repos {
						status := "ok"
						if len(r.Issues) > 0 {
							status = strings.Join(r.Issues, "; ")
						}
						rows = append(rows, []string{r.Path, fmt.Sprintf("%v", r.HasPreCommitConfig), fmt.Sprintf("%v", r.LocalPreCommitReady), status})
					}
					_ = output.WriteMarkdownTable(w, []string{"Repo", ".pre-commit-config.yaml", "Local Hook", "Status"}, rows)
				}
				if len(rep.SkippedRepos) > 0 {
					fmt.Fprintf(w, "Skipped (hooks.skip_repos): %s\n", strings.Join(rep.SkippedRepos, ", "))
				}
				writeSpecGuardStatus(w, rep.SpecGuard)
				if rep.Healthy {
					fmt.Fprintln(w, "Status: HEALTHY")
				} else {
					fmt.Fprintln(w, "Status: ISSUES FOUND")
				}
			}
			if !rep.Healthy {
				return output.WithCode(output.ExitDriftOrFailed, fmt.Errorf("hook doctor found issues"))
			}
			return nil
		},
	}
	doctorCmd.Flags().StringVar(&doctorHooksDir, "hooks-dir", "", "Override global hooks directory (default ~/.config/git/hooks)")
	doctorCmd.Flags().StringArrayVar(&specGuardSettings, "spec-guard-settings", nil, "Claude Code settings file whose spec-guard hooks to self-test (repeatable; default: the managed settings and ~/.claude/settings.json)")

	// hooks diff
	var diffHooksDir string
	diffCmd := &cobra.Command{
		Use:   "diff",
		Short: "Show unified diff between canonical embedded hooks and ~/.config/git/hooks (read-only)",
		RunE: func(cmd *cobra.Command, args []string) error {
			target := diffHooksDir
			if target == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				target = filepath.Join(home, ".config", "git", "hooks")
			}
			diffs, err := hooks.DiffGlobal(target)
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), diffs)
			}
			unchained, err := hooks.UnchainedHooks(target)
			if err != nil {
				return err
			}
			writeUnchainedHooks(cmd.ErrOrStderr(), unchained)
			if len(diffs) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%s matches canonical templates.\n", target)
				return nil
			}
			for _, d := range diffs {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\n", d.Diff)
			}
			return nil
		},
	}
	diffCmd.Flags().StringVar(&diffHooksDir, "hooks-dir", "", "Override global hooks directory (default ~/.config/git/hooks)")

	// hooks install-repo
	var hookTypes []string
	installRepoCmd := &cobra.Command{
		Use:   "install-repo [path]",
		Short: "Install per-repo pre-commit hooks into .git/hooks/ cleanly alongside global core.hooksPath",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := ""
			if len(args) == 1 {
				dir = args[0]
			}
			res, err := hooks.InstallRepo(cmd.Context(), nil, dir, hookTypes)
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), res)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Installed %s in %s\n%s\n", strings.Join(res.HookTypes, ", "), res.RepoPath, res.Output)
			return nil
		},
	}
	installRepoCmd.Flags().StringSliceVar(&hookTypes, "hook-type", []string{"pre-commit", "post-commit", "post-rewrite"}, "Hook types to install")

	// hooks fix-entire
	var fixEntireApply bool
	fixEntireCmd := &cobra.Command{
		Use:   "fix-entire [path...]",
		Short: "Turn off Entire checkpoint signing in local clones (dry-run by default)",
		Long: `Sets sign_checkpoint_commits=false in each Entire-enabled clone's untracked
.entire/settings.local.json. Signed checkpoint commits run gitsign, which hangs
waiting for a login under launchd. The checkpoint repository itself is left
alone, and so are clones without Entire. Paths are repos or directories of
repos (default: the current directory); a directory scan leaves out origins in
the config's hooks.skip_repos, and a repo named directly is always done. Run it after 'entire enable'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := args
			if len(paths) == 0 {
				paths = []string{"."}
			}
			res, err := hooks.FixEntireInRepos(cmd.Context(), nil, paths, gf.Config.Hooks.SkipRepos, fixEntireApply)
			if gf.JSON {
				if jerr := output.WriteJSON(cmd.OutOrStdout(), res); jerr != nil {
					return jerr
				}
				return err
			}
			w := cmd.OutOrStdout()
			fixed, checked := 0, 0
			for _, r := range res {
				if r.Skipped {
					fmt.Fprintf(w, "  [skip]    %s: in hooks.skip_repos\n", r.Path)
					continue
				}
				checked++
				switch {
				case r.Err != "":
					fmt.Fprintf(w, "  [error]   %s: %s\n", r.Path, r.Err)
				case r.Changed && fixEntireApply:
					fixed++
					fmt.Fprintf(w, "  [fixed]   %s: set sign_checkpoint_commits=false\n", r.Path)
				case r.Changed:
					fixed++
					fmt.Fprintf(w, "  [dry-run] %s: would set sign_checkpoint_commits=false\n", r.Path)
				case r.CheckpointRepo:
					fmt.Fprintf(w, "  [skip]    %s: checkpoint repo, may sign\n", r.Path)
				}
			}
			if fixed == 0 && err == nil {
				fmt.Fprintf(w, "nothing to fix (%d Entire clone(s) checked)\n", checked)
			} else if !fixEntireApply && fixed > 0 {
				fmt.Fprintln(w, "re-run with --apply to write")
			}
			return err
		},
	}
	fixEntireCmd.Flags().BoolVar(&fixEntireApply, "apply", false, "Write the change (default is a dry run)")

	// hooks install-global
	var (
		installHooksDir string
		printCmds       bool
		dryRun          bool
	)
	installGlobalCmd := &cobra.Command{
		Use:   "install-global",
		Short: "Install canonical hooks into ~/.config/git/hooks (interactive human TTY only)",
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if gf.JSON {
				out = cmd.ErrOrStderr()
			}
			res, err := hooks.InstallGlobal(hooks.InstallGlobalOptions{
				TargetDir:     installHooksDir,
				PrintCommands: printCmds,
				DryRun:        dryRun,
				In:            cmd.InOrStdin(),
				Out:           out,
			})
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), res)
			}
			if len(res.Written) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "Installed %d hook file(s) into %s.\n", len(res.Written), res.TargetDir)
			}
			unchained, err := hooks.UnchainedHooks(res.TargetDir)
			if err != nil {
				return err
			}
			writeUnchainedHooks(cmd.OutOrStdout(), unchained)
			return nil
		},
	}
	installGlobalCmd.Flags().StringVar(&installHooksDir, "hooks-dir", "", "Override target hooks directory (default ~/.config/git/hooks)")
	installGlobalCmd.Flags().BoolVar(&printCmds, "print-commands", false, "Print diff and human install instructions without writing")
	installGlobalCmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview changes without writing")

	hooksCmd.AddCommand(doctorCmd, diffCmd, installRepoCmd, fixEntireCmd, installGlobalCmd)
	return hooksCmd
}

// writeUnchainedHooks names the hooks Entire's wrappers cut off, and the fix.
func writeUnchainedHooks(w io.Writer, names []string) {
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(w, "Hooks that never run:   %s (Entire's wrapper doesn't call <hook>.pre-entire)\n", strings.Join(names, ", "))
	fmt.Fprintln(w, "  Fix: `repokeel hooks install-global`, then `entire configure --force --local` in a repo that already uses Entire.")
}

func nonEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// writeSpecGuardStatus prints one line per settings file with spec-guard
// hooks, then its problems.
func writeSpecGuardStatus(w io.Writer, statuses []specguard.SettingsStatus) {
	if len(statuses) == 0 {
		fmt.Fprintln(w, "spec-guard:        not configured in any Claude Code settings file checked")
		return
	}
	for _, sg := range statuses {
		where := "anywhere"
		if len(sg.Roots) > 0 {
			where = strings.Join(sg.Roots, ", ")
		}
		result := "self-test passed"
		if len(sg.Problems) > 0 {
			result = fmt.Sprintf("self-test found %d problem(s)", len(sg.Problems))
		}
		fmt.Fprintf(w, "spec-guard:        %s (guards %s): %s\n", sg.Path, where, result)
		for _, p := range sg.Problems {
			fmt.Fprintf(w, "  - %s\n", p)
		}
	}
}
