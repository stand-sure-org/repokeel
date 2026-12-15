package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// PRListItem represents one pull request from `gh pr list`.
type PRListItem struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	HeadRefName string `json:"headRefName"`
	URL         string `json:"url"`
	IsDraft     bool   `json:"isDraft"`
	Author      struct {
		Login string `json:"login"`
	} `json:"author"`
}

// ListPRs lists open pull requests in the current or specified owner/repo.
func ListPRs(ctx context.Context, runner execx.Runner, repo string) ([]PRListItem, error) {
	if runner == nil {
		runner = execx.OSRunner{}
	}
	ghArgs := []string{"pr", "list", "--json", "number,title,headRefName,author,url,isDraft"}
	if strings.TrimSpace(repo) != "" {
		if _, _, err := ghclient.ValidateOwnerRepo(repo); err != nil {
			return nil, err
		}
		ghArgs = append(ghArgs, "--repo", repo)
	}
	res, err := runner.Run(ctx, execx.Spec{}, "gh", ghArgs...)
	if err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	trimmed := strings.TrimSpace(res.Stdout)
	if trimmed == "" {
		return nil, nil
	}
	var items []PRListItem
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return nil, fmt.Errorf("decode gh pr list: %w", err)
	}
	return items, nil
}
