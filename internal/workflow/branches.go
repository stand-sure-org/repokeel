package workflow

import (
	"context"
	"sort"
	"time"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/gitexec"
)

// BranchReport describes one local branch's age and sync state.
type BranchReport struct {
	Name       string `json:"name"`
	Current    bool   `json:"current"`
	Default    bool   `json:"default"`
	CommitDate string `json:"commit_date"`
	UnixTime   int64  `json:"-"`
	AgeDays    int    `json:"age_days"`
	Ahead      int    `json:"ahead"`
	Behind     int    `json:"behind"`
	Merged     bool   `json:"merged"`
	Upstream   string `json:"upstream,omitempty"`
}

// InspectBranches inspects all local branches in dir.
func InspectBranches(ctx context.Context, runner execx.Runner, dir string, now time.Time) ([]BranchReport, error) {
	if now.IsZero() {
		now = time.Now()
	}
	git := gitexec.New(runner)
	top, err := git.TopLevel(ctx, dir)
	if err != nil {
		return nil, err
	}

	cur, _, _ := git.CurrentBranch(ctx, top)
	defBranch, _ := git.DefaultBranch(ctx, top, "origin")

	baseRef := defBranch
	if baseRef != "" && git.HasRemote(ctx, top, "origin") {
		if _, _, err := git.AheadBehind(ctx, top, "origin/"+defBranch, defBranch); err == nil {
			baseRef = "origin/" + defBranch
		}
	}

	var merged map[string]bool
	if baseRef != "" {
		merged, _ = git.MergedBranches(ctx, top, baseRef)
	}

	entries, err := git.LocalBranches(ctx, top)
	if err != nil {
		return nil, err
	}

	out := make([]BranchReport, 0, len(entries))
	for _, e := range entries {
		ageDays := 0
		if e.UnixTime > 0 {
			d := now.Sub(time.Unix(e.UnixTime, 0))
			if d > 0 {
				ageDays = int(d.Hours() / 24)
			}
		}
		var ahead, behind int
		if baseRef != "" && e.Name != baseRef {
			ahead, behind, _ = git.AheadBehind(ctx, top, baseRef, e.Name)
		}
		out = append(out, BranchReport{
			Name:       e.Name,
			Current:    e.Name == cur,
			Default:    e.Name == defBranch,
			CommitDate: e.CommitDate,
			UnixTime:   e.UnixTime,
			AgeDays:    ageDays,
			Ahead:      ahead,
			Behind:     behind,
			Merged:     merged[e.Name],
			Upstream:   e.Upstream,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Default != out[j].Default {
			return out[i].Default
		}
		if out[i].UnixTime != out[j].UnixTime {
			return out[i].UnixTime > out[j].UnixTime
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
