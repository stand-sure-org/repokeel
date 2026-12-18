package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/specguard"
)

// exitHookBlock is the exit code that makes Claude Code block the tool call.
const exitHookBlock = 2

// maxHookInput bounds the hook payload read from stdin.
const maxHookInput = 16 << 20

func newSpecGuardCmd(gf *GlobalFlags) *cobra.Command {
	var printSettings, selfTest bool
	var settingsPath, command string
	var roots []string
	cmd := &cobra.Command{
		Use:   "spec-guard",
		Short: "Claude Code hook that asks before an agent changes spec rules or claims unproven work",
		Long: `Reads one Claude Code PreToolUse payload for Write or Edit on stdin.

It asks the human before an edit that changes or removes constitution text or a
witness, or that marks work done in PLAN.md or tasks.md without recording a
command and its output. If it can't understand its input, it blocks the edit.

It doesn't see edits made through shell commands.`,
		Args: cobra.NoArgs,
		// Skip loading the repokeel config: a mistake there must not block edits.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case printSettings:
				if command == "" {
					exe, err := os.Executable()
					if err != nil {
						return err
					}
					command = exe
				}
				settings, err := specguard.RecommendedSettings(command, roots...)
				if err != nil {
					return output.WithCode(output.ExitUsage, err)
				}
				return output.WriteJSON(cmd.OutOrStdout(), settings)
			case selfTest:
				return runSpecGuardSelfTest(cmd, gf, settingsPath, roots)
			}
			return runSpecGuard(cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&printSettings, "print-settings", false, "Print the hook entries to add to a Claude Code settings file")
	cmd.Flags().StringVar(&command, "command", "", "Program path to use in --print-settings (default: this program)")
	cmd.Flags().StringArrayVar(&roots, "root", nil, "Only guard documents under this absolute directory (repeatable; default: everywhere)")
	cmd.Flags().BoolVar(&selfTest, "self-test", false, "Run the hooks configured in --settings against sample edits")
	cmd.Flags().StringVar(&settingsPath, "settings", filepath.Join(".claude", "settings.json"), "Claude Code settings file for --self-test")
	cmd.MarkFlagsMutuallyExclusive("print-settings", "self-test")
	return cmd
}

func runSpecGuard(in io.Reader, out io.Writer) error {
	block := func(err error) error {
		return output.WithCode(exitHookBlock, fmt.Errorf("spec-guard blocked this edit because it couldn't check it: %w", err))
	}
	payload, err := io.ReadAll(io.LimitReader(in, maxHookInput+1))
	if err != nil {
		return block(err)
	}
	if len(payload) > maxHookInput {
		return block(fmt.Errorf("hook input is larger than %d bytes", maxHookInput))
	}
	res, err := specguard.Evaluate(payload)
	if err != nil {
		return block(err)
	}
	b, err := res.HookOutput()
	if err != nil {
		return block(err)
	}
	if _, err := out.Write(b); err != nil {
		return block(err)
	}
	return nil
}

func runSpecGuardSelfTest(cmd *cobra.Command, gf *GlobalFlags, settingsPath string, roots []string) error {
	problems, err := specguard.SelfTest(cmd.Context(), settingsPath, specguard.ManagedSettingsPaths, roots)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if gf.JSON {
		if err := output.WriteJSON(w, map[string]any{"healthy": len(problems) == 0, "problems": problems}); err != nil {
			return err
		}
	} else if len(problems) == 0 {
		fmt.Fprintln(w, "spec-guard: the configured hooks caught every test edit")
	} else {
		for _, p := range problems {
			fmt.Fprintln(w, "- "+p)
		}
	}
	if len(problems) > 0 {
		return output.WithCode(output.ExitDriftOrFailed, fmt.Errorf("spec-guard self-test found %d problem(s)", len(problems)))
	}
	return nil
}
