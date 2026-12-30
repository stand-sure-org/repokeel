package ghclient

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

// OpenPullURLs returns the URLs of open pull requests whose head is org:branch.
func (c *Client) OpenPullURLs(ctx context.Context, org, repo, branch string) ([]string, error) {
	var prs []struct {
		HTMLURL string `json:"html_url"`
	}
	endpoint := fmt.Sprintf("repos/%s/%s/pulls?state=open&head=%s:%s", org, repo, org, branch)
	if err := c.apiJSON(ctx, "GET", endpoint, nil, &prs); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(prs))
	for _, pr := range prs {
		out = append(out, pr.HTMLURL)
	}
	return out, nil
}

// FilePullRequest describes a pull request that adds or replaces one file.
type FilePullRequest struct {
	Base, Branch, Path string
	Content            []byte
	CommitMessage      string
	Title, Body        string
}

// LacksWorkflowScope reports whether gh's token certainly can't add or change workflow
// files. Tokens that don't list scopes are not reported.
func (c *Client) LacksWorkflowScope(ctx context.Context) bool {
	res, err := c.Runner.Run(ctx, execx.Spec{}, "gh", "api", "--include", "--", "user")
	if err != nil {
		return false
	}
	for line := range strings.Lines(res.Stdout) {
		if strings.TrimSpace(line) == "" {
			return false // the end of the headers
		}
		name, value, _ := strings.Cut(line, ":")
		if strings.EqualFold(name, "X-OAuth-Scopes") {
			scopes := strings.Fields(strings.ReplaceAll(value, ",", " "))
			return len(scopes) > 0 && !slices.Contains(scopes, "workflow")
		}
	}
	return false
}

// OpenFilePullRequest creates Branch from the tip of Base, or uses it if it already exists
// with no commits of its own, writes Path on it and opens a pull request into Base. It returns the pull request's URL.
func (c *Client) OpenFilePullRequest(ctx context.Context, org, repo string, req FilePullRequest) (string, error) {
	var base struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/git/ref/heads/%s", org, repo, req.Base), nil, &base); err != nil {
		return "", fmt.Errorf("read %s: %w", req.Base, err)
	}
	if err := c.apiJSON(ctx, "POST", fmt.Sprintf("repos/%s/%s/git/refs", org, repo), map[string]string{
		"ref": "refs/heads/" + req.Branch,
		"sha": base.Object.SHA,
	}, nil); err != nil {
		if !IsStatus(err, 422) || !strings.Contains(err.Error(), "already exists") {
			return "", fmt.Errorf("create branch %s: %w", req.Branch, err)
		}
		// An earlier run that failed after this step leaves the branch behind. Use it only
		// if it has no commits of its own.
		var cmp struct {
			AheadBy *int `json:"ahead_by"`
		}
		if err := c.apiJSON(ctx, "GET", fmt.Sprintf("repos/%s/%s/compare/%s...%s", org, repo, req.Base, req.Branch), nil, &cmp); err != nil {
			return "", fmt.Errorf("compare existing branch %s with %s: %w", req.Branch, req.Base, err)
		}
		if cmp.AheadBy == nil || *cmp.AheadBy != 0 {
			return "", fmt.Errorf("branch %s already exists and has its own commits; open a pull request from it or delete it", req.Branch)
		}
	}
	if err := c.apiJSON(ctx, "PUT", fmt.Sprintf("repos/%s/%s/contents/%s", org, repo, escapePath(req.Path)), map[string]string{
		"message": req.CommitMessage,
		"content": base64.StdEncoding.EncodeToString(req.Content),
		"branch":  req.Branch,
	}, nil); err != nil {
		return "", fmt.Errorf("write %s: %w", req.Path, err)
	}
	var pr struct {
		HTMLURL string `json:"html_url"`
	}
	if err := c.apiJSON(ctx, "POST", fmt.Sprintf("repos/%s/%s/pulls", org, repo), map[string]string{
		"title": req.Title,
		"body":  req.Body,
		"head":  req.Branch,
		"base":  req.Base,
	}, &pr); err != nil {
		return "", fmt.Errorf("open pull request: %w", err)
	}
	return pr.HTMLURL, nil
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}
