package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/config"
	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/repoinit"
)

func newInitCmd(gf *GlobalFlags) *cobra.Command {
	var (
		org                 string
		projectType         string
		visibility          string
		description         string
		reusableWorkflow    string
		speckit             bool
		speckitIntegration  string
		speckitExtensionURL string
		here                bool
		force               bool
		apply               bool
		skipRemote          bool
	)

	cmd := &cobra.Command{
		Use:   "init [name]",
		Short: "Bootstrap a repository with CI, security verification, and local hooks (dry-run by default)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			resolvedOrg := config.ResolveOrg(org, gf.Config)
			if !skipRemote && resolvedOrg == "" {
				var err error
				resolvedOrg, err = requireOrg(org, gf.Config)
				if err != nil {
					return err
				}
			}
			wf := reusableWorkflow
			if wf == "" && gf.Config.Init.ReusableWorkflows != nil {
				wf = gf.Config.Init.ReusableWorkflows[projectType]
			}

			res, err := repoinit.Run(cmd.Context(), nil, repoinit.Spec{
				Org:                 resolvedOrg,
				Name:                name,
				Visibility:          visibility,
				ProjectType:         projectType,
				Description:         description,
				ReusableWorkflow:    wf,
				EnableSpecKit:       speckit,
				SpecKitIntegration:  speckitIntegration,
				SpecKitExtensionURL: speckitExtensionURL,
				Here:                here,
				Force:               force,
				Apply:               apply,
				SkipRemote:          skipRemote,
			})
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), res)
			}
			w := cmd.OutOrStdout()
			mode := "DRY-RUN"
			if res.Applied {
				mode = "APPLIED"
			}
			target := res.Spec.Name
			if res.Spec.Org != "" {
				target = res.Spec.Org + "/" + res.Spec.Name
			}
			fmt.Fprintf(w, "[%s] init %s (%s, %s)\n", mode, target, res.Spec.ProjectType, res.Spec.Visibility)
			if !res.Applied {
				for _, step := range res.PlannedSteps {
					fmt.Fprintf(w, "  - %s\n", step)
				}
				fmt.Fprintln(w, "\nRe-run with --apply to execute.")
				return nil
			}
			if res.SecurityConfig != "" {
				fmt.Fprintf(w, "  Security config: %s\n", res.SecurityConfig)
			}
			for _, f := range res.CreatedFiles {
				fmt.Fprintf(w, "  created: %s\n", f)
			}
			for _, f := range res.SkippedFiles {
				fmt.Fprintf(w, "  kept existing: %s\n", f)
			}
			for _, warn := range res.Warnings {
				fmt.Fprintf(w, "  warning: %s\n", warn)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&org, "org", "", "GitHub organization (overrides REPOKEEL_ORG and config.yaml)")
	cmd.Flags().StringVar(&projectType, "type", "generic", "Project type: go, python, node, dotnet, generic")
	cmd.Flags().StringVar(&visibility, "visibility", "private", "Repository visibility: private, public, or internal")
	cmd.Flags().StringVar(&description, "description", "", "Repository description")
	cmd.Flags().StringVar(&reusableWorkflow, "reusable-workflow", "", "Optional reusable GitHub Actions workflow ref (owner/repo/.github/workflows/file.yml@sha)")
	cmd.Flags().BoolVar(&speckit, "speckit", false, "Initialize Spec Kit via `specify init`")
	cmd.Flags().StringVar(&speckitIntegration, "speckit-integration", "claude", "Spec Kit agent integration name")
	cmd.Flags().StringVar(&speckitExtensionURL, "speckit-extension-url", "", "Optional Spec Kit extension archive URL")
	cmd.Flags().BoolVar(&here, "here", false, "Initialize in current working directory")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing scaffold files")
	cmd.Flags().BoolVar(&apply, "apply", false, "Execute initialization steps (default is dry-run)")
	cmd.Flags().BoolVar(&skipRemote, "skip-remote", false, "Skip GitHub remote creation (local scaffold only)")
	return cmd
}
