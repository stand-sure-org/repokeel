package ghclient

import (
	"context"
	"fmt"
	"path"
	"strings"
)

const workflowsDir = ".github/workflows"

// workflowFilesQuery is read-only. It returns every workflow file on the default
// branch in one request, where the REST contents API needs one request per file.
const workflowFilesQuery = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    object(expression: "HEAD:` + workflowsDir + `") {
      ... on Tree {
        entries { name type object { ... on Blob { text isBinary isTruncated } } }
      }
    }
  }
}`

// WorkflowFile is one GitHub Actions workflow file on a repo's default branch.
type WorkflowFile struct {
	Path string
	Text string
	// Unreadable says why Text could not be retrieved in full; empty when it was.
	Unreadable string
}

type workflowFilesResp struct {
	Data struct {
		Repository *struct {
			Object *struct {
				Entries []struct {
					Name   string `json:"name"`
					Type   string `json:"type"`
					Object *struct {
						Text        *string `json:"text"`
						IsBinary    bool    `json:"isBinary"`
						IsTruncated bool    `json:"isTruncated"`
					} `json:"object"`
				} `json:"entries"`
			} `json:"object"`
		} `json:"repository"`
	} `json:"data"`
}

// ListWorkflowFiles returns the .yml and .yaml files in .github/workflows on the
// default branch. A repo without that directory yields no files and no error.
func (c *Client) ListWorkflowFiles(ctx context.Context, org, repo string) ([]WorkflowFile, error) {
	if err := ValidateIdent("org", org); err != nil {
		return nil, err
	}
	if err := ValidateIdent("repo", repo); err != nil {
		return nil, err
	}
	body := map[string]any{
		"query":     workflowFilesQuery,
		"variables": map[string]string{"owner": org, "name": repo},
	}
	var resp workflowFilesResp
	if err := c.apiJSON(ctx, "POST", "graphql", body, &resp); err != nil {
		return nil, err
	}
	if resp.Data.Repository == nil {
		return nil, fmt.Errorf("list workflow files: repository %s/%s not returned", org, repo)
	}
	if resp.Data.Repository.Object == nil {
		return nil, nil
	}
	var files []WorkflowFile
	for _, e := range resp.Data.Repository.Object.Entries {
		ext := strings.ToLower(path.Ext(e.Name))
		if e.Type != "blob" || (ext != ".yml" && ext != ".yaml") {
			continue
		}
		f := WorkflowFile{Path: workflowsDir + "/" + e.Name}
		switch {
		case e.Object == nil || e.Object.IsBinary || e.Object.Text == nil:
			f.Unreadable = "no text content"
		case e.Object.IsTruncated:
			f.Unreadable = "truncated by GitHub"
		default:
			f.Text = *e.Object.Text
		}
		files = append(files, f)
	}
	return files, nil
}
