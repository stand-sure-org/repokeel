package ghclient

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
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

// OpenFilePullRequest creates Branch from the tip of Base, writes Path on it and
// opens a pull request into Base. It returns the pull request's URL.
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
		return "", fmt.Errorf("create branch %s: %w", req.Branch, err)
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
