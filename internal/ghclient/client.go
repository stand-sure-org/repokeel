package ghclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

// APIError captures an HTTP status error returned by `gh api`.
type APIError struct {
	StatusCode int
	Endpoint   string
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("gh api %s returned HTTP %d: %s", e.Endpoint, e.StatusCode, e.Message)
}

var httpCodeRE = regexp.MustCompile(`HTTP\s+(\d{3})`)

// Client invokes GitHub APIs via the authenticated `gh` CLI.
type Client struct {
	Runner execx.Runner
}

// New creates a GitHub client backed by r (defaults to OSRunner).
func New(r execx.Runner) *Client {
	if r == nil {
		r = execx.OSRunner{}
	}
	return &Client{Runner: r}
}

func (c *Client) apiJSON(ctx context.Context, method, endpoint string, body any, out any, extraArgs ...string) error {
	args := []string{"api"}
	if method != "" && method != "GET" {
		args = append(args, "-X", method)
	}
	args = append(args, "-H", "Accept: application/vnd.github+json")
	args = append(args, extraArgs...)

	var spec execx.Spec
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		args = append(args, "--input", "-")
		spec.Stdin = bytes.NewReader(raw)
	}
	args = append(args, "--", endpoint)

	res, err := c.Runner.Run(ctx, spec, "gh", args...)
	if err != nil {
		code := parseHTTPCode(res.Stderr)
		if code > 0 {
			return &APIError{
				StatusCode: code,
				Endpoint:   endpoint,
				Message:    strings.TrimSpace(res.Stderr),
			}
		}
		return fmt.Errorf("gh api %s: %w (%s)", endpoint, err, strings.TrimSpace(res.Stderr))
	}

	if out == nil || strings.TrimSpace(res.Stdout) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(res.Stdout), out); err != nil {
		return fmt.Errorf("decode gh api %s: %w", endpoint, err)
	}
	return nil
}

func parseHTTPCode(s string) int {
	m := httpCodeRE.FindStringSubmatch(s)
	if len(m) != 2 {
		return 0
	}
	code, _ := strconv.Atoi(m[1])
	return code
}

// IsStatus reports whether err is an APIError with the given HTTP status code.
func IsStatus(err error, code int) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == code
}

// Repo represents GitHub repository metadata returned by GET /repos/{org}/{repo}.
type Repo struct {
	Name                     string               `json:"name"`
	FullName                 string               `json:"full_name"`
	DefaultBranch            string               `json:"default_branch"`
	Visibility               string               `json:"visibility"`
	Private                  bool                 `json:"private"`
	Archived                 bool                 `json:"archived"`
	DeleteBranchOnMerge      bool                 `json:"delete_branch_on_merge"`
	AllowAutoMerge           bool                 `json:"allow_auto_merge"`
	AllowUpdateBranch        bool                 `json:"allow_update_branch"`
	WebCommitSignoffRequired bool                 `json:"web_commit_signoff_required"`
	SecurityAndAnalysis      *SecurityAndAnalysis `json:"security_and_analysis,omitempty"`
	// Permissions is what the signed-in account may do; nil when GitHub doesn't say.
	Permissions *RepoPermissions `json:"permissions,omitempty"`
}

// RepoPermissions mirrors the parts of GitHub's repo permissions block that repokeel uses.
type RepoPermissions struct {
	Admin bool `json:"admin"`
}

// SecurityAndAnalysis mirrors GitHub's repo security_and_analysis JSON block.
type SecurityAndAnalysis struct {
	SecretScanning               *FeatureStatus `json:"secret_scanning,omitempty"`
	SecretScanningPushProtection *FeatureStatus `json:"secret_scanning_push_protection,omitempty"`
	DependabotSecurityUpdates    *FeatureStatus `json:"dependabot_security_updates,omitempty"`
}

// FeatureStatus holds an "enabled" or "disabled" status field.
type FeatureStatus struct {
	Status string `json:"status"`
}

// GetRepo fetches repository metadata.
func (c *Client) GetRepo(ctx context.Context, org, repo string) (Repo, error) {
	if err := ValidateIdent("org", org); err != nil {
		return Repo{}, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return Repo{}, err
	}
	var out Repo
	err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s", org, repo), nil, &out)
	return out, err
}

// ListOrgRepos fetches all repositories in org (paginated via `--paginate --slurp`).
func (c *Client) ListOrgRepos(ctx context.Context, org string) ([]Repo, error) {
	if err := ValidateIdent("org", org); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.apiJSON(ctx, "GET", fmt.Sprintf("orgs/%s/repos?per_page=100", org), nil, &raw, "--paginate", "--slurp"); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var pages [][]Repo
	if err := json.Unmarshal(raw, &pages); err == nil {
		var out []Repo
		for _, p := range pages {
			out = append(out, p...)
		}
		return out, nil
	}
	var single []Repo
	if err := json.Unmarshal(raw, &single); err != nil {
		return nil, fmt.Errorf("decode org repos for %s: %w", org, err)
	}
	return single, nil
}

// PatchRepo sends a JSON PATCH to /repos/{org}/{repo}.
func (c *Client) PatchRepo(ctx context.Context, org, repo string, payload map[string]any) error {
	if err := ValidateIdent("org", org); err != nil {
		return err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return err
	}
	return c.apiJSON(ctx, "PATCH", fmt.Sprintf("repos/%s/%s", org, repo), payload, nil)
}

// CreateRepo runs `gh repo create` with explicit flags.
func (c *Client) CreateRepo(ctx context.Context, org, name, visibility, description string, addReadme bool) error {
	if err := ValidateIdent("org", org); err != nil {
		return err
	}
	if err := ValidateIdent("repo", name); err != nil {
		return err
	}
	args := []string{"repo", "create", fmt.Sprintf("%s/%s", org, name)}
	switch visibility {
	case "public":
		args = append(args, "--public")
	case "private", "":
		args = append(args, "--private")
	case "internal":
		args = append(args, "--internal")
	default:
		return fmt.Errorf("invalid visibility %q (want private, public, or internal)", visibility)
	}
	if description != "" {
		args = append(args, "--description", description)
	}
	if addReadme {
		args = append(args, "--add-readme")
	}
	res, err := c.Runner.Run(ctx, execx.Spec{}, "gh", args...)
	if err != nil {
		return fmt.Errorf("gh repo create: %w (%s)", err, strings.TrimSpace(res.Stderr))
	}
	return nil
}
