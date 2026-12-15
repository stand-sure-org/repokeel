package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/workflow"
)

func newBranchesCmd(gf *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "branches [path]",
		Short: "List local branches with age, ahead/behind counts, and merged status",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := ""
			if len(args) == 1 {
				dir = args[0]
			}
			branches, err := workflow.InspectBranches(cmd.Context(), nil, dir, time.Now())
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), branches)
			}
			rows := make([][]string, 0, len(branches))
			for _, b := range branches {
				name := b.Name
				if b.Current {
					name = "* " + name
				}
				rows = append(rows, []string{
					name,
					b.CommitDate,
					fmt.Sprintf("%dd", b.AgeDays),
					fmt.Sprintf("+%d/-%d", b.Ahead, b.Behind),
					fmt.Sprintf("%v", b.Merged),
				})
			}
			return output.WriteMarkdownTable(cmd.OutOrStdout(), []string{"Branch", "Last Commit", "Age", "Ahead/Behind", "Merged"}, rows)
		},
	}
}
