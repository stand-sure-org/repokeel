package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func newFixCmd(gf *GlobalFlags) *cobra.Command {
	var (
		org                    string
		apply                  bool
		settings               bool
		security               bool
		checks                 bool
		pruneRedundantRulesets bool
		callers                bool
		prSample               int
		checksFile             string
	)

	cmd := &cobra.Command{
		Use:   "fix <repo>",
		Short: "Preview or apply governance and security fixes for ONE repository (dry-run by default)",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return output.WithCode(output.ExitUsage, fmt.Errorf("fix requires exactly one repository name (bulk --all mutations are deliberately disallowed)"))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			resolvedOrg, err := requireOrg(org, gf.Config)
			if err != nil {
				return err
			}
			matcher, err := audit.LoadCheckMatcherFile(checksFile, gf.Config.Audit.StandardChecks...)
			if err != nil {
				return output.WithCode(output.ExitUsage, err)
			}

			// Default to the standard categories when none is explicitly selected.
			if !settings && !security && !checks && !pruneRedundantRulesets && !callers {
				settings, security, checks, callers = true, true, true, true
			}

			wp := gf.Config.Audit.WorkflowPolicy
			var policy *audit.WorkflowPolicy
			templates := map[string]audit.CallerTemplate{}
			if callers {
				policy, err = audit.NewWorkflowPolicy(nil, nil, nil, wp.RequiredReusableWorkflows)
				if err != nil {
					return output.WithCode(output.ExitUsage, err)
				}
				for ref, file := range wp.CallerTemplates {
					content, err := os.ReadFile(expandHome(file))
					if err != nil {
						return output.WithCode(output.ExitUsage, fmt.Errorf("audit.workflow_policy.caller_templates[%s]: %w", ref, err))
					}
					templates[ref] = audit.CallerTemplate{Content: content}
				}
			}

			auditor := audit.NewAuditor(ghclient.New(nil))
			plan, err := auditor.ApplyFix(cmd.Context(), audit.FixOptions{
				Options: audit.Options{
					Org:        resolvedOrg,
					PRSample:   prSample,
					Matcher:    matcher,
					Workflows:  policy,
					RepoChecks: repoCheckPolicies(gf.Config.Audit),
				},
				Apply:                  apply,
				Settings:               settings,
				Security:               security,
				Checks:                 checks,
				PruneRedundantRulesets: pruneRedundantRulesets,
				Callers:                callers && policy != nil,
				CallerTemplates:        templates,
			}, args[0])
			if err != nil {
				return err
			}

			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), plan)
			}

			mode := "DRY-RUN"
			if plan.Applied {
				mode = "APPLIED"
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "[%s] %s/%s\n", mode, plan.Org, plan.Repo)
			if !plan.HasChanges() {
				fmt.Fprintln(w, "  No changes needed.")
			} else {
				if len(plan.SettingsPatch) > 0 {
					keys := make([]string, 0, len(plan.SettingsPatch))
					for k := range plan.SettingsPatch {
						keys = append(keys, fmt.Sprintf("%s=%v", k, plan.SettingsPatch[k]))
					}
					sort.Strings(keys)
					fmt.Fprintf(w, "  Settings: %s\n", strings.Join(keys, ", "))
				}
				if !plan.SecurityPatch.Empty() {
					var sec []string
					if plan.SecurityPatch.SecretScanning {
						sec = append(sec, "secret_scanning=enabled")
					}
					if plan.SecurityPatch.PushProtection {
						sec = append(sec, "push_protection=enabled")
					}
					if plan.SecurityPatch.DependabotAlerts {
						sec = append(sec, "dependabot_alerts=enabled")
					}
					if plan.SecurityPatch.DependabotSecurityUpdates {
						sec = append(sec, "dependabot_security_updates=enabled")
					}
					fmt.Fprintf(w, "  Security: %s\n", strings.Join(sec, ", "))
				}
				if len(plan.ChecksToAdd) > 0 {
					names := make([]string, 0, len(plan.ChecksToAdd))
					for _, c := range plan.ChecksToAdd {
						names = append(names, c.Name)
					}
					fmt.Fprintf(w, "  Add required checks: %s\n", strings.Join(names, ", "))
				}
				if len(plan.ChecksToRemove) > 0 {
					fmt.Fprintf(w, "  Remove missing checks: %s\n", strings.Join(plan.ChecksToRemove, ", "))
				}
				if len(plan.RulesetsToPrune) > 0 {
					rsNames := make([]string, 0, len(plan.RulesetsToPrune))
					for _, rs := range plan.RulesetsToPrune {
						rsNames = append(rsNames, fmt.Sprintf("%s (#%d)", rs.Name, rs.ID))
					}
					fmt.Fprintf(w, "  Prune redundant rulesets: %s\n", strings.Join(rsNames, ", "))
				}
				for _, c := range plan.CallersToAdd {
					fmt.Fprintf(w, "  Add caller by PR: %s (branch %s) for %s\n", c.Path, c.Branch, c.Ref)
				}
				for _, u := range plan.CallerPRs {
					fmt.Fprintf(w, "  Opened: %s\n", u)
				}
				if !apply && plan.NeedsAdmin {
					fmt.Fprintf(w, "\nApplying these changes needs repository admin, which the account gh is using doesn't have.\n")
				} else if !apply {
					fmt.Fprintf(w, "\nRe-run with --apply to execute these changes.\n")
				}
			}
			for _, s := range plan.Skipped {
				fmt.Fprintf(w, "  Skipped: %s\n", s)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&org, "org", "", "GitHub organization (overrides REPOKEEL_ORG and config.yaml)")
	cmd.Flags().BoolVar(&apply, "apply", false, "Apply planned changes (default is dry-run)")
	cmd.Flags().BoolVar(&settings, "settings", false, "Remediate standard repo settings only")
	cmd.Flags().BoolVar(&security, "security", false, "Remediate GitHub security controls only")
	cmd.Flags().BoolVar(&checks, "checks", false, "Remediate required status checks only")
	cmd.Flags().BoolVar(&pruneRedundantRulesets, "prune-redundant-rulesets", false, "Delete baseline-only repository rulesets already covered by org rulesets")
	cmd.Flags().BoolVar(&callers, "callers", false, "Open a PR adding each missing required reusable workflow caller (audit.workflow_policy)")
	cmd.Flags().IntVar(&prSample, "pr-sample", 5, "Number of recent merged PRs to sample")
	cmd.Flags().StringVar(&checksFile, "checks-file", "", "Optional custom standard-checks regex file")
	return cmd
}

// expandHome replaces a leading ~/ with the user's home directory.
func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}
