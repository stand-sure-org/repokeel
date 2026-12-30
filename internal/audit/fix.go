package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// SecurityPatch lists individual security controls to enable.
type SecurityPatch struct {
	SecretScanning            bool `json:"secret_scanning,omitempty"`
	PushProtection            bool `json:"push_protection,omitempty"`
	DependabotAlerts          bool `json:"dependabot_alerts,omitempty"`
	DependabotSecurityUpdates bool `json:"dependabot_security_updates,omitempty"`
}

// Empty reports whether no security remediation actions are planned.
func (s SecurityPatch) Empty() bool {
	return !s.SecretScanning && !s.PushProtection && !s.DependabotAlerts && !s.DependabotSecurityUpdates
}

// GovernancePlan describes planned (or applied) changes for a single repository.
type GovernancePlan struct {
	Org             string          `json:"org"`
	Repo            string          `json:"repo"`
	Applied         bool            `json:"applied"`
	SettingsPatch   map[string]bool `json:"settings_patch,omitempty"`
	SecurityPatch   SecurityPatch   `json:"security_patch,omitempty"`
	ChecksToAdd     []CheckRunRef   `json:"checks_to_add,omitempty"`
	ChecksToRemove  []string        `json:"checks_to_remove,omitempty"`
	RulesetsToPrune []RulesetRef    `json:"rulesets_to_prune,omitempty"`
	CallersToAdd    []CallerAdd     `json:"callers_to_add,omitempty"`
	CallerPRs       []string        `json:"caller_prs,omitempty"`
	Skipped         []string        `json:"skipped,omitempty"`
	// NeedsAdmin is set when the plan changes something only a repository admin can,
	// and the signed-in account is not one.
	NeedsAdmin bool `json:"needs_admin,omitempty"`
}

// changesSettings reports whether any planned change needs repository admin.
// Adding a workflow caller does not: it only opens a pull request.
func (p GovernancePlan) changesSettings() bool {
	return len(p.SettingsPatch) > 0 ||
		!p.SecurityPatch.Empty() ||
		len(p.ChecksToAdd) > 0 ||
		len(p.ChecksToRemove) > 0 ||
		len(p.RulesetsToPrune) > 0
}

// HasChanges reports whether any remediation action is planned.
func (p GovernancePlan) HasChanges() bool {
	return p.changesSettings() || len(p.CallersToAdd) > 0
}

// FixOptions controls which remediation categories run and whether writes execute.
type FixOptions struct {
	Options
	Apply                  bool
	Settings               bool
	Security               bool
	Checks                 bool
	PruneRedundantRulesets bool
	// Callers opens a pull request adding a caller for each missing required reusable
	// workflow that has a template in CallerTemplates (keyed by workflow ref).
	Callers         bool
	CallerTemplates map[string]CallerTemplate
}

// PlanFix builds a dry-run GovernancePlan (zero mutating calls).
func (a *Auditor) PlanFix(ctx context.Context, opts FixOptions, repoName string) (GovernancePlan, RepoAuditReport, error) {
	rep, err := a.AuditRepo(ctx, opts.Options, repoName)
	if err != nil {
		return GovernancePlan{}, RepoAuditReport{}, err
	}

	plan := GovernancePlan{
		Org:  rep.Org,
		Repo: rep.Repo,
	}

	if opts.Settings && len(rep.SettingsDrift) > 0 {
		plan.SettingsPatch = make(map[string]bool, len(rep.SettingsDrift))
		for k, d := range rep.SettingsDrift {
			plan.SettingsPatch[k] = d.Want
		}
	}

	if opts.Security {
		if rep.Security.SecretScanning == StateDisabled {
			plan.SecurityPatch.SecretScanning = true
		} else if rep.Security.SecretScanning == StateEnforced {
			plan.Skipped = append(plan.Skipped, "secret_scanning: org-enforced")
		}
		if rep.Security.PushProtection == StateDisabled {
			plan.SecurityPatch.PushProtection = true
		} else if rep.Security.PushProtection == StateEnforced {
			plan.Skipped = append(plan.Skipped, "push_protection: org-enforced")
		}
		if rep.Security.DependabotAlerts == StateDisabled {
			plan.SecurityPatch.DependabotAlerts = true
		} else if rep.Security.DependabotAlerts == StateEnforced {
			plan.Skipped = append(plan.Skipped, "dependabot_alerts: org-enforced")
		}
		if rep.Security.DependabotSecurityUpdates == StateDisabled {
			plan.SecurityPatch.DependabotSecurityUpdates = true
		} else if rep.Security.DependabotSecurityUpdates == StateEnforced {
			plan.Skipped = append(plan.Skipped, "dependabot_security_updates: org-enforced")
		}
	}

	if opts.Checks && rep.RulesetStatus == rulesetsUnknown {
		plan.Skipped = append(plan.Skipped, "required_checks: the rulesets could not be read")
	} else if opts.Checks {
		obsByName := make(map[string]CheckRunRef, len(rep.ObservedChecks))
		for _, o := range rep.ObservedChecks {
			obsByName[o.Name] = o
		}
		if rep.NoCIObserved {
			plan.Skipped = append(plan.Skipped, "required_checks: no CI observed on recent merged PRs")
		} else {
			for _, name := range rep.UnrequiredChecks {
				if ref, ok := obsByName[name]; ok {
					plan.ChecksToAdd = append(plan.ChecksToAdd, ref)
				}
			}
			plan.ChecksToRemove = append(plan.ChecksToRemove, rep.MissingChecks...)
		}
		// Declared checks: require the ones seen on recent PRs. One never seen would
		// block every pull request, so it is left for a human to require.
		for _, name := range rep.DeclaredNotRequired {
			ref, ok := obsByName[name]
			if !ok {
				plan.Skipped = append(plan.Skipped, fmt.Sprintf(
					"required_checks: declared check %q not seen on recent merged PRs; requiring it would block every PR", name))
				continue
			}
			if !slices.Contains(plan.ChecksToAdd, ref) {
				plan.ChecksToAdd = append(plan.ChecksToAdd, ref)
			}
		}
	}

	if opts.PruneRedundantRulesets && len(rep.RedundantRulesets) > 0 {
		plan.RulesetsToPrune = append(plan.RulesetsToPrune, rep.RedundantRulesets...)
	}

	if opts.Callers {
		if err := a.planCallers(ctx, opts, rep, &plan); err != nil {
			return GovernancePlan{}, RepoAuditReport{}, err
		}
	}

	plan.NeedsAdmin = plan.changesSettings() && rep.Admin != nil && !*rep.Admin
	return plan, rep, nil
}

// ApplyFix executes a GovernancePlan when opts.Apply is true; otherwise returns the dry-run plan untouched.
func (a *Auditor) ApplyFix(ctx context.Context, opts FixOptions, repoName string) (GovernancePlan, error) {
	plan, rep, err := a.PlanFix(ctx, opts, repoName)
	if err != nil {
		return GovernancePlan{}, err
	}
	if !opts.Apply || !plan.HasChanges() {
		return plan, nil
	}

	if plan.NeedsAdmin {
		return plan, fmt.Errorf("%s/%s: these changes need repository admin, which the account gh is using doesn't have; nothing was changed (--callers alone doesn't need admin)", plan.Org, plan.Repo)
	}

	// 1. Apply standard repo settings + security_and_analysis PATCH
	patch := make(map[string]any)
	for k, v := range plan.SettingsPatch {
		patch[k] = v
	}
	secAnalysis := make(map[string]any)
	if plan.SecurityPatch.SecretScanning {
		secAnalysis["secret_scanning"] = map[string]string{"status": "enabled"}
	}
	if plan.SecurityPatch.PushProtection {
		secAnalysis["secret_scanning_push_protection"] = map[string]string{"status": "enabled"}
	}
	if plan.SecurityPatch.DependabotSecurityUpdates {
		secAnalysis["dependabot_security_updates"] = map[string]string{"status": "enabled"}
	}
	if len(secAnalysis) > 0 {
		patch["security_and_analysis"] = secAnalysis
	}
	if len(patch) > 0 {
		if err := a.GH.PatchRepo(ctx, plan.Org, plan.Repo, patch); err != nil {
			return plan, fmt.Errorf("patch repo %s/%s: %w", plan.Org, plan.Repo, err)
		}
	}

	// 2. Enable Dependabot alerts / automated security fixes endpoints if needed
	if plan.SecurityPatch.DependabotAlerts {
		if err := a.GH.EnableVulnerabilityAlerts(ctx, plan.Org, plan.Repo); err != nil {
			return plan, fmt.Errorf("enable vulnerability alerts: %w", err)
		}
	}
	if plan.SecurityPatch.DependabotSecurityUpdates {
		// Best-effort secondary endpoint for orgs where PATCH security_and_analysis doesn't flip automated fixes
		_ = a.GH.EnableAutomatedSecurityFixes(ctx, plan.Org, plan.Repo)
	}

	// 3. Reconcile required status checks ruleset
	if len(plan.ChecksToAdd) > 0 || len(plan.ChecksToRemove) > 0 {
		if err := a.applyRequiredChecks(ctx, plan, rep); err != nil {
			return plan, err
		}
	}

	// 4. Prune redundant baseline-only repository rulesets if requested
	for _, rs := range plan.RulesetsToPrune {
		if err := a.GH.DeleteRepoRuleset(ctx, plan.Org, plan.Repo, rs.ID); err != nil {
			return plan, fmt.Errorf("delete redundant ruleset %d (%s): %w", rs.ID, rs.Name, err)
		}
	}

	// 5. Open a pull request per missing required workflow caller
	if err := a.applyCallers(ctx, opts, rep, &plan); err != nil {
		return plan, err
	}

	plan.Applied = true
	return plan, nil
}

func (a *Auditor) applyRequiredChecks(ctx context.Context, plan GovernancePlan, rep RepoAuditReport) error {
	obsByName := make(map[string]CheckRunRef, len(rep.ObservedChecks))
	for _, o := range rep.ObservedChecks {
		obsByName[o.Name] = o
	}
	removeSet := make(map[string]bool, len(plan.ChecksToRemove))
	for _, r := range plan.ChecksToRemove {
		removeSet[r] = true
	}

	// Load the repo's active branch rulesets first: they hold the integration ids of
	// required checks that were not observed, and the ruleset to update.
	summaries, err := a.GH.ListRepoRulesets(ctx, plan.Org, plan.Repo)
	if err != nil {
		return err
	}
	var active []ghclient.RulesetDetail
	existingIDs := make(map[string]int)
	for _, s := range summaries {
		if s.SourceType != "Repository" || s.Target != "branch" {
			continue
		}
		detail, err := a.GH.GetRepoRuleset(ctx, plan.Org, plan.Repo, s.ID)
		if err != nil {
			return fmt.Errorf("read ruleset %d (%s): %w", s.ID, s.Name, err)
		}
		if detail.Enforcement != "active" {
			continue
		}
		active = append(active, detail)
		for _, rule := range detail.Rules {
			if rule.Type != "required_status_checks" || len(rule.Parameters) == 0 {
				continue
			}
			var params ghclient.RequiredStatusChecksParams
			if err := json.Unmarshal(rule.Parameters, &params); err != nil {
				continue
			}
			for _, c := range params.RequiredStatusChecks {
				if c.IntegrationID != nil {
					existingIDs[c.Context] = *c.IntegrationID
				}
			}
		}
	}

	desired := make(map[string]CheckRunRef)
	for _, existing := range rep.RequiredChecks {
		if removeSet[existing] {
			continue
		}
		if ref, ok := obsByName[existing]; ok {
			desired[existing] = ref
		} else {
			desired[existing] = CheckRunRef{Name: existing, AppID: existingIDs[existing]}
		}
	}
	for _, add := range plan.ChecksToAdd {
		desired[add.Name] = add
	}

	names := make([]string, 0, len(desired))
	for k := range desired {
		names = append(names, k)
	}
	sort.Strings(names)

	reqChecks := make([]ghclient.RequiredStatusCheck, 0, len(names))
	for _, name := range names {
		ref := desired[name]
		item := ghclient.RequiredStatusCheck{Context: ref.Name}
		if ref.AppID > 0 {
			id := ref.AppID
			item.IntegrationID = &id
		}
		reqChecks = append(reqChecks, item)
	}

	// Update the first active repo branch ruleset containing required_status_checks, if any.
	for _, detail := range active {
		for i, rule := range detail.Rules {
			if rule.Type == "required_status_checks" {
				// Preserve existing strict_required_status_checks_policy instead of resetting to false.
				var existingParams ghclient.RequiredStatusChecksParams
				if len(rule.Parameters) > 0 {
					_ = json.Unmarshal(rule.Parameters, &existingParams)
				}
				if detail.BypassActors == nil {
					return fmt.Errorf("ruleset %d (%s): GitHub didn't show who may bypass it, so updating it could remove them; not changed", detail.ID, detail.Name)
				}
				existingParams.RequiredStatusChecks = reqChecks
				rawParams, err := json.Marshal(existingParams)
				if err != nil {
					return err
				}
				detail.Rules[i].Parameters = rawParams
				payload := map[string]any{
					"name":          detail.Name,
					"target":        detail.Target,
					"enforcement":   detail.Enforcement,
					"bypass_actors": detail.BypassActors,
					"conditions":    detail.Conditions,
					"rules":         detail.Rules,
				}
				return a.GH.UpdateRepoRuleset(ctx, plan.Org, plan.Repo, detail.ID, payload)
			}
		}
	}

	// Otherwise create a new dedicated required-checks ruleset inheriting org bypass actors.
	bypass, err := a.orgBypassActors(ctx, plan.Org, summaries)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"name":          "required-checks",
		"target":        "branch",
		"enforcement":   "active",
		"bypass_actors": bypass,
		"conditions": map[string]any{
			"ref_name": map[string]any{
				"include": []string{"~DEFAULT_BRANCH"},
				"exclude": []string{},
			},
		},
		"rules": []map[string]any{
			{
				"type": "required_status_checks",
				"parameters": map[string]any{
					"strict_required_status_checks_policy": false,
					"required_status_checks":               reqChecks,
				},
			},
		},
	}
	return a.GH.CreateRepoRuleset(ctx, plan.Org, plan.Repo, payload)
}

// orgBypassActors returns who may bypass the organization branch rulesets in summaries.
// Failing to read them is an error: a ruleset created without them would lock those people out.
func (a *Auditor) orgBypassActors(ctx context.Context, org string, summaries []ghclient.RulesetSummary) ([]ghclient.BypassActor, error) {
	actors := []ghclient.BypassActor{}
	for _, s := range summaries {
		if s.SourceType != "Organization" || s.Target != "branch" {
			continue
		}
		detail, err := a.GH.GetOrgRuleset(ctx, org, s.ID)
		if err != nil {
			return nil, fmt.Errorf("read who may bypass organization ruleset %d (%s), which takes an organization owner: %w", s.ID, s.Name, err)
		}
		if detail.BypassActors == nil {
			return nil, fmt.Errorf("GitHub didn't show who may bypass organization ruleset %d (%s)", s.ID, s.Name)
		}
		for _, b := range detail.BypassActors {
			if !slices.Contains(actors, b) {
				actors = append(actors, b)
			}
		}
	}
	return actors, nil
}
