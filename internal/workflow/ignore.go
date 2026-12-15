package workflow

import (
	"context"
	"fmt"
	"os"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/gitexec"
)

// IgnoreEntry reports the updated ignore status for one local repository.
type IgnoreEntry struct {
	Path    string `json:"path"`
	Ignored bool   `json:"ignored"`
}

// SetIgnore marks or unmarks local repositories as ignored by `dirty`.
// When unset is true, both `repokeel.ignore` and legacy `guardian.ignore` /
// `guardian.dirty.ignore` keys are cleared so no repo remains silently ignored.
func SetIgnore(ctx context.Context, runner execx.Runner, paths []string, unset bool) ([]IgnoreEntry, error) {
	if len(paths) == 0 {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		paths = []string{wd}
	}

	git := gitexec.New(runner)
	out := make([]IgnoreEntry, 0, len(paths))
	for _, dir := range paths {
		top, err := git.TopLevel(ctx, dir)
		if err != nil {
			return nil, fmt.Errorf("%s: not a git repository: %w", dir, err)
		}
		if unset {
			for _, key := range []string{"repokeel.ignore", "guardian.ignore", "guardian.dirty.ignore"} {
				if err := git.ConfigUnset(ctx, top, "local", key); err != nil {
					return nil, err
				}
			}
			out = append(out, IgnoreEntry{Path: top, Ignored: false})
		} else {
			if err := git.ConfigSet(ctx, top, "local", "repokeel.ignore", "true"); err != nil {
				return nil, err
			}
			out = append(out, IgnoreEntry{Path: top, Ignored: true})
		}
	}
	return out, nil
}
