package audit

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// CallerTemplate is the caller workflow file fix adds for one required reusable workflow.
type CallerTemplate struct {
	Content []byte
}

// CallerAdd is a caller workflow fix will add, by pull request, for a required reusable workflow.
type CallerAdd struct {
	Ref    string `json:"ref"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
}

// planCallers adds a CallerAdd to plan for each required workflow rep reports missing.
func (a *Auditor) planCallers(ctx context.Context, opts FixOptions, rep RepoAuditReport, plan *GovernancePlan) error {
	for _, f := range rep.WorkflowFindings {
		if f.Kind != FindingMissingRequired {
			continue
		}
		tmpl, ok := lookupTemplate(opts.CallerTemplates, f.Uses)
		if !ok || len(tmpl.Content) == 0 {
			plan.Skipped = append(plan.Skipped, fmt.Sprintf("required workflow %s: no caller template configured", f.Uses))
			continue
		}
		file := path.Base(f.Uses)
		add := CallerAdd{
			Ref:    f.Uses,
			Path:   ".github/workflows/" + file,
			Branch: "repokeel/add-" + strings.TrimSuffix(file, path.Ext(file)),
		}
		open, err := a.GH.OpenPullURLs(ctx, plan.Org, plan.Repo, add.Branch)
		if err != nil {
			return fmt.Errorf("look for an open caller PR: %w", err)
		}
		if len(open) > 0 {
			plan.Skipped = append(plan.Skipped, fmt.Sprintf("required workflow %s: caller PR already open: %s", f.Uses, strings.Join(open, ", ")))
			continue
		}
		plan.CallersToAdd = append(plan.CallersToAdd, add)
	}
	return nil
}

func lookupTemplate(templates map[string]CallerTemplate, ref string) (CallerTemplate, bool) {
	for k, v := range templates {
		if strings.EqualFold(k, ref) {
			return v, true
		}
	}
	return CallerTemplate{}, false
}

// applyCallers opens one pull request per planned caller and records its URL.
func (a *Auditor) applyCallers(ctx context.Context, opts FixOptions, rep RepoAuditReport, plan *GovernancePlan) error {
	if len(plan.CallersToAdd) > 0 && a.GH.LacksWorkflowScope(ctx) {
		return fmt.Errorf("the account gh is using lacks the workflow scope, which adding a workflow file needs; no branch was created (use another account, or run: gh auth refresh -s workflow)")
	}
	for _, add := range plan.CallersToAdd {
		tmpl, _ := lookupTemplate(opts.CallerTemplates, add.Ref)
		url, err := a.GH.OpenFilePullRequest(ctx, plan.Org, plan.Repo, ghclient.FilePullRequest{
			Base:          rep.DefaultBranch,
			Branch:        add.Branch,
			Path:          add.Path,
			Content:       tmpl.Content,
			CommitMessage: "ci: call " + add.Ref,
			Title:         "ci: add " + path.Base(add.Path) + " caller",
			Body: "Adds a caller for the required reusable workflow `" + add.Ref + "`.\n\n" +
				"Opened by `repokeel fix`, because `repokeel audit` found no job calling it.",
		})
		if err != nil {
			return fmt.Errorf("add caller for %s: %w", add.Ref, err)
		}
		plan.CallerPRs = append(plan.CallerPRs, url)
	}
	return nil
}
