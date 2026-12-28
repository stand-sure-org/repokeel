package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/keycheck"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func newKeyCheckCmd(gf *GlobalFlags) *cobra.Command {
	return newKeyCheckCmdWith(gf, keycheck.Checker{})
}

func newKeyCheckCmdWith(gf *GlobalFlags, checker keycheck.Checker) *cobra.Command {
	var paid bool
	cmd := &cobra.Command{
		Use:   "keycheck [SECRET_NAME]",
		Short: "Say why an Anthropic API key does or doesn't work",
		Long: `Reads the key from fnox (run it where the right fnox.toml applies), then from the environment,
and tests it with free calls. SECRET_NAME defaults to ANTHROPIC_API_KEY. Only the key's last 4
characters are ever shown.

Exit codes: 0 works, 1 refused for another reason, 2 usage, 3 key missing, 4 key rejected,
5 usage limit, 7 no credit, 8 rate limited, 9 API unreachable or in trouble.`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return output.WithCode(output.ExitUsage, fmt.Errorf("pass one secret name"))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			name := "ANTHROPIC_API_KEY"
			if len(args) == 1 {
				name = args[0]
			}
			if err := keycheck.ValidateName(name); err != nil {
				return output.WithCode(output.ExitUsage, err)
			}
			res := checker.Check(cmd.Context(), name, paid)
			if gf.JSON {
				if err := output.WriteJSON(cmd.OutOrStdout(), res); err != nil {
					return err
				}
			} else {
				printKeyCheck(cmd.OutOrStdout(), res)
			}
			if code := res.Cause.ExitCode(); code != output.ExitOK {
				return output.WithCode(code, nil) // the result is already printed
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&paid, "paid", false, "Also send a real 1-token message (a tiny cost); free calls may miss an empty credit balance")
	return cmd
}

func printKeyCheck(w io.Writer, res keycheck.Result) {
	fmt.Fprintln(w, res.Text)
	ending := ""
	if res.KeyEnding != "" {
		ending = "ends in " + res.KeyEnding
	}
	for _, row := range [][2]string{
		{"secret", res.Secret},
		{"read from", res.Source},
		{"key", ending},
		{"workspace", res.Workspace},
		{"organization", res.Organization},
		{"API said", res.APIMessage},
		{"fnox said", res.FnoxMessage},
	} {
		if row[1] != "" {
			fmt.Fprintf(w, "  %-13s %s\n", row[0], row[1])
		}
	}
	if res.Cause == keycheck.CauseOK && !res.PaidTested {
		fmt.Fprintln(w, "  Only free calls were made; --paid also tests a real message.")
	}
}
