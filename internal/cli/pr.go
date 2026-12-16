package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/stand-sure-org/repokeel/internal/output"
	"github.com/stand-sure-org/repokeel/internal/workflow"
)

func newPRCmd(gf *GlobalFlags) *cobra.Command {
	prCmd := &cobra.Command{
		Use:   "pr",
		Short: "Monitor and list GitHub pull requests",
	}

	var (
		repo               string
		timeout            time.Duration
		pollInterval       time.Duration
		greenHold          time.Duration
		once               bool
		onMerge            string
		runIfAlreadyMerged bool
		trustedBots        []string
		noEvents           bool
	)

	watchCmd := &cobra.Command{
		Use:   "watch <pr-number|pr-url>",
		Short: "Wait quietly for one decisive PR outcome (GREEN after 15s hold, FAILED, CHANGES, MERGED, etc.)",
		Long: `Wait quietly for one decisive pull request outcome.

Exit codes for pr watch:
  0  GREEN (all checks passed and held green)
  1  FAILED (required/CI check failed)
  2  CHANGES_REQUESTED
  3  MERGED (and --on-merge succeeded, if configured)
  4  CLOSED
  5  CONFLICT
  6  MERGED_HOOK_FAILED
  7  PENDING (with --once)
  8  TIMEOUT
  9  Operational / usage error`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			bots := trustedBots
			if !cmd.Flags().Changed("trusted-bots") && len(gf.Config.PR.TrustedBots) > 0 {
				bots = append([]string(nil), workflow.DefaultTrustedBots...)
				bots = append(bots, gf.Config.PR.TrustedBots...)
			}
			outcome, err := workflow.WatchPR(cmd.Context(), nil, workflow.PRWatchOptions{
				Ref:                args[0],
				Repo:               repo,
				Timeout:            timeout,
				PollInterval:       pollInterval,
				GreenHold:          greenHold,
				Once:               once,
				OnMerge:            onMerge,
				RunIfAlreadyMerged: runIfAlreadyMerged,
				TrustedBots:        bots,
				DisableEvent:       noEvents,
			})
			if err != nil {
				return output.WithCode(9, err)
			}
			if gf.JSON {
				if err := output.WriteJSON(cmd.OutOrStdout(), outcome); err != nil {
					return err
				}
			} else {
				w := cmd.OutOrStdout()
				detail := formatPRWatchDetail(outcome)
				if detail != "" {
					fmt.Fprintf(w, "%s %s#%d - %s\n", outcome.State, outcome.Repo, outcome.Number, detail)
				} else {
					fmt.Fprintf(w, "%s %s#%d (%s)\n", outcome.State, outcome.Repo, outcome.Number, outcome.URL)
				}
				if len(outcome.OnMergeTail) > 0 {
					fmt.Fprintln(w, "on-merge output (last lines):")
					for _, l := range outcome.OnMergeTail {
						fmt.Fprintf(w, "  %s\n", l)
					}
				}
				if outcome.InlineReviewComments > 0 || len(outcome.Reviews) > 0 || len(outcome.Comments) > 0 {
					fmt.Fprintln(w, "since the latest commit:")
					if outcome.InlineReviewComments > 0 {
						fmt.Fprintf(w, "  %d inline review comment(s): gh api repos/%s/pulls/%d/comments\n",
							outcome.InlineReviewComments, outcome.Repo, outcome.Number)
					}
					for _, r := range outcome.Reviews {
						if r.Trusted {
							fmt.Fprintf(w, "  review  %s (%s) %s: %s\n", r.Author, r.AuthorAssociation, r.State, r.Body)
						} else if r.Body != "" {
							fmt.Fprintf(w, "  review  %s (%s, untrusted) %s:\n%s\n",
								r.Author, r.AuthorAssociation, r.State, workflow.FrameUntrusted("REVIEW", r.Body))
						} else {
							fmt.Fprintf(w, "  review  %s (%s, untrusted) %s\n", r.Author, r.AuthorAssociation, r.State)
						}
					}
					for _, c := range outcome.Comments {
						if c.Trusted {
							fmt.Fprintf(w, "  comment %s (%s): %s\n", c.Author, nonEmpty(c.AuthorAssociation, c.AppSlug), c.Verdict)
						} else {
							fmt.Fprintf(w, "  comment %s (%s, untrusted):\n%s\n",
								c.Author, nonEmpty(c.AuthorAssociation, "NONE"), workflow.FrameUntrusted("COMMENT", c.SanitizedBody))
						}
					}
				}
			}
			if code := outcome.State.ExitCode(); code != 0 {
				return output.WithCode(code, nil)
			}
			return nil
		},
	}
	watchCmd.Flags().StringVar(&repo, "repo", "", "Repository in owner/repo format")
	watchCmd.Flags().DurationVar(&timeout, "timeout", 60*time.Minute, "Maximum watch duration")
	watchCmd.Flags().DurationVar(&pollInterval, "poll", 30*time.Second, "Polling fallback interval")
	watchCmd.Flags().DurationVar(&greenHold, "green-hold", 15*time.Second, "Continuous green hold before reporting GREEN")
	watchCmd.Flags().BoolVar(&once, "once", false, "Check PR state once and exit immediately (never runs --on-merge)")
	watchCmd.Flags().StringVar(&onMerge, "on-merge", "", "Bare root-owned script name in /etc/repokeel/on-merge.d/ to run (no args) when PR merges")
	watchCmd.Flags().BoolVar(&runIfAlreadyMerged, "run-if-already-merged", false, "Allow --on-merge even if PR was already MERGED before watch started")
	watchCmd.Flags().StringSliceVar(&trustedBots, "trusted-bots", workflow.DefaultTrustedBots, "Bot logins trusted for ## Verdict extraction (requires type=Bot and matching app slug)")
	watchCmd.Flags().BoolVar(&noEvents, "no-events", false, "Disable `gh event listen` trigger and use polling only")

	var listRepo string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List open pull requests in the current or specified repository",
		RunE: func(cmd *cobra.Command, args []string) error {
			items, err := workflow.ListPRs(cmd.Context(), nil, listRepo)
			if err != nil {
				return err
			}
			if gf.JSON {
				return output.WriteJSON(cmd.OutOrStdout(), items)
			}
			if len(items) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No open pull requests.")
				return nil
			}
			rows := make([][]string, 0, len(items))
			for _, pr := range items {
				draft := ""
				if pr.IsDraft {
					draft = "draft"
				}
				rows = append(rows, []string{
					fmt.Sprintf("#%d", pr.Number),
					pr.Title,
					pr.HeadRefName,
					pr.Author.Login,
					draft,
					pr.URL,
				})
			}
			return output.WriteMarkdownTable(cmd.OutOrStdout(), []string{"PR", "Title", "Branch", "Author", "Draft", "URL"}, rows)
		},
	}
	listCmd.Flags().StringVar(&listRepo, "repo", "", "Repository in owner/repo format")

	prCmd.AddCommand(watchCmd, listCmd)
	return prCmd
}

func formatPRWatchDetail(o workflow.PRWatchOutcome) string {
	switch o.State {
	case workflow.PRStateGreen:
		return fmt.Sprintf("%d passed, %d skipped", o.PassedChecks, o.SkippedChecks)
	case workflow.PRStateFailed:
		return "failed: " + strings.Join(o.FailedChecks, ", ")
	case workflow.PRStateChangesRequested:
		if len(o.ChangesRequestedBy) > 0 {
			return "changes requested by " + strings.Join(o.ChangesRequestedBy, ", ")
		}
		return "changes requested"
	case workflow.PRStateConflict:
		return "merge conflict with base"
	case workflow.PRStateMerged:
		if o.OnMergeLog != "" {
			return fmt.Sprintf("on-merge ok (log: %s)", o.OnMergeLog)
		}
		return ""
	case workflow.PRStateMergedHookFailed:
		return fmt.Sprintf("on-merge exited %d (log: %s)", o.OnMergeExitCode, o.OnMergeLog)
	case workflow.PRStatePending:
		return fmt.Sprintf("%d pending, %d passed", len(o.PendingChecks), o.PassedChecks)
	case workflow.PRStateTimeout:
		return fmt.Sprintf("timed out (%d pending, %d passed)", len(o.PendingChecks), o.PassedChecks)
	default:
		return ""
	}
}
