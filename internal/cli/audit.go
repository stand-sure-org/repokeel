package cli

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/audit"
	"github.com/stand-sure-org/repokeel/internal/config"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func newAuditCmd(gf *GlobalFlags) *cobra.Command {
	var (
		org             string
		prSample        int
		includeArchived bool
		failOnDrift     bool
		checksFile      string
		concurrency     int
	)

	cmd := &cobra.Command{
		Use:   "audit [repo...]",
		Short: "Audit GitHub repo governance, security controls, rulesets, and required checks (read-only)",
		RunE: func(cmd *cobra.Command, args []string) error {
			resolvedOrg, err := requireOrg(org, gf.Config)
			if err != nil {
				return err
			}
			matcher, err := audit.LoadCheckMatcherFile(checksFile, gf.Config.Audit.StandardChecks...)
			if err != nil {
				return output.WithCode(output.ExitUsage, err)
			}

			wp := gf.Config.Audit.WorkflowPolicy
			policy, err := audit.NewWorkflowPolicy(wp.ReusableWorkflowOwners, wp.RestrictedActions, wp.ExemptRepos, wp.RequiredReusableWorkflows)
			if err != nil {
				return output.WithCode(output.ExitUsage, err)
			}

			auditor := audit.NewAuditor(ghclient.New(nil))
			reports, err := auditor.AuditRepos(cmd.Context(), audit.Options{
				Org:             resolvedOrg,
				PRSample:        prSample,
				IncludeArchived: includeArchived,
				Concurrency:     concurrency,
				Matcher:         matcher,
				Workflows:       policy,
				SkipRepos:       gf.Config.Audit.SkipRepos,
				RepoChecks:      repoCheckPolicies(gf.Config.Audit),
			}, args)
			if err != nil {
				return err
			}

			if gf.JSON {
				if err := output.WriteJSON(cmd.OutOrStdout(), reports); err != nil {
					return err
				}
			} else {
				rows := make([][]string, 0, len(reports))
				for _, r := range reports {
					if r.Error != "" {
						rows = append(rows, []string{r.Repo, "ERROR", "ERROR", "ERROR", "ERROR: " + r.Error})
						continue
					}
					row := []string{
						r.Repo,
						formatSettingsDrift(r.SettingsDrift),
						formatSecurityPosture(r.Security),
						r.RulesetStatus,
						formatChecksDrift(r),
					}
					if policy != nil {
						row = append(row, formatWorkflows(r))
					}
					rows = append(rows, row)
				}
				headers := []string{"Repo", "Settings", "Security", "Rulesets", "Checks"}
				if policy != nil {
					headers = append(headers, "Workflows")
				}
				if err := output.WriteMarkdownTable(cmd.OutOrStdout(), headers, rows); err != nil {
					return err
				}
			}

			if failOnDrift {
				for _, r := range reports {
					if r.HasDrift {
						return output.WithCode(output.ExitDriftOrFailed, fmt.Errorf("governance or security drift detected"))
					}
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&org, "org", "", "GitHub organization (overrides REPOKEEL_ORG and config.yaml)")
	cmd.Flags().IntVar(&prSample, "pr-sample", 5, "Number of recent merged PRs to sample for observed check runs")
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "Include archived repositories")
	cmd.Flags().BoolVar(&failOnDrift, "fail-on-drift", false, "Exit 1 if any repository has drift")
	cmd.Flags().StringVar(&checksFile, "checks-file", "", "Optional custom standard-checks regex file")
	cmd.Flags().IntVar(&concurrency, "concurrency", 6, "Maximum parallel GitHub repository audits")
	return cmd
}

func formatSettingsDrift(drift map[string]audit.SettingDrift) string {
	if len(drift) == 0 {
		return "ok"
	}
	keys := make([]string, 0, len(drift))
	for k := range drift {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return "drift: " + strings.Join(keys, ", ")
}

func formatSecurityPosture(s audit.SecurityPosture) string {
	var missing []string
	if s.SecretScanning == audit.StateDisabled {
		missing = append(missing, "secret_scanning")
	}
	if s.PushProtection == audit.StateDisabled {
		missing = append(missing, "push_protection")
	}
	if s.DependabotAlerts == audit.StateDisabled {
		missing = append(missing, "dependabot_alerts")
	}
	if s.DependabotSecurityUpdates == audit.StateDisabled {
		missing = append(missing, "dependabot_updates")
	}
	if len(missing) == 0 {
		if s.CodeSecurityConfig != "" {
			return fmt.Sprintf("ok (%s)", s.CodeSecurityConfig)
		}
		return "ok"
	}
	return "disabled: " + strings.Join(missing, ", ")
}

func formatWorkflows(r audit.RepoAuditReport) string {
	if r.WorkflowScanError != "" {
		return "SCAN FAILED: " + r.WorkflowScanError
	}
	if len(r.WorkflowFindings) == 0 {
		return "ok"
	}
	parts := make([]string, 0, len(r.WorkflowFindings))
	for _, f := range r.WorkflowFindings {
		name := path.Base(f.Path)
		switch f.Kind {
		case audit.FindingDirectAction:
			parts = append(parts, fmt.Sprintf("DIRECT ACTION: %s: %s", name, f.Uses))
		case audit.FindingReusableOwner:
			parts = append(parts, fmt.Sprintf("OWNER NOT ALLOWED: %s: %s", name, f.Uses))
		default:
			parts = append(parts, fmt.Sprintf("UNSCANNED: %s: %s", name, f.Detail))
		}
	}
	return strings.Join(parts, "; ")
}

func formatChecksDrift(r audit.RepoAuditReport) string {
	if r.Error != "" {
		return "ERROR: " + r.Error
	}
	var parts []string
	for _, d := range r.DeclaredNotRequired {
		parts = append(parts, "DECLARED NOT REQUIRED: "+d)
	}
	for _, d := range r.DeclaredNotObserved {
		parts = append(parts, "DECLARED NOT SEEN: "+d)
	}
	if r.NoCIObserved {
		return strings.Join(append(parts, "no CI observed"), "; ")
	}
	for _, m := range r.MissingChecks {
		parts = append(parts, "MISSING: "+m)
	}
	for _, u := range r.UnrequiredChecks {
		parts = append(parts, "UNREQUIRED: "+u)
	}
	if len(parts) == 0 {
		return "ok"
	}
	return strings.Join(parts, "; ")
}

// repoCheckPolicies converts audit.repos config into the auditor's per-repo policy.
// Both `audit` and `fix` use it so neither can miss the setting.
func repoCheckPolicies(cfg config.AuditConfig) map[string]audit.RepoCheckPolicy {
	if len(cfg.Repos) == 0 {
		return nil
	}
	out := make(map[string]audit.RepoCheckPolicy, len(cfg.Repos))
	for name, rc := range cfg.Repos {
		out[name] = audit.RepoCheckPolicy{Required: rc.RequiredChecks, Ignored: rc.IgnoredChecks}
	}
	return out
}
