package cli

import (
	"fmt"
	"runtime/debug"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/config"
	"github.com/stand-sure-org/repokeel/internal/output"
)

// Build-time variables injected via -ldflags.
var (
	Version = "dev"
	Commit  = "none"
)

// GlobalFlags holds persistent flags and loaded config shared across subcommands.
type GlobalFlags struct {
	JSON       bool
	ConfigPath string
	Config     config.Config
}

func resolvedVersion() string {
	ver, commit := Version, Commit
	if (ver == "" || ver == "dev") || (commit == "" || commit == "none") {
		if bi, ok := debug.ReadBuildInfo(); ok {
			if (ver == "" || ver == "dev") && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
				ver = bi.Main.Version
			}
			if commit == "" || commit == "none" {
				for _, s := range bi.Settings {
					if s.Key == "vcs.revision" && s.Value != "" {
						if len(s.Value) > 7 {
							commit = s.Value[:7]
						} else {
							commit = s.Value
						}
						break
					}
				}
			}
		}
	}
	return fmt.Sprintf("%s (%s)", ver, commit)
}

// NewRootCmd constructs the root `repokeel` Cobra command.
func NewRootCmd() *cobra.Command {
	flags := &GlobalFlags{}

	root := &cobra.Command{
		Use:           "repokeel",
		Short:         "GitHub governance, security posture, Git hooks, and daily workflow CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       resolvedVersion(),
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			explicit := cmd.Flags().Changed("config")
			cfg, err := config.Load(flags.ConfigPath, explicit)
			if err != nil {
				return output.WithCode(output.ExitUsage, err)
			}
			flags.Config = cfg
			return nil
		},
	}

	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return output.WithCode(output.ExitUsage, err)
	})

	root.PersistentFlags().BoolVar(&flags.JSON, "json", false, "Emit machine-readable JSON to stdout")
	root.PersistentFlags().StringVar(&flags.ConfigPath, "config", "", "Path to repokeel YAML config (default ~/.config/repokeel/config.yaml)")

	root.AddCommand(
		newAuditCmd(flags),
		newFixCmd(flags),
		newHooksCmd(flags),
		newInitCmd(flags),
		newCleanupCmd(flags),
		newBranchesCmd(flags),
		newDirtyCmd(flags),
		newIgnoreCmd(flags),
		newPRCmd(flags),
		newSpecGuardCmd(flags),
		newKeyCheckCmd(flags),
		newReleaseCmd(flags),
	)

	return root
}

func requireOrg(flagVal string, cfg config.Config) (string, error) {
	org := config.ResolveOrg(flagVal, cfg)
	if org == "" {
		return "", output.WithCode(output.ExitUsage, fmt.Errorf("organization is required (pass --org, set REPOKEEL_ORG, or set org in ~/.config/repokeel/config.yaml)"))
	}
	return org, nil
}
