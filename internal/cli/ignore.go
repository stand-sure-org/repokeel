package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/workflow"
)

func newIgnoreCmd(gf *GlobalFlags) *cobra.Command {
	var unset bool

	cmd := &cobra.Command{
		Use:   "ignore [path...]",
		Short: "Mark local repositories ignored by `dirty` (sets `git config --local repokeel.ignore true`)",
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, err := workflow.SetIgnore(cmd.Context(), nil, args, unset)
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), entries)
			}
			for _, e := range entries {
				if e.Ignored {
					fmt.Fprintf(cmd.OutOrStdout(), "Ignored %s (repokeel.ignore=true)\n", e.Path)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "Unignored %s\n", e.Path)
				}
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&unset, "unset", false, "Clear repokeel.ignore (and legacy ignore keys) instead of setting it")
	return cmd
}
