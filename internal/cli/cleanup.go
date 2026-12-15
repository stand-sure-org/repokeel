package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/workflow"
)

func newCleanupCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "cleanup [path]",
		Short: "Return to default branch, fast-forward from origin, prune remotes, and delete merged branches",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := ""
			if len(args) == 1 {
				dir = args[0]
			}
			res, err := workflow.Cleanup(cmd.Context(), nil, dir)
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), res)
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Cleaned %s (on %s, was %s)\n", res.RepoPath, res.DefaultBranch, res.PreviousBranch)
			if len(res.DeletedBranches) > 0 {
				fmt.Fprintf(w, "  Deleted merged branches: %s\n", strings.Join(res.DeletedBranches, ", "))
			} else {
				fmt.Fprintln(w, "  No merged local branches to delete.")
			}
			if len(res.SkippedBranches) > 0 {
				fmt.Fprintf(w, "  Skipped: %s\n", strings.Join(res.SkippedBranches, ", "))
			}
			return nil
		},
	}
}
