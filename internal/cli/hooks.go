package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/hooks"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func newHooksCmd(gf *GlobalFlags) *cobra.Command {
	hooksCmd := &cobra.Command{
		Use:   "hooks",
		Short: "Inspect, diff, and install local and global Git hooks",
	}

	// hooks doctor
	var doctorHooksDir string
	doctorCmd := &cobra.Command{
		Use:   "doctor [path...]",
		Short: "Verify global ~/.config/git/hooks, gitleaks, global gitignore, and per-repo hook health",
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := hooks.RunDoctor(cmd.Context(), nil, hooks.DoctorOptions{
				GlobalHooksDir:         doctorHooksDir,
				ExtraGitignorePatterns: gf.Config.Hooks.ExtraGitignore,
				RepoPaths:              args,
			})
			if err != nil {
				return err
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
			return nil
		},
	}
	installGlobalCmd.Flags().StringVar(&installHooksDir, "hooks-dir", "", "Override target hooks directory (default ~/.config/git/hooks)")
	installGlobalCmd.Flags().BoolVar(&printCmds, "print-commands", false, "Print diff and human install instructions without writing")
	installGlobalCmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview changes without writing")

	hooksCmd.AddCommand(doctorCmd, diffCmd, installRepoCmd, installGlobalCmd)
	return hooksCmd
}

func nonEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
