package audit

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// ControlState represents the state of a GitHub security control.
type ControlState string

const (
	StateEnabled     ControlState = "enabled"
	StateDisabled    ControlState = "disabled"
	StateEnforced    ControlState = "enforced"
	StateUnavailable ControlState = "unavailable"
)

// SettingDrift captures expected vs actual value for a boolean repo setting.
type SettingDrift struct {
	Want bool `json:"want"`
	Have bool `json:"have"`
}

// SecurityPosture holds server-side GitHub security control states.
type SecurityPosture struct {
	CodeSecurityConfig        string       `json:"code_security_config,omitempty"`
	CodeSecurityStatus        string       `json:"code_security_status"`
	SecretScanning            ControlState `json:"secret_scanning"`
	PushProtection            ControlState `json:"push_protection"`
	DependabotAlerts          ControlState `json:"dependabot_alerts"`
	DependabotSecurityUpdates ControlState `json:"dependabot_security_updates"`
	DelegatedAlertDismissal   bool         `json:"delegated_alert_dismissal"`
}

// HasDrift reports whether any fixable security control is disabled.
func (s SecurityPosture) HasDrift() bool {
	return s.SecretScanning == StateDisabled ||
		s.PushProtection == StateDisabled ||
		s.DependabotAlerts == StateDisabled ||
		s.DependabotSecurityUpdates == StateDisabled
}

// RulesetRef identifies a repository ruleset by ID and name.
type RulesetRef struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// RepoAuditReport holds the complete governance + security audit for one repo.
type RepoAuditReport struct {
	Org               string                  `json:"org"`
	Repo              string                  `json:"repo"`
	DefaultBranch     string                  `json:"default_branch"`
	Visibility        string                  `json:"visibility"`
	Archived          bool                    `json:"archived"`
	SettingsDrift     map[string]SettingDrift `json:"settings_drift,omitempty"`
	Security          SecurityPosture         `json:"security"`
	RulesetStatus     string                  `json:"ruleset_status"`
	RedundantRulesets []RulesetRef            `json:"redundant_rulesets,omitempty"`
	RequiredChecks    []string                `json:"required_checks,omitempty"`
	ObservedChecks    []CheckRunRef           `json:"observed_checks,omitempty"`
	NoCIObserved      bool                    `json:"no_ci_observed"`
	MissingChecks     []string                `json:"missing_checks,omitempty"`
	UnrequiredChecks  []string                `json:"unrequired_checks,omitempty"`
	// DeclaredNotRequired lists checks the repo's audit.repos entry requires that no
	// active ruleset requires. It is drift even when no CI was observed.
	DeclaredNotRequired []string `json:"declared_not_required,omitempty"`
	// DeclaredNotObserved lists declared checks absent from the sampled merged PRs.
	// It is not drift by itself: a new workflow has not reached the sample yet.
	DeclaredNotObserved []string          `json:"declared_not_observed,omitempty"`
	WorkflowFindings    []WorkflowFinding `json:"workflow_findings,omitempty"`
	WorkflowScanError   string            `json:"workflow_scan_error,omitempty"`
	// Admin says whether the signed-in account administers the repo; nil when unknown.
	Admin    *bool  `json:"admin,omitempty"`
	HasDrift bool   `json:"has_drift"`
	Error    string `json:"error,omitempty"`
}

// Options configures an audit run.
type Options struct {
	Org             string
	PRSample        int
	IncludeArchived bool
	Concurrency     int
	Matcher         *CheckMatcher
	// Workflows enables the workflow policy check; nil skips it without any API calls.
	Workflows *WorkflowPolicy
	// SkipRepos names repositories (case-insensitive) left out of an org-wide audit.
	// A repository named explicitly is audited anyway.
	SkipRepos []string
	// RepoChecks holds per-repo check policy, keyed by repository name (case-insensitive).
	RepoChecks map[string]RepoCheckPolicy
}

// RepoCheckPolicy adds to the org-wide standard checks for one repository.
// Names are exact check-run contexts, not regexes.
type RepoCheckPolicy struct {
	// Required checks must be required on the default branch and are never proposed for removal.
	Required []string
	// Ignored checks are never proposed for requiring. A check already required stays required.
	Ignored []string
}

// repoCheckPolicy returns the policy for repo, matching names case-insensitively.
func (o Options) repoCheckPolicy(repo string) RepoCheckPolicy {
	for name, p := range o.RepoChecks {
		if strings.EqualFold(name, repo) {
			return p
		}
	}
	return RepoCheckPolicy{}
}

// Auditor orchestrates GitHub governance and security audits.
type Auditor struct {
	GH *ghclient.Client
	// orgRulesets caches organization ruleset details, which every repo would re-read.
	orgRulesets sync.Map
}

// rulesetsUnknown is the RulesetStatus when the rulesets could not all be read.
const rulesetsUnknown = "unknown"

// NewAuditor creates an Auditor backed by gh.
func NewAuditor(gh *ghclient.Client) *Auditor {
	return &Auditor{GH: gh}
}

// orgRuleTypes returns the rule types that active organization branch rulesets apply to
// repo. It reads them through the repository, because listing them on the organization
// takes an organization owner.
func (a *Auditor) orgRuleTypes(ctx context.Context, org, repo string, summaries []ghclient.RulesetSummary) (map[string]bool, error) {
	types := make(map[string]bool)
	for _, s := range summaries {
		if s.SourceType != "Organization" || s.Target != "branch" {
			continue
		}
		key := fmt.Sprintf("%s/%d", strings.ToLower(org), s.ID)
		var detail ghclient.RulesetDetail
		if cached, ok := a.orgRulesets.Load(key); ok {
			detail = cached.(ghclient.RulesetDetail)
		} else {
			var err error
			if detail, err = a.GH.GetRepoRuleset(ctx, org, repo, s.ID); err != nil {
				return nil, err
			}
			a.orgRulesets.Store(key, detail)
		}
		if detail.Enforcement != "active" {
			continue
		}
		for _, r := range detail.Rules {
			types[r.Type] = true
		}
	}
	return types, nil
}

// AuditRepos audits specific named repositories, or all non-archived repos in opts.Org when repos is empty.
func (a *Auditor) AuditRepos(ctx context.Context, opts Options, repos []string) ([]RepoAuditReport, error) {
	if strings.TrimSpace(opts.Org) == "" {
		return nil, fmt.Errorf("organization is required (pass --org, set REPOKEEL_ORG, or set org in ~/.config/repokeel/config.yaml)")
	}
	if opts.PRSample <= 0 {
		opts.PRSample = 5
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 6
	}
	if opts.Matcher == nil {
		m, err := CompileCheckMatcher(DefaultStandardCheckPatterns)
		if err != nil {
			return nil, err
		}
		opts.Matcher = m
	}

	var targets []ghclient.Repo
	if len(repos) == 0 {
		all, err := a.GH.ListOrgRepos(ctx, opts.Org)
		if err != nil {
			return nil, err
		}
		skip := make(map[string]bool, len(opts.SkipRepos))
		for _, name := range opts.SkipRepos {
			skip[strings.ToLower(strings.TrimSpace(name))] = true
		}
		for _, r := range all {
			if r.Archived && !opts.IncludeArchived {
				continue
			}
			if skip[strings.ToLower(r.Name)] {
				continue
			}
			// GET /orgs/{org}/repos omits allow_auto_merge, allow_update_branch,
			// and delete_branch_on_merge. Clear DefaultBranch so auditOne fetches
			// the complete GET /repos/{org}/{repo} representation concurrently.
			targets = append(targets, ghclient.Repo{Name: r.Name, Archived: r.Archived})
		}
	} else {
		for _, name := range repos {
			targets = append(targets, ghclient.Repo{Name: name})
		}
	}

	sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })

	reports := make([]RepoAuditReport, len(targets))
	sem := make(chan struct{}, opts.Concurrency)
	var wg sync.WaitGroup

	for i, target := range targets {
		wg.Add(1)
		go func(idx int, repo ghclient.Repo) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				reports[idx] = RepoAuditReport{
					Org:      opts.Org,
					Repo:     repo.Name,
					HasDrift: true,
					Error:    ctx.Err().Error(),
				}
				return
			}
			defer func() { <-sem }()
			reports[idx] = a.auditOne(ctx, opts, repo)
		}(i, target)
	}
	wg.Wait()
	return reports, nil
}

// AuditRepo audits a single named repository.
func (a *Auditor) AuditRepo(ctx context.Context, opts Options, repoName string) (RepoAuditReport, error) {
	if strings.TrimSpace(opts.Org) == "" {
		return RepoAuditReport{}, fmt.Errorf("organization is required (pass --org, set REPOKEEL_ORG, or set org in ~/.config/repokeel/config.yaml)")
	}
	if opts.PRSample <= 0 {
		opts.PRSample = 5
	}
	if opts.Matcher == nil {
		m, err := CompileCheckMatcher(DefaultStandardCheckPatterns)
		if err != nil {
			return RepoAuditReport{}, err
		}
		opts.Matcher = m
	}
	repo, err := a.GH.GetRepo(ctx, opts.Org, repoName)
	if err != nil {
		return RepoAuditReport{}, err
	}
	return a.auditOne(ctx, opts, repo), nil
}

func (a *Auditor) auditOne(ctx context.Context, opts Options, repo ghclient.Repo) RepoAuditReport {
	rep := RepoAuditReport{
		Org:           opts.Org,
		Repo:          repo.Name,
		DefaultBranch: repo.DefaultBranch,
		Visibility:    repo.Visibility,
		Archived:      repo.Archived,
	}
	// If GetRepo failed earlier (default_branch empty), re-fetch to surface the exact error.
	if repo.DefaultBranch == "" {
		fetched, err := a.GH.GetRepo(ctx, opts.Org, repo.Name)
		if err != nil {
			rep.Error = err.Error()
			rep.HasDrift = true
			return rep
		}
		repo = fetched
		rep.DefaultBranch = repo.DefaultBranch
		rep.Visibility = repo.Visibility
		rep.Archived = repo.Archived
	}
	if rep.Visibility == "" {
		if repo.Private {
			rep.Visibility = "private"
		} else {
			rep.Visibility = "public"
		}
	}

	if repo.Permissions != nil {
		rep.Admin = &repo.Permissions.Admin
	}

	// 1. Standard repo settings drift
	rep.SettingsDrift = computeSettingsDrift(repo)

	// 2. Security posture
	rep.Security = a.auditSecurity(ctx, opts.Org, repo)

	// 3. Repo rulesets & required checks
	rulesetStatus, requiredChecks, redundant := a.auditRulesets(ctx, opts.Org, repo.Name)
	rep.RulesetStatus = rulesetStatus
	rep.RequiredChecks = requiredChecks
	rep.RedundantRulesets = redundant

	// 4. Observed checks on recent merged PRs
	observed := a.auditObservedChecks(ctx, opts.Org, repo.Name, opts.PRSample)
	rep.ObservedChecks = observed
	rep.NoCIObserved = len(observed) == 0
	rep.MissingChecks, rep.UnrequiredChecks = DiffChecks(requiredChecks, observed, opts.Matcher)
	applyRepoCheckPolicy(&rep, opts.repoCheckPolicy(repo.Name))

	// 5. Workflow policy. An incomplete scan counts as drift so it cannot pass as clean.
	if opts.Workflows != nil {
		findings, err := a.auditWorkflows(ctx, opts.Workflows, opts.Org, repo.Name)
		rep.WorkflowFindings = findings
		if err != nil {
			rep.WorkflowScanError = err.Error()
		}
	}

	rep.HasDrift = len(rep.SettingsDrift) > 0 ||
		rep.Security.HasDrift() ||
		len(rep.MissingChecks) > 0 ||
		len(rep.UnrequiredChecks) > 0 ||
		len(rep.DeclaredNotRequired) > 0 ||
		len(rep.WorkflowFindings) > 0 ||
		rep.WorkflowScanError != "" ||
		rep.RulesetStatus == rulesetsUnknown ||
		strings.HasPrefix(rep.RulesetStatus, "baseline-only")

	return rep
}

func computeSettingsDrift(repo ghclient.Repo) map[string]SettingDrift {
	drift := make(map[string]SettingDrift)
	checks := map[string]bool{
		"delete_branch_on_merge":      repo.DeleteBranchOnMerge,
		"allow_auto_merge":            repo.AllowAutoMerge,
		"allow_update_branch":         repo.AllowUpdateBranch,
		"web_commit_signoff_required": repo.WebCommitSignoffRequired,
	}
	for k, have := range checks {
		if !have {
			drift[k] = SettingDrift{Want: true, Have: false}
		}
	}
	if len(drift) == 0 {
		return nil
	}
	return drift
}

func (a *Auditor) auditSecurity(ctx context.Context, org string, repo ghclient.Repo) SecurityPosture {
	p := SecurityPosture{
		CodeSecurityStatus:        "none",
		SecretScanning:            StateUnavailable,
		PushProtection:            StateUnavailable,
		DependabotAlerts:          StateUnavailable,
		DependabotSecurityUpdates: StateUnavailable,
	}

	if sa := repo.SecurityAndAnalysis; sa != nil {
		if sa.SecretScanning != nil {
			p.SecretScanning = parseFeatureState(sa.SecretScanning.Status)
		}
		if sa.SecretScanningPushProtection != nil {
			p.PushProtection = parseFeatureState(sa.SecretScanningPushProtection.Status)
		}
		if sa.DependabotSecurityUpdates != nil {
			p.DependabotSecurityUpdates = parseFeatureState(sa.DependabotSecurityUpdates.Status)
		}
	}

	if alerts, err := a.GH.GetVulnerabilityAlerts(ctx, org, repo.Name); err == nil {
		p.DependabotAlerts = ControlState(alerts)
	}

	if cfg, err := a.GH.GetCodeSecurityConfig(ctx, org, repo.Name); err == nil && cfg != nil {
		p.CodeSecurityStatus = cfg.Status
		if cfg.Configuration != nil {
			p.CodeSecurityConfig = cfg.Configuration.Name
			p.DelegatedAlertDismissal = cfg.Configuration.CodeScanningDelegatedDismissal
			if cfg.Status == "enforced" {
				if cfg.Configuration.SecretScanning == "enabled" && p.SecretScanning == StateEnabled {
					p.SecretScanning = StateEnforced
				}
				if cfg.Configuration.SecretScanningPushProtection == "enabled" && p.PushProtection == StateEnabled {
					p.PushProtection = StateEnforced
				}
				if cfg.Configuration.DependabotAlerts == "enabled" && p.DependabotAlerts == StateEnabled {
					p.DependabotAlerts = StateEnforced
				}
				if cfg.Configuration.DependabotSecurityUpdates == "enabled" && p.DependabotSecurityUpdates == StateEnabled {
					p.DependabotSecurityUpdates = StateEnforced
				}
			}
		}
	}

	return p
}

func parseFeatureState(raw string) ControlState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "enabled":
		return StateEnabled
	case "disabled":
		return StateDisabled
	default:
		return StateUnavailable
	}
}

func (a *Auditor) auditRulesets(ctx context.Context, org, repo string) (string, []string, []RulesetRef) {
	summaries, err := a.GH.ListRepoRulesets(ctx, org, repo)
	if err != nil {
		return rulesetsUnknown, nil, nil
	}
	var repoBranchIDs []int
	for _, s := range summaries {
		if s.SourceType == "Repository" && s.Target == "branch" {
			repoBranchIDs = append(repoBranchIDs, s.ID)
		}
	}
	if len(repoBranchIDs) == 0 {
		return "org-only", nil, nil
	}
	orgTypes, err := a.orgRuleTypes(ctx, org, repo, summaries)
	if err != nil {
		return rulesetsUnknown, nil, nil
	}

	reqSet := make(map[string]bool)
	extraRuleTypes := make(map[string]bool)
	hasReqChecksRule := false
	var redundant []RulesetRef

	for _, id := range repoBranchIDs {
		detail, err := a.GH.GetRepoRuleset(ctx, org, repo, id)
		if err != nil {
			return rulesetsUnknown, nil, nil
		}
		thisHasReqChecks := false
		thisHasExtra := false
		for _, rule := range detail.Rules {
			if rule.Type == "required_status_checks" {
				hasReqChecksRule = true
				thisHasReqChecks = true
			} else if !orgTypes[rule.Type] {
				extraRuleTypes[rule.Type] = true
				thisHasExtra = true
			}
		}
		if !thisHasReqChecks && !thisHasExtra {
			redundant = append(redundant, RulesetRef{ID: detail.ID, Name: detail.Name})
		}
		// Only an active ruleset enforces its checks; "evaluate" and "disabled" do not.
		if detail.Enforcement != "active" {
			continue
		}
		for _, chk := range ghclient.ExtractRequiredChecks(detail) {
			reqSet[chk] = true
		}
	}

	reqChecks := make([]string, 0, len(reqSet))
	for k := range reqSet {
		reqChecks = append(reqChecks, k)
	}
	sort.Strings(reqChecks)

	switch {
	case len(extraRuleTypes) > 0:
		extras := make([]string, 0, len(extraRuleTypes))
		for k := range extraRuleTypes {
			extras = append(extras, k)
		}
		sort.Strings(extras)
		return fmt.Sprintf("custom (%s)", strings.Join(extras, ", ")), reqChecks, redundant
	case hasReqChecksRule:
		return "required-checks", reqChecks, redundant
	default:
		return "baseline-only (redundant)", reqChecks, redundant
	}
}

func (a *Auditor) auditObservedChecks(ctx context.Context, org, repo string, sample int) []CheckRunRef {
	shas, err := a.GH.ListMergedPRSHAs(ctx, org, repo, sample)
	if err != nil || len(shas) == 0 {
		return nil
	}
	byName := make(map[string]CheckRunRef)
	for _, sha := range shas {
		runs, err := a.GH.ListCommitCheckRuns(ctx, org, repo, sha)
		if err != nil {
			continue
		}
		for _, run := range runs {
			if run.Name == "" {
				continue
			}
			if _, exists := byName[run.Name]; !exists {
				byName[run.Name] = CheckRunRef{Name: run.Name, AppID: run.App.ID}
			}
		}
	}
	out := make([]CheckRunRef, 0, len(byName))
	for _, ref := range byName {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// applyRepoCheckPolicy folds one repo's declared and ignored checks into rep.
// Declared checks are never stale (MissingChecks) and are reported apart from the
// matcher's UnrequiredChecks; ignored checks are only dropped from UnrequiredChecks.
func applyRepoCheckPolicy(rep *RepoAuditReport, p RepoCheckPolicy) {
	if len(p.Required) == 0 && len(p.Ignored) == 0 {
		return
	}
	declared := make(map[string]bool, len(p.Required))
	for _, c := range p.Required {
		declared[c] = true
	}
	ignored := make(map[string]bool, len(p.Ignored))
	for _, c := range p.Ignored {
		ignored[c] = true
	}
	required := make(map[string]bool, len(rep.RequiredChecks))
	for _, c := range rep.RequiredChecks {
		required[c] = true
	}
	observed := make(map[string]bool, len(rep.ObservedChecks))
	for _, o := range rep.ObservedChecks {
		observed[o.Name] = true
	}

	rep.MissingChecks = slices.DeleteFunc(rep.MissingChecks, func(c string) bool { return declared[c] })
	rep.UnrequiredChecks = slices.DeleteFunc(rep.UnrequiredChecks, func(c string) bool { return declared[c] || ignored[c] })
	if len(rep.MissingChecks) == 0 {
		rep.MissingChecks = nil
	}
	if len(rep.UnrequiredChecks) == 0 {
		rep.UnrequiredChecks = nil
	}
	for c := range declared {
		if !required[c] {
			rep.DeclaredNotRequired = append(rep.DeclaredNotRequired, c)
		}
		if !observed[c] {
			rep.DeclaredNotObserved = append(rep.DeclaredNotObserved, c)
		}
	}
	sort.Strings(rep.DeclaredNotRequired)
	sort.Strings(rep.DeclaredNotObserved)
}
