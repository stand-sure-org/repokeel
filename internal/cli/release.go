package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/release"
)

func newReleaseCmd(gf *GlobalFlags) *cobra.Command { return newReleaseCmdWith(gf, nil) }

func newReleaseCmdWith(gf *GlobalFlags, runner execx.Runner) *cobra.Command {
	cmd := &cobra.Command{Use: "release", Short: "Prepare the decision to tag a release (read-only)"}
	var from, to, version string
	brief := &cobra.Command{
		Use:   "brief <owner/repo>",
		Short: "One page to read before tagging: what changed, what was checked, what is unknown",
		Long: `Reads GitHub and prints one page to read before you tag a release: merges without an
approval or with failed checks, critical files, upgrade notes, which checks passed on the exact
commit and which only on an earlier one, and what pull requests say was not tried.

It never creates a tag. What it can't find out it calls unknown, never a pass.
Critical paths can be set per repository in the config (release.repos."owner/repo".critical_paths).

Exit codes: 0 go or your call, 1 hold or the facts couldn't be read, 2 usage.`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return output.WithCode(output.ExitUsage, fmt.Errorf("pass one owner/repo"))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			org, repo, err := ghclient.ValidateOwnerRepo(args[0])
			if err != nil {
				return output.WithCode(output.ExitUsage, err)
			}
			b, err := release.Build(cmd.Context(), ghclient.New(runner), release.Options{
				Org: org, Repo: repo, From: from, To: to, Version: version,
				Critical:   gf.Config.Release.CriticalPaths(org + "/" + repo),
				TagCommand: gf.Config.Release.TagCommand,
			})
			if err != nil {
				return output.WithCode(output.ExitDriftOrFailed, err)
			}
			if gf.JSON {
				err = output.WriteJSON(cmd.OutOrStdout(), b)
			} else {
				err = b.WriteMarkdown(cmd.OutOrStdout())
			}
			if err != nil {
				return err
			}
			if b.Verdict == release.Hold {
				return output.WithCode(output.ExitDriftOrFailed, nil) // the page already says why
			}
			return nil
		},
	}
	brief.Flags().StringVar(&from, "from", "", "Previous release tag (default: the highest version tag)")
	brief.Flags().StringVar(&to, "to", "", "Commit, branch or tag to release (default: the default branch)")
	brief.Flags().StringVar(&version, "version", "", "Version to tag (default: suggested)")
	cmd.AddCommand(brief)
	return cmd
}
