package ghclient

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
)

// RulesetSummary represents an item from /rulesets listing endpoints.
type RulesetSummary struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Target     string `json:"target"`
	SourceType string `json:"source_type"`
}

// BypassActor mirrors a GitHub ruleset bypass_actors element.
type BypassActor struct {
	ActorID    int    `json:"actor_id"`
	ActorType  string `json:"actor_type"`
	BypassMode string `json:"bypass_mode"`
}

// RulesetRule represents one rule inside a GitHub ruleset.
type RulesetRule struct {
	Type       string          `json:"type"`
	Parameters json.RawMessage `json:"parameters,omitempty"`
}

// RequiredStatusChecksParams decodes parameters for type == "required_status_checks".
type RequiredStatusChecksParams struct {
	StrictRequiredStatusChecksPolicy bool                  `json:"strict_required_status_checks_policy"`
	RequiredStatusChecks             []RequiredStatusCheck `json:"required_status_checks"`
}

// RequiredStatusCheck represents a single required check entry in a ruleset.
type RequiredStatusCheck struct {
	Context       string `json:"context"`
	IntegrationID *int   `json:"integration_id,omitempty"`
}

// RulesetDetail represents full details of an org or repo ruleset.
type RulesetDetail struct {
	ID           int             `json:"id"`
	Name         string          `json:"name"`
	Target       string          `json:"target"`
	Enforcement  string          `json:"enforcement"`
	SourceType   string          `json:"source_type"`
	BypassActors []BypassActor   `json:"bypass_actors"`
	Conditions   json.RawMessage `json:"conditions,omitempty"`
	Rules        []RulesetRule   `json:"rules"`
}

// ListOrgRulesets lists all rulesets defined on org.
func (c *Client) ListOrgRulesets(ctx context.Context, org string) ([]RulesetSummary, error) {
	if err := ValidateIdent("org", org); err != nil {
		return nil, err
	}
	var out []RulesetSummary
	err := c.apiJSON(ctx, "GET", fmt.Sprintf("orgs/%s/rulesets", org), nil, &out)
	return out, err
}

// GetOrgRuleset fetches full details for an org ruleset.
func (c *Client) GetOrgRuleset(ctx context.Context, org string, id int) (RulesetDetail, error) {
	if err := ValidateIdent("org", org); err != nil {
		return RulesetDetail{}, err
	}
	var out RulesetDetail
	err := c.apiJSON(ctx, "GET", fmt.Sprintf("orgs/%s/rulesets/%d", org, id), nil, &out)
	return out, err
}

// ListRepoRulesets lists rulesets attached to a repository (filtered by caller for SourceType == "Repository").
func (c *Client) ListRepoRulesets(ctx context.Context, org, repo string) ([]RulesetSummary, error) {
	if err := ValidateIdent("org", org); err != nil {
		return nil, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return nil, err
	}
	var out []RulesetSummary
	err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/rulesets", org, repo), nil, &out)
	return out, err
}

// GetRepoRuleset fetches full details for a repo ruleset.
func (c *Client) GetRepoRuleset(ctx context.Context, org, repo string, id int) (RulesetDetail, error) {
	if err := ValidateIdent("org", org); err != nil {
		return RulesetDetail{}, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return RulesetDetail{}, err
	}
	var out RulesetDetail
	err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/rulesets/%d", org, repo, id), nil, &out)
	return out, err
}

// CreateRepoRuleset creates a new repository branch ruleset.
func (c *Client) CreateRepoRuleset(ctx context.Context, org, repo string, payload map[string]any) error {
	if err := ValidateIdent("org", org); err != nil {
		return err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return err
	}
	return c.apiJSON(ctx, "POST", fmt.Sprintf("repos/%s/%s/rulesets", org, repo), payload, nil)
}

// UpdateRepoRuleset updates an existing repository ruleset.
func (c *Client) UpdateRepoRuleset(ctx context.Context, org, repo string, id int, payload map[string]any) error {
	if err := ValidateIdent("org", org); err != nil {
		return err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return err
	}
	return c.apiJSON(ctx, "PUT", fmt.Sprintf("repos/%s/%s/rulesets/%d", org, repo, id), payload, nil)
}

// DeleteRepoRuleset deletes a repository ruleset by ID.
func (c *Client) DeleteRepoRuleset(ctx context.Context, org, repo string, id int) error {
	if err := ValidateIdent("org", org); err != nil {
		return err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return err
	}
	return c.apiJSON(ctx, "DELETE", fmt.Sprintf("repos/%s/%s/rulesets/%d", org, repo, id), nil, nil)
}

// PullRequestSummary holds minimal fields from GET /repos/{org}/{repo}/pulls.
type PullRequestSummary struct {
	Number   int     `json:"number"`
	MergedAt *string `json:"merged_at"`
	Head     struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// ListMergedPRSHAs returns the head commit SHAs of the last `sample` merged PRs.
func (c *Client) ListMergedPRSHAs(ctx context.Context, org, repo string, sample int) ([]string, error) {
	if err := ValidateIdent("org", org); err != nil {
		return nil, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return nil, err
	}
	if sample <= 0 {
		sample = 5
	}
	perPage := sample * 4
	if perPage < 20 {
		perPage = 20
	}
	if perPage > 100 {
		perPage = 100
	}
	var prs []PullRequestSummary
	if err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/pulls?state=closed&sort=updated&direction=desc&per_page=%d", org, repo, perPage), nil, &prs); err != nil {
		return nil, err
	}
	var shas []string
	for _, pr := range prs {
		if pr.MergedAt != nil && *pr.MergedAt != "" && pr.Head.SHA != "" {
			shas = append(shas, pr.Head.SHA)
			if len(shas) >= sample {
				break
			}
		}
	}
	return shas, nil
}

// CheckRun represents one check run on a commit.
type CheckRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	App        struct {
		ID   int    `json:"id"`
		Slug string `json:"slug"`
	} `json:"app"`
}

type checkRunsResp struct {
	CheckRuns []CheckRun `json:"check_runs"`
}

// ListCommitCheckRuns lists check runs for a commit SHA.
func (c *Client) ListCommitCheckRuns(ctx context.Context, org, repo, sha string) ([]CheckRun, error) {
	if err := ValidateIdent("org", org); err != nil {
		return nil, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return nil, err
	}
	if err := ValidateSHA(sha); err != nil {
		return nil, err
	}
	var resp checkRunsResp
	if err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/commits/%s/check-runs?per_page=100", org, repo, sha), nil, &resp); err != nil {
		return nil, err
	}
	return resp.CheckRuns, nil
}

// ExtractRequiredChecks returns sorted unique check contexts from a ruleset's rules.
func ExtractRequiredChecks(rs RulesetDetail) []string {
	seen := make(map[string]bool)
	for _, rule := range rs.Rules {
		if rule.Type != "required_status_checks" || len(rule.Parameters) == 0 {
			continue
		}
		var params RequiredStatusChecksParams
		if err := json.Unmarshal(rule.Parameters, &params); err != nil {
			continue
		}
		for _, chk := range params.RequiredStatusChecks {
			if chk.Context != "" {
				seen[chk.Context] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
