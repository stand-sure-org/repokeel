package audit

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/stand-sure-org/repokeel/internal/ghclient"
	"github.com/stand-sure-org/repokeel/internal/workflow"
)

// WorkflowFindingKind classifies a workflow policy finding.
type WorkflowFindingKind string

const (
	// FindingDirectAction is a step that runs a restricted action directly.
	FindingDirectAction WorkflowFindingKind = "direct-action"
	// FindingReusableOwner is a job that calls a reusable workflow whose owner is not allowed.
	FindingReusableOwner WorkflowFindingKind = "reusable-owner"
	// FindingUnscanned is a workflow file that could not be checked.
	FindingUnscanned WorkflowFindingKind = "unscanned"
	// FindingMissingRequired is a required reusable workflow that no job in the repo calls.
	FindingMissingRequired WorkflowFindingKind = "missing-required"
)

// maxFindingRunes caps repo-controlled strings copied into a finding.
const maxFindingRunes = 200

// WorkflowFinding is one workflow policy violation, or a file that could not be checked.
type WorkflowFinding struct {
	Path   string              `json:"path"`
	Job    string              `json:"job,omitempty"`
	Step   int                 `json:"step,omitempty"` // 1-based; 0 for job-level findings
	Kind   WorkflowFindingKind `json:"kind"`
	Uses   string              `json:"uses,omitempty"`
	Detail string              `json:"detail,omitempty"`
}

// WorkflowPolicy restricts which actions and reusable workflows repos may reference.
type WorkflowPolicy struct {
	reusableOwners    map[string]bool
	restrictedActions map[string]bool
	exemptRepos       map[string]bool
	required          []requiredWorkflow
}

// requiredWorkflow is a reusable workflow every repo must call from some job.
type requiredWorkflow struct {
	ref       string // as configured, for findings
	ownerRepo string // lower-cased owner/repo
	path      string // lower-cased .github/workflows/<file>
}

// NewWorkflowPolicy builds a policy from config values, all compared case-insensitively:
//   - reusableOwners: owners whose reusable workflows may be called (empty disables this check)
//   - restrictedActions: "owner/repo" actions that steps must not run directly (empty disables this check)
//   - exemptRepos: "owner/repo" repos that may run restricted actions directly
//   - requiredReusable: "owner/repo/.github/workflows/<file>" reusable workflows that some
//     job in every repo must call (at any ref, from any workflow file)
//
// It returns nil when every check is disabled.
func NewWorkflowPolicy(reusableOwners, restrictedActions, exemptRepos, requiredReusable []string) (*WorkflowPolicy, error) {
	p := &WorkflowPolicy{
		reusableOwners:    make(map[string]bool),
		restrictedActions: make(map[string]bool),
		exemptRepos:       make(map[string]bool),
	}
	for _, o := range reusableOwners {
		if err := ghclient.ValidateIdent("org", o); err != nil {
			return nil, fmt.Errorf("audit.workflow_policy.reusable_workflow_owners: %w", err)
		}
		p.reusableOwners[strings.ToLower(o)] = true
	}
	for _, a := range restrictedActions {
		if _, _, err := ghclient.ValidateOwnerRepo(a); err != nil {
			return nil, fmt.Errorf("audit.workflow_policy.restricted_actions: %w", err)
		}
		p.restrictedActions[strings.ToLower(a)] = true
	}
	for _, r := range exemptRepos {
		if _, _, err := ghclient.ValidateOwnerRepo(r); err != nil {
			return nil, fmt.Errorf("audit.workflow_policy.exempt_repos: %w", err)
		}
		p.exemptRepos[strings.ToLower(r)] = true
	}
	for _, ref := range requiredReusable {
		rw, err := parseRequiredWorkflow(ref)
		if err != nil {
			return nil, fmt.Errorf("audit.workflow_policy.required_reusable_workflows: %w", err)
		}
		p.required = append(p.required, rw)
	}
	if len(p.reusableOwners) == 0 && len(p.restrictedActions) == 0 && len(p.required) == 0 {
		return nil, nil
	}
	return p, nil
}

func parseRequiredWorkflow(ref string) (requiredWorkflow, error) {
	if strings.Contains(ref, "@") {
		return requiredWorkflow{}, fmt.Errorf("%q: leave out the @ref; any ref satisfies it", ref)
	}
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) != 3 {
		return requiredWorkflow{}, fmt.Errorf("%q: want owner/repo/.github/workflows/<file>", ref)
	}
	if _, _, err := ghclient.ValidateOwnerRepo(parts[0] + "/" + parts[1]); err != nil {
		return requiredWorkflow{}, err
	}
	path := strings.ToLower(parts[2])
	file, ok := strings.CutPrefix(path, ".github/workflows/")
	if !ok || file == "" || strings.Contains(file, "/") || !(strings.HasSuffix(file, ".yml") || strings.HasSuffix(file, ".yaml")) {
		return requiredWorkflow{}, fmt.Errorf("%q: want owner/repo/.github/workflows/<file>.yml", ref)
	}
	return requiredWorkflow{ref: ref, ownerRepo: strings.ToLower(parts[0] + "/" + parts[1]), path: path}, nil
}

// calls reports whether a job's uses: value calls rw from repo org/repo.
func (rw requiredWorkflow) calls(org, repo, uses string) bool {
	target, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(uses)), "@")
	if local, ok := strings.CutPrefix(target, "./"); ok {
		return strings.ToLower(org+"/"+repo) == rw.ownerRepo && local == rw.path
	}
	return target == rw.ownerRepo+"/"+rw.path
}

// jobUses returns every job-level uses: value in a workflow file, or nil if it cannot be parsed.
func jobUses(text string) []string {
	var doc workflowDoc
	if yaml.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	var out []string
	for _, job := range doc.Jobs {
		if job.Uses != "" {
			out = append(out, job.Uses)
		}
	}
	return out
}

// workflowDoc holds the only parts of a workflow file the policy looks at.
type workflowDoc struct {
	Jobs map[string]struct {
		Uses  string `yaml:"uses"`
		Steps []struct {
			Uses string `yaml:"uses"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// CheckFile returns the policy findings for one workflow file in org/repo, ordered by
// job ID and step. Repo-controlled strings in findings are sanitized and length-capped.
func (p *WorkflowPolicy) CheckFile(org, repo string, file ghclient.WorkflowFile) []WorkflowFinding {
	path := cleanFindingText(file.Path)
	if file.Unreadable != "" {
		return []WorkflowFinding{{Path: path, Kind: FindingUnscanned, Detail: file.Unreadable}}
	}
	var doc workflowDoc
	if err := yaml.Unmarshal([]byte(file.Text), &doc); err != nil {
		// The parser error can quote file contents, so it is not repeated here.
		return []WorkflowFinding{{Path: path, Kind: FindingUnscanned, Detail: "invalid workflow YAML"}}
	}

	jobIDs := make([]string, 0, len(doc.Jobs))
	for id := range doc.Jobs {
		jobIDs = append(jobIDs, id)
	}
	sort.Strings(jobIDs)

	exempt := p.exemptRepos[strings.ToLower(org+"/"+repo)]
	var out []WorkflowFinding
	for _, id := range jobIDs {
		job := doc.Jobs[id]
		if p.isForeignReusable(job.Uses) {
			out = append(out, WorkflowFinding{
				Path: path, Job: cleanFindingText(id),
				Kind: FindingReusableOwner, Uses: cleanFindingText(job.Uses),
			})
		}
		if exempt {
			continue
		}
		for i, step := range job.Steps {
			if p.isRestrictedAction(step.Uses) {
				out = append(out, WorkflowFinding{
					Path: path, Job: cleanFindingText(id), Step: i + 1,
					Kind: FindingDirectAction, Uses: cleanFindingText(step.Uses),
				})
			}
		}
	}
	return out
}

func (p *WorkflowPolicy) isForeignReusable(uses string) bool {
	uses = strings.TrimSpace(uses)
	if len(p.reusableOwners) == 0 || uses == "" || strings.HasPrefix(uses, "./") {
		return false
	}
	owner, _, _ := strings.Cut(uses, "/")
	return !p.reusableOwners[strings.ToLower(owner)]
}

func (p *WorkflowPolicy) isRestrictedAction(uses string) bool {
	ref, _, _ := strings.Cut(strings.TrimSpace(uses), "@")
	// owner/repo[/subdirectory]
	parts := strings.SplitN(strings.ToLower(ref), "/", 3)
	return len(parts) >= 2 && p.restrictedActions[parts[0]+"/"+parts[1]]
}

func cleanFindingText(s string) string {
	s = strings.ReplaceAll(workflow.StripInvisibleAndControl(s), "\n", " ")
	if r := []rune(s); len(r) > maxFindingRunes {
		s = string(r[:maxFindingRunes])
	}
	return s
}

func (a *Auditor) auditWorkflows(ctx context.Context, policy *WorkflowPolicy, org, repo string) ([]WorkflowFinding, error) {
	files, err := a.GH.ListWorkflowFiles(ctx, org, repo)
	if err != nil {
		return nil, err
	}
	var out []WorkflowFinding
	var uses []string
	for _, f := range files {
		out = append(out, policy.CheckFile(org, repo, f)...)
		if f.Unreadable == "" {
			uses = append(uses, jobUses(f.Text)...)
		}
	}
	for _, rw := range policy.required {
		found := false
		for _, u := range uses {
			if rw.calls(org, repo, u) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, WorkflowFinding{Kind: FindingMissingRequired, Uses: cleanFindingText(rw.ref)})
		}
	}
	return out, nil
}
