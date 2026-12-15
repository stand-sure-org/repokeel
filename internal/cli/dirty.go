package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/workflow"
)

func newDirtyCmd(gf *GlobalFlags) *cobra.Command {
	var (
		maxDepth       int
		concurrency    int
		all            bool
		includeIgnored bool
	)

	cmd := &cobra.Command{
		Use:   "dirty [root...]",
		Short: "Scan directories concurrently for repos with uncommitted changes, stashes, unpushed commits, or detached HEAD",
		RunE: func(cmd *cobra.Command, args []string) error {
			results, err := workflow.ScanDirty(cmd.Context(), nil, args, workflow.DirtyOptions{
				MaxDepth:       maxDepth,
				Concurrency:    concurrency,
				All:            all,
				IncludeIgnored: includeIgnored,
			})
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), results)
			}
			if len(results) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "All scanned repositories are clean.")
				return nil
			}
			rows := make([][]string, 0, len(results))
			for _, r := range results {
				if r.Error != "" {
					rows = append(rows, []string{r.Path, "ERROR", "ERROR: " + r.Error, "-"})
					continue
				}
				branch := r.Branch
				if r.Detached {
					branch = "HEAD (detached)"
				}
				wt := fmt.Sprintf("S:%d M:%d U:%d", r.StagedCount, r.ModifiedCount, r.UntrackedCount)
				if r.StashCount > 0 {
					wt += fmt.Sprintf(" Stash:%d", r.StashCount)
				}
				rows = append(rows, []string{
					r.Path,
					branch,
					wt,
					fmt.Sprintf("+%d/-%d", r.Ahead, r.Behind),
				})
			}
			return output.WriteMarkdownTable(cmd.OutOrStdout(), []string{"Repo", "Branch", "Working Tree", "Upstream"}, rows)
		},
	}

	cmd.Flags().IntVar(&maxDepth, "depth", 2, "Maximum directory traversal depth")
	cmd.Flags().IntVar(&concurrency, "concurrency", 8, "Maximum parallel git status inspections")
	cmd.Flags().BoolVar(&all, "all", false, "Include clean repositories in output")
	cmd.Flags().BoolVar(&includeIgnored, "include-ignored", false, "Include repositories marked with `git config --local repokeel.ignore true`")
	return cmd
}
