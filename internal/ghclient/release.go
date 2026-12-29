package ghclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// Tag is a Git tag and the commit it points at.
type Tag struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

// Commit is a commit as GitHub's REST API returns it.
type Commit struct {
	SHA    string `json:"sha"`
	Commit struct {
		Message string `json:"message"`
	} `json:"commit"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
}

// Comparison is what GitHub's compare endpoint says about base...head.
type Comparison struct {
	Status       string   `json:"status"` // ahead, behind, identical or diverged
	TotalCommits int      `json:"total_commits"`
	Commits      []Commit `json:"commits"`
	Files        []struct {
		Filename string `json:"filename"`
	} `json:"files"`
}

// PullRequest is a pull request associated with a commit.
type PullRequest struct {
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	MergedAt string `json:"merged_at"`
	User     struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// Review is one submitted pull request review.
type Review struct {
	State    string `json:"state"`
	CommitID string `json:"commit_id"`
	User     struct {
		Login string `json:"login"`
	} `json:"user"`
}

// CheckResult is one check on a commit.
type CheckResult struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// WorkflowRun is one GitHub Actions workflow run.
type WorkflowRun struct {
	Name       string `json:"name"`
	Event      string `json:"event"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

func repoPath(org, repo string) (string, error) {
	if err := ValidateIdent("org", org); err != nil {
		return "", err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return "", err
	}
	return fmt.Sprintf("repos/%s/%s", org, repo), nil
}

// pages fetches every page of a list. pick takes the list out of one page.
func pages[P, T any](ctx context.Context, c *Client, endpoint string, pick func(P) []T) ([]T, error) {
	var raw []json.RawMessage
	if err := c.apiJSON(ctx, "GET", endpoint, nil, &raw, "--paginate", "--slurp"); err != nil {
		return nil, err
	}
	var out []T
	for _, r := range raw {
		var p P
		if err := json.Unmarshal(r, &p); err != nil {
			return nil, fmt.Errorf("decode %s: %w", endpoint, err)
		}
		out = append(out, pick(p)...)
	}
	return out, nil
}

func same[T any](p []T) []T { return p }

// ListTags returns every tag in the repository.
func (c *Client) ListTags(ctx context.Context, org, repo string) ([]Tag, error) {
	p, err := repoPath(org, repo)
	if err != nil {
		return nil, err
	}
	return pages(ctx, c, p+"/tags?per_page=100", same[Tag])
}

// ResolveCommit returns the commit a branch, tag or SHA names.
func (c *Client) ResolveCommit(ctx context.Context, org, repo, ref string) (Commit, error) {
	var out Commit
	p, err := repoPath(org, repo)
	if err != nil {
		return out, err
	}
	err = c.apiJSON(ctx, "GET", p+"/commits/"+url.PathEscape(ref), nil, &out)
	return out, err
}

// CompareAll compares two commits and returns every commit between them. GitHub lists
// at most 300 files, so a result with 300 may be incomplete.
func (c *Client) CompareAll(ctx context.Context, org, repo, base, head string) (Comparison, error) {
	var out Comparison
	p, err := repoPath(org, repo)
	if err != nil {
		return out, err
	}
	for _, sha := range []string{base, head} {
		if err := ValidateSHA(sha); err != nil {
			return out, err
		}
	}
	got, err := pages(ctx, c, fmt.Sprintf("%s/compare/%s...%s?per_page=100", p, base, head),
		func(p Comparison) []Comparison { return []Comparison{p} })
	if err != nil {
		return out, err
	}
	for i, page := range got {
		if i == 0 {
			out = page // only the first page lists files
			continue
		}
		out.Commits = append(out.Commits, page.Commits...)
	}
	return out, nil
}

// CommitPulls returns the pull requests that contain a commit.
func (c *Client) CommitPulls(ctx context.Context, org, repo, sha string) ([]PullRequest, error) {
	p, err := repoPath(org, repo)
	if err != nil {
		return nil, err
	}
	return pages(ctx, c, fmt.Sprintf("%s/commits/%s/pulls?per_page=100", p, sha), same[PullRequest])
}

// PullReviews returns a pull request's reviews, oldest first.
func (c *Client) PullReviews(ctx context.Context, org, repo string, number int) ([]Review, error) {
	p, err := repoPath(org, repo)
	if err != nil {
		return nil, err
	}
	return pages(ctx, c, fmt.Sprintf("%s/pulls/%d/reviews?per_page=100", p, number), same[Review])
}

// CommitChecks returns a commit's latest check runs and commit statuses.
func (c *Client) CommitChecks(ctx context.Context, org, repo, sha string) ([]CheckResult, error) {
	p, err := repoPath(org, repo)
	if err != nil {
		return nil, err
	}
	type runs struct {
		CheckRuns []CheckResult `json:"check_runs"`
	}
	out, err := pages(ctx, c, fmt.Sprintf("%s/commits/%s/check-runs?per_page=100", p, sha),
		func(r runs) []CheckResult { return r.CheckRuns })
	if err != nil {
		return nil, err
	}
	type combined struct {
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
		} `json:"statuses"`
	}
	statuses, err := pages(ctx, c, fmt.Sprintf("%s/commits/%s/status?per_page=100", p, sha),
		func(s combined) []CheckResult {
			var list []CheckResult
			for _, st := range s.Statuses {
				run := CheckResult{Name: st.Context, Status: "completed", Conclusion: st.State}
				if st.State == "pending" {
					run = CheckResult{Name: st.Context, Status: "pending"}
				}
				list = append(list, run)
			}
			return list
		})
	return append(out, statuses...), err
}

// CommitWorkflowRuns returns the workflow runs for a commit.
func (c *Client) CommitWorkflowRuns(ctx context.Context, org, repo, sha string) ([]WorkflowRun, error) {
	p, err := repoPath(org, repo)
	if err != nil {
		return nil, err
	}
	type list struct {
		WorkflowRuns []WorkflowRun `json:"workflow_runs"`
	}
	return pages(ctx, c, fmt.Sprintf("%s/actions/runs?head_sha=%s&per_page=100", p, sha),
		func(l list) []WorkflowRun { return l.WorkflowRuns })
}

// FileAt returns a file's text at a commit.
func (c *Client) FileAt(ctx context.Context, org, repo, path, sha string) (string, error) {
	p, err := repoPath(org, repo)
	if err != nil {
		return "", err
	}
	var out struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := c.apiJSON(ctx, "GET", fmt.Sprintf("%s/contents/%s?ref=%s", p, escapePath(path), sha), nil, &out); err != nil {
		return "", err
	}
	if out.Encoding != "base64" {
		return "", fmt.Errorf("%s is too large to read through the API", path)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
	return string(raw), err
}
