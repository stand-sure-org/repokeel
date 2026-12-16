package workflow

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// PRWatchState enumerates decisive and intermediate PR watch states.
type PRWatchState string

const (
	PRStateGreen            PRWatchState = "GREEN"
	PRStateFailed           PRWatchState = "FAILED"
	PRStateChangesRequested PRWatchState = "CHANGES_REQUESTED"
	PRStateMerged           PRWatchState = "MERGED"
	PRStateClosed           PRWatchState = "CLOSED"
	PRStateConflict         PRWatchState = "CONFLICT"
	PRStateMergedHookFailed PRWatchState = "MERGED_HOOK_FAILED"
	PRStateTimeout          PRWatchState = "TIMEOUT"
	PRStatePending          PRWatchState = "PENDING"
)

// ExitCode returns the canonical pr-watch exit code matching pr-watch.sh:
//
//	0=GREEN/PENDING(--once), 1=FAILED, 2=CHANGES, 3=MERGED, 4=CLOSED,
//	5=CONFLICT, 6=MERGED_HOOK_FAILED, 8=TIMEOUT.
func (s PRWatchState) ExitCode() int {
	switch s {
	case PRStateGreen, PRStatePending:
		return 0
	case PRStateFailed:
		return 1
	case PRStateChangesRequested:
		return 2
	case PRStateMerged:
		return 3
	case PRStateClosed:
		return 4
	case PRStateConflict:
		return 5
	case PRStateMergedHookFailed:
		return 6
	case PRStateTimeout:
		return 8
	default:
		return 9
	}
}

// PRReviewNote summarizes a review submitted on the PR with author trust metadata.
type PRReviewNote struct {
	Author            string `json:"author"`
	AuthorType        string `json:"author_type,omitempty"`
	AuthorAssociation string `json:"author_association,omitempty"`
	Trusted           bool   `json:"trusted"`
	State             string `json:"state"`
	Body              string `json:"body,omitempty"`
	SubmittedAt       string `json:"submitted_at,omitempty"`
}

// PRCommentVerdict summarizes a recent issue/bot comment with author trust metadata.
// Verdict is populated ONLY when Trusted is true; untrusted comments carry SanitizedBody
// (and are wrapped in [BEGIN UNTRUSTED COMMENT ...] markers in human output).
type PRCommentVerdict struct {
	Author            string `json:"author"`
	AuthorType        string `json:"author_type,omitempty"`
	AuthorAssociation string `json:"author_association,omitempty"`
	AppSlug           string `json:"app_slug,omitempty"`
	Trusted           bool   `json:"trusted"`
	Verdict           string `json:"verdict,omitempty"`
	SanitizedBody     string `json:"sanitized_body,omitempty"`
	UpdatedAt         string `json:"updated_at,omitempty"`
}

// PRWatchOutcome captures the terminal result of `pr watch`.
type PRWatchOutcome struct {
	Repo                 string             `json:"repo"`
	Number               int                `json:"number"`
	URL                  string             `json:"url"`
	State                PRWatchState       `json:"state"`
	ExitCode             int                `json:"exit_code"`
	PassedChecks         int                `json:"passed_checks"`
	SkippedChecks        int                `json:"skipped_checks"`
	FailedChecks         []string           `json:"failed_checks,omitempty"`
	PendingChecks        []string           `json:"pending_checks,omitempty"`
	ChangesRequestedBy   []string           `json:"changes_requested_by,omitempty"`
	InlineReviewComments int                `json:"inline_review_comments,omitempty"`
	Reviews              []PRReviewNote     `json:"reviews,omitempty"`
	Comments             []PRCommentVerdict `json:"comments,omitempty"`
	OnMergeLog           string             `json:"on_merge_log,omitempty"`
	OnMergeTail          []string           `json:"on_merge_tail,omitempty"`
	OnMergeExitCode      int                `json:"on_merge_exit_code,omitempty"`
	ElapsedSeconds       float64            `json:"elapsed_seconds"`
}

// PRWatchOptions configures `pr watch`.
type PRWatchOptions struct {
	Ref                string        // PR number or URL
	Repo               string        // owner/repo (optional when Ref is a URL or inside a repo)
	Timeout            time.Duration // Default 60m
	PollInterval       time.Duration // Default 30s (fallback when Event Streams unavailable)
	GreenHold          time.Duration // Default 15s
	Once               bool
	OnMerge            string          // Bare script name inside OnMergeDir (run with zero arguments)
	OnMergeDir         string          // Trusted on-merge hook dir (default /etc/repokeel/on-merge.d)
	OnMergeOwnerOf     OwnerLookupFunc // Optional UID lookup for testing (defaults to DefaultOwnerOf)
	RunIfAlreadyMerged bool            // Allow --on-merge even if PR was already MERGED on first poll
	TrustedBots        []string        // Bot logins trusted for ## Verdict (default DefaultTrustedBots)
	DisableEvent       bool            // Disable `gh event listen` trigger (useful in unit tests)
	Now                func() time.Time
	Sleep              func(ctx context.Context, d time.Duration) error
}

const prWatchEventTypes = "com.github.pull_request.check_suite.status.changed.v1," +
	"com.github.pull_request.review.submitted.v1," +
	"com.github.pull_request.state.changed.v1," +
	"com.github.pull_request.merge_conflict.v1," +
	"com.github.pull_request.head.changed.v1"

var (
	prURLRE         = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*)/pull/(\d+)(?:/.*)?$`)
	validHookNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	verdictHeaderRE = regexp.MustCompile(`(?i)^#+\s+.*verdict`)
	verdictLineRE   = regexp.MustCompile(`(?i)verdict|blocking|to merge|should fix|must fix`)
	checklistLineRE = regexp.MustCompile(`^\s*-\s*\[[ xX]\]`)
)

// OwnerLookupFunc returns the numeric UID owning fi, or ok=false if unavailable.
type OwnerLookupFunc func(fi os.FileInfo) (uid uint32, ok bool)

// TrustedOnMergeHook holds a validated on-merge hook pinned through an open os.Root
// handle on the root-owned on-merge.d directory.
type TrustedOnMergeHook struct {
	Dir      string
	Name     string
	Path     string
	stopAt   string
	root     *os.Root
	file     *os.File
	fileInfo os.FileInfo
	ownerOf  OwnerLookupFunc
}

// Close releases the underlying open directory and file descriptors.
func (h *TrustedOnMergeHook) Close() {
	if h == nil {
		return
	}
	if h.file != nil {
		_ = h.file.Close()
		h.file = nil
	}
	if h.root != nil {
		_ = h.root.Close()
		h.root = nil
	}
}

// VerifyBeforeExec re-validates ownership, permissions, and inode identity through the
// pinned os.Root handle immediately before executing the hook.
func (h *TrustedOnMergeHook) VerifyBeforeExec() error {
	if h == nil || h.root == nil {
		return fmt.Errorf("on-merge hook handle is not open")
	}
	if err := validateRootOwnedChain(h.Dir, h.Dir, h.stopAt, h.ownerOf); err != nil {
		return err
	}
	lfi, err := h.root.Lstat(h.Name)
	if err != nil {
		return fmt.Errorf("on-merge hook %q disappeared from %s: %w", h.Name, h.Dir, err)
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("on-merge hook %s must be a regular file, not a symlink", h.Path)
	}
	f, err := h.root.Open(h.Name)
	if err != nil {
		return fmt.Errorf("re-open on-merge hook %q: %w", h.Name, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if err := validateRootOwnedScriptInfo(fi, h.Path, h.Dir, h.ownerOf); err != nil {
		return err
	}
	if h.fileInfo != nil && !os.SameFile(h.fileInfo, fi) {
		return fmt.Errorf("on-merge hook %s changed on disk after initial validation; refusing to execute", h.Path)
	}
	return nil
}

// DefaultOnMergeDir returns /etc/repokeel/on-merge.d.
// Placing on-merge.d under /etc keeps ~/.config/repokeel user-editable while ensuring
// the entire ancestor chain (/etc -> /etc/repokeel -> /etc/repokeel/on-merge.d) is
// root-owned so an unprivileged agent cannot rename the directory aside or plant a script.
func DefaultOnMergeDir() (string, error) {
	return "/etc/repokeel/on-merge.d", nil
}

func onMergeSetupHint(trustedDir string) string {
	parent := filepath.Dir(trustedDir)
	group := "root"
	if runtime.GOOS == "darwin" {
		group = "wheel"
	}
	return fmt.Sprintf(
		"root ownership (uid 0) and non-group/world-writable permissions are required on %s, %s, and the script.\n"+
			"Set up as a human with sudo:\n"+
			"  sudo install -d -o root -g %s -m 755 %s %s\n"+
			"  sudo install -o root -g %s -m 755 SCRIPT %s/",
		parent, trustedDir, group, parent, trustedDir, group, trustedDir,
	)
}

func validateRootOwnedDir(dir, trustedDir, label string, ownerOf OwnerLookupFunc) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("%s %s unavailable: %w\n%s", label, dir, err, onMergeSetupHint(trustedDir))
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("%s %s must be a real directory, not a symlink\n%s", label, dir, onMergeSetupHint(trustedDir))
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("refusing group/world-writable %s %s\n%s", label, dir, onMergeSetupHint(trustedDir))
	}
	uid, ok := ownerOf(fi)
	if !ok || uid != 0 {
		return fmt.Errorf("refusing %s %s owned by uid %d (root ownership required)\n%s", label, dir, uid, onMergeSetupHint(trustedDir))
	}
	return nil
}

func validateRootOwnedScriptInfo(fi os.FileInfo, fullPath, trustedDir string, ownerOf OwnerLookupFunc) error {
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("on-merge hook %s must be a regular file, not a symlink\n%s", fullPath, onMergeSetupHint(trustedDir))
	}
	if fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("on-merge hook %s is not executable\n%s", fullPath, onMergeSetupHint(trustedDir))
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("refusing group/world-writable on-merge hook %s\n%s", fullPath, onMergeSetupHint(trustedDir))
	}
	uid, ok := ownerOf(fi)
	if !ok || uid != 0 {
		return fmt.Errorf("refusing on-merge hook %s owned by uid %d (root ownership required)\n%s", fullPath, uid, onMergeSetupHint(trustedDir))
	}
	return nil
}

// ResolveTrustedOnMerge validates that `name` is a bare, root-owned, non-symlink,
// non-group/world-writable executable script inside root-owned `trustedDir` (with a
// root-owned parent directory) and returns its resolved path.
func ResolveTrustedOnMerge(trustedDir, name string) (string, error) {
	hook, err := OpenTrustedOnMerge(trustedDir, name, DefaultOwnerOf)
	if err != nil {
		return "", err
	}
	defer hook.Close()
	return hook.Path, nil
}

// ValidateRootOwnedChain walks every directory component from resolvedDir up to "/"
// verifying with os.Lstat that each component is a real (non-symlink) directory owned
// by root (uid 0) with no group or world write bits.
func ValidateRootOwnedChain(resolvedDir string, ownerOf OwnerLookupFunc) error {
	if ownerOf == nil {
		ownerOf = DefaultOwnerOf
	}
	return validateRootOwnedChain(filepath.Clean(resolvedDir), filepath.Clean(resolvedDir), "/", ownerOf)
}

func validateRootOwnedChain(resolvedDir, hintDir, stopAt string, ownerOf OwnerLookupFunc) error {
	cur := filepath.Clean(resolvedDir)
	stop := filepath.Clean(stopAt)
	for {
		label := "ancestor directory"
		if cur == filepath.Clean(resolvedDir) {
			label = "on-merge directory"
		} else if cur == filepath.Dir(filepath.Clean(resolvedDir)) {
			label = "parent directory"
		}
		if err := validateRootOwnedDir(cur, hintDir, label, ownerOf); err != nil {
			return err
		}
		if cur == stop {
			break
		}
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return nil
}

// OpenTrustedOnMerge validates parent, trustedDir, ancestor chain, and script ownership/
// permissions and returns an open os.Root-pinned TrustedOnMergeHook handle whose Path
// is the resolved real path (e.g. /private/etc/repokeel/on-merge.d/<name> on macOS).
// Caller must call Close().
func OpenTrustedOnMerge(trustedDir, name string, ownerOf OwnerLookupFunc) (*TrustedOnMergeHook, error) {
	isCustomOwner := ownerOf != nil
	if ownerOf == nil {
		ownerOf = DefaultOwnerOf
	}
	cleanDir := filepath.Clean(trustedDir)
	if name == "" || name == "." || name == ".." || !validHookNameRE.MatchString(name) {
		return nil, fmt.Errorf("invalid --on-merge hook name %q (must be a bare script name in %s with no path or arguments)", name, cleanDir)
	}

	// Refuse symlinks at on-merge.d and its immediate parent before resolving system
	// ancestor symlinks (such as macOS /etc -> private/etc).
	parent := filepath.Dir(cleanDir)
	if err := validateRootOwnedDir(parent, cleanDir, "parent directory", ownerOf); err != nil {
		return nil, err
	}
	if err := validateRootOwnedDir(cleanDir, cleanDir, "on-merge directory", ownerOf); err != nil {
		return nil, err
	}

	resolvedDir, err := filepath.EvalSymlinks(cleanDir)
	if err != nil {
		return nil, fmt.Errorf("resolve on-merge directory %s: %w\n%s", cleanDir, err, onMergeSetupHint(cleanDir))
	}
	resolvedDir = filepath.Clean(resolvedDir)

	// In production (DefaultOwnerOf), verify the entire resolved ancestor chain up to "/".
	// When a unit test injects a mock ownerOf for a t.TempDir(), stop at the immediate parent
	// (which avoids failing on Linux /tmp sticky 1777 while ValidateRootOwnedChain is tested
	// separately against real /etc).
	stopAt := "/"
	if isCustomOwner {
		stopAt = filepath.Dir(resolvedDir)
	}
	if err := validateRootOwnedChain(resolvedDir, cleanDir, stopAt, ownerOf); err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(resolvedDir)
	if err != nil {
		return nil, fmt.Errorf("open on-merge directory %s: %w", resolvedDir, err)
	}

	full := filepath.Join(resolvedDir, name)
	lfi, err := root.Lstat(name)
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("on-merge hook %q not found in %s: %w\n%s", name, resolvedDir, err, onMergeSetupHint(cleanDir))
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		_ = root.Close()
		return nil, fmt.Errorf("on-merge hook %s must be a regular file, not a symlink\n%s", full, onMergeSetupHint(cleanDir))
	}

	f, err := root.Open(name)
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("open on-merge hook %s: %w", full, err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		_ = root.Close()
		return nil, err
	}
	if !os.SameFile(lfi, fi) {
		_ = f.Close()
		_ = root.Close()
		return nil, fmt.Errorf("on-merge hook %s changed during open; refusing", full)
	}
	if err := validateRootOwnedScriptInfo(fi, full, cleanDir, ownerOf); err != nil {
		_ = f.Close()
		_ = root.Close()
		return nil, err
	}

	return &TrustedOnMergeHook{
		Dir:      resolvedDir,
		Name:     name,
		Path:     full,
		stopAt:   stopAt,
		root:     root,
		file:     f,
		fileInfo: fi,
		ownerOf:  ownerOf,
	}, nil
}

// ParsePRRef parses either a PR number or an anchored GitHub PR URL.
func ParsePRRef(ref, repoFlag string) (repo string, number int, err error) {
	trimmed := strings.TrimSpace(ref)
	if m := prURLRE.FindStringSubmatch(trimmed); len(m) == 3 {
		if _, _, err := ghclient.ValidateOwnerRepo(m[1]); err != nil {
			return "", 0, err
		}
		n, err := strconv.Atoi(m[2])
		if err != nil {
			return "", 0, err
		}
		return m[1], n, nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(trimmed, "#"))
	if err != nil || n <= 0 {
		return "", 0, fmt.Errorf("invalid PR reference %q (expected positive number or https://github.com/owner/repo/pull/N)", ref)
	}
	if repoFlag != "" {
		if _, _, err := ghclient.ValidateOwnerRepo(repoFlag); err != nil {
			return "", 0, err
		}
	}
	return repoFlag, n, nil
}

// ExtractVerdictLine pulls the most relevant verdict summary line from a TRUSTED comment,
// stripping invisible/control characters and truncating safely by rune count.
func ExtractVerdictLine(body string) string {
	cleaned := StripInvisibleAndControl(body)
	var lines []string
	for _, raw := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || checklistLineRE.MatchString(raw) {
			continue
		}
		lines = append(lines, trimmed)
	}
	if len(lines) == 0 {
		return ""
	}
	for i, l := range lines {
		if verdictHeaderRE.MatchString(l) && i+1 < len(lines) {
			return truncateRunes(lines[i+1], 200)
		}
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "#") && verdictLineRE.MatchString(l) {
			return truncateRunes(l, 200)
		}
	}
	return truncateRunes(lines[0], 200)
}

type prViewPayload struct {
	Number         int    `json:"number"`
	URL            string `json:"url"`
	State          string `json:"state"`
	Mergeable      string `json:"mergeable"`
	ReviewDecision string `json:"reviewDecision"`
	HeadRefOid     string `json:"headRefOid"`
	Commits        []struct {
		CommittedDate string `json:"committedDate"`
	} `json:"commits"`
	Reviews []struct {
		Author struct {
			Login    string `json:"login"`
			TypeName string `json:"__typename"`
			Type     string `json:"type"`
		} `json:"author"`
		AuthorAssociation string `json:"authorAssociation"`
		State             string `json:"state"`
		Body              string `json:"body"`
		SubmittedAt       string `json:"submittedAt"`
	} `json:"reviews"`
}

// WatchPR monitors a PR until a decisive state is reached (or once with opts.Once).
func WatchPR(ctx context.Context, runner execx.Runner, opts PRWatchOptions) (PRWatchOutcome, error) {
	if runner == nil {
		runner = execx.OSRunner{}
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 60 * time.Minute
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 30 * time.Second
	}
	if opts.GreenHold <= 0 {
		opts.GreenHold = 15 * time.Second
	}
	trustedBots := opts.TrustedBots
	if trustedBots == nil {
		trustedBots = DefaultTrustedBots
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := opts.Sleep
	if sleepFn == nil {
		sleepFn = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}

	repo, num, err := ParsePRRef(opts.Ref, opts.Repo)
	if err != nil {
		return PRWatchOutcome{}, err
	}

	// Validate --on-merge hook up front and pin an os.Root handle (fail fast before waiting).
	var onMergeHook *TrustedOnMergeHook
	if opts.OnMerge != "" {
		hookDir := opts.OnMergeDir
		if hookDir == "" {
			d, err := DefaultOnMergeDir()
			if err != nil {
				return PRWatchOutcome{}, err
			}
			hookDir = d
		}
		onMergeHook, err = OpenTrustedOnMerge(hookDir, opts.OnMerge, opts.OnMergeOwnerOf)
		if err != nil {
			return PRWatchOutcome{}, err
		}
		defer onMergeHook.Close()
	}

	gh := ghclient.New(runner)
	started := nowFn()
	startedISO := started.UTC().Format(time.RFC3339)

	// Optional `gh event listen` wake-up trigger channel (only when using OSRunner and !Once).
	var eventCh <-chan struct{}
	var cancelEvents context.CancelFunc
	if !opts.Once && !opts.DisableEvent {
		if _, isOS := runner.(execx.OSRunner); isOS {
			evCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
			cancelEvents = cancel
			defer cancelEvents()
			prURL := opts.Ref
			if !strings.HasPrefix(prURL, "https://") && repo != "" {
				prURL = fmt.Sprintf("https://github.com/%s/pull/%d", repo, num)
			}
			if prURLRE.MatchString(prURL) {
				eventCh = startEventTrigger(evCtx, prURL, opts.Timeout)
			}
		}
	}

	var greenSince *time.Time
	var lastSHA string
	pollCount := 0

	for {
		pollCount++
		outcome, headSHA, sinceISO, err := pollPROnce(ctx, runner, gh, repo, num, startedISO, trustedBots)
		if err != nil {
			return PRWatchOutcome{}, err
		}
		outcome.ElapsedSeconds = nowFn().Sub(started).Seconds()

		if headSHA != "" && headSHA != lastSHA {
			lastSHA = headSHA
			greenSince = nil
		}

		if opts.Once {
			if outcome.State == PRStateGreen && opts.OnMerge != "" {
				outcome.State = PRStatePending
			}
			outcome.ExitCode = outcome.State.ExitCode()
			return outcome, nil
		}

		switch outcome.State {
		case PRStateMerged:
			attachActivity(ctx, runner, &outcome, sinceISO, trustedBots)
			if onMergeHook != nil {
				if pollCount == 1 && !opts.RunIfAlreadyMerged {
					return PRWatchOutcome{}, fmt.Errorf("PR %s#%d was already MERGED before watch started; refusing to run --on-merge hook %q (pass --run-if-already-merged to override)", outcome.Repo, outcome.Number, opts.OnMerge)
				}
				if err := onMergeHook.VerifyBeforeExec(); err != nil {
					return PRWatchOutcome{}, err
				}
				runOnMergeHook(ctx, runner, onMergeHook, &outcome)
			}
			outcome.ExitCode = outcome.State.ExitCode()
			return outcome, nil

		case PRStateClosed, PRStateConflict, PRStateChangesRequested, PRStateFailed:
			attachActivity(ctx, runner, &outcome, sinceISO, trustedBots)
			outcome.ExitCode = outcome.State.ExitCode()
			return outcome, nil

		case PRStateGreen:
			if onMergeHook != nil {
				// Auto-merge PRs go green before merging; keep waiting for MERGED.
				greenSince = nil
			} else {
				now := nowFn()
				if greenSince == nil {
					greenSince = &now
				}
				if now.Sub(*greenSince) >= opts.GreenHold {
					attachActivity(ctx, runner, &outcome, sinceISO, trustedBots)
					outcome.ExitCode = outcome.State.ExitCode()
					return outcome, nil
				}
				remaining := opts.GreenHold - now.Sub(*greenSince)
				if err := sleepFn(ctx, remaining); err != nil {
					return PRWatchOutcome{}, err
				}
				continue
			}

		default:
			greenSince = nil
		}

		if nowFn().Sub(started) >= opts.Timeout {
			outcome.State = PRStateTimeout
			outcome.ElapsedSeconds = nowFn().Sub(started).Seconds()
			outcome.ExitCode = outcome.State.ExitCode()
			return outcome, nil
		}

		if eventCh != nil {
			timer := time.NewTimer(opts.PollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return PRWatchOutcome{}, ctx.Err()
			case _, ok := <-eventCh:
				if !ok {
					eventCh = nil
					// Event stream unavailable/closed; finish waiting for PollInterval before polling.
					select {
					case <-ctx.Done():
						timer.Stop()
						return PRWatchOutcome{}, ctx.Err()
					case <-timer.C:
					}
				} else {
					timer.Stop()
				}
			case <-timer.C:
			}
		} else {
			if err := sleepFn(ctx, opts.PollInterval); err != nil {
				return PRWatchOutcome{}, err
			}
		}
	}
}

func startEventTrigger(ctx context.Context, prURL string, timeout time.Duration) <-chan struct{} {
	ch := make(chan struct{}, 1)
	go func() {
		defer close(ch)
		timeoutStr := fmt.Sprintf("%dm", max(1, int(timeout.Minutes())))
		cmd := exec.CommandContext(ctx, "gh", "event", "listen",
			"--resource", prURL,
			"--event", prWatchEventTypes,
			"--follow",
			"--timeout", timeoutStr,
			"--jq", ".type",
		)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return
		}
		if err := cmd.Start(); err != nil {
			return
		}
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		_ = cmd.Wait()
	}()
	return ch
}

func isAfterOrEqual(ts, since string) bool {
	if since == "" {
		return true
	}
	t1, err1 := time.Parse(time.RFC3339, ts)
	t2, err2 := time.Parse(time.RFC3339, since)
	if err1 == nil && err2 == nil {
		return !t1.Before(t2)
	}
	return ts >= since
}

func pollPROnce(ctx context.Context, runner execx.Runner, gh *ghclient.Client, repo string, num int, fallbackSince string, trustedBots []string) (PRWatchOutcome, string, string, error) {
	args := []string{
		"pr", "view", strconv.Itoa(num),
		"--json", "number,url,state,mergeable,reviewDecision,headRefOid,commits,reviews",
	}
	if repo != "" {
		args = append(args, "--repo", repo)
	}
	res, err := runner.Run(ctx, execx.Spec{}, "gh", args...)
	if err != nil {
		return PRWatchOutcome{}, "", fallbackSince, fmt.Errorf("gh pr view %d: %w (%s)", num, err, strings.TrimSpace(res.Stderr))
	}
	var pv prViewPayload
	if err := json.Unmarshal([]byte(res.Stdout), &pv); err != nil {
		return PRWatchOutcome{}, "", fallbackSince, fmt.Errorf("decode pr view: %w", err)
	}

	resolvedRepo := repo
	if resolvedRepo == "" {
		if m := prURLRE.FindStringSubmatch(pv.URL); len(m) == 3 {
			resolvedRepo = m[1]
		}
	}

	sinceISO := fallbackSince
	if len(pv.Commits) > 0 && pv.Commits[len(pv.Commits)-1].CommittedDate != "" {
		sinceISO = pv.Commits[len(pv.Commits)-1].CommittedDate
	}

	out := PRWatchOutcome{
		Repo:   resolvedRepo,
		Number: pv.Number,
		URL:    pv.URL,
	}

	// Track latest review state per author since the latest commit so a subsequent
	// APPROVED or DISMISSED clears an earlier CHANGES_REQUESTED.
	latestByAuthor := make(map[string]string)
	for _, r := range pv.Reviews {
		if !isAfterOrEqual(r.SubmittedAt, sinceISO) {
			continue
		}
		uType := r.Author.Type
		if uType == "" {
			uType = r.Author.TypeName
		}
		trusted := IsTrustedAuthor(r.Author.Login, uType, r.AuthorAssociation, "", trustedBots)
		var body string
		if raw := strings.TrimSpace(r.Body); raw != "" {
			if trusted {
				cleaned := StripInvisibleAndControl(raw)
				body = truncateRunes(strings.Split(cleaned, "\n")[0], 140)
			} else {
				body = SanitizeUntrusted(raw, 200)
			}
		}
		out.Reviews = append(out.Reviews, PRReviewNote{
			Author:            r.Author.Login,
			AuthorType:        uType,
			AuthorAssociation: r.AuthorAssociation,
			Trusted:           trusted,
			State:             r.State,
			Body:              body,
			SubmittedAt:       r.SubmittedAt,
		})
		if r.Author.Login != "" {
			latestByAuthor[r.Author.Login] = strings.ToUpper(r.State)
		}
	}
	for login, st := range latestByAuthor {
		if st == "CHANGES_REQUESTED" {
			out.ChangesRequestedBy = append(out.ChangesRequestedBy, login)
		}
	}
	sort.Strings(out.ChangesRequestedBy)

	switch strings.ToUpper(pv.State) {
	case "MERGED":
		out.State = PRStateMerged
		return out, pv.HeadRefOid, sinceISO, nil
	case "CLOSED":
		out.State = PRStateClosed
		return out, pv.HeadRefOid, sinceISO, nil
	}

	if len(out.ChangesRequestedBy) > 0 || strings.EqualFold(pv.ReviewDecision, "CHANGES_REQUESTED") {
		out.State = PRStateChangesRequested
		return out, pv.HeadRefOid, sinceISO, nil
	}
	if strings.EqualFold(pv.Mergeable, "CONFLICTING") {
		out.State = PRStateConflict
		return out, pv.HeadRefOid, sinceISO, nil
	}

	if resolvedRepo != "" && pv.HeadRefOid != "" {
		if org, repoName, err := ghclient.ValidateOwnerRepo(resolvedRepo); err == nil {
			if runs, err := gh.ListCommitCheckRuns(ctx, org, repoName, pv.HeadRefOid); err == nil {
				for _, run := range runs {
					if run.Status != "completed" {
						out.PendingChecks = append(out.PendingChecks, run.Name)
						continue
					}
					switch run.Conclusion {
					case "success":
						out.PassedChecks++
					case "neutral", "skipped":
						out.SkippedChecks++
					default:
						out.FailedChecks = append(out.FailedChecks, run.Name)
					}
				}
				sort.Strings(out.FailedChecks)
				sort.Strings(out.PendingChecks)
			}
		}
	}

	switch {
	case len(out.FailedChecks) > 0:
		out.State = PRStateFailed
	case len(out.PendingChecks) > 0 || (out.PassedChecks+out.SkippedChecks) == 0:
		out.State = PRStatePending
	default:
		out.State = PRStateGreen
	}
	return out, pv.HeadRefOid, sinceISO, nil
}

func attachActivity(ctx context.Context, runner execx.Runner, out *PRWatchOutcome, sinceISO string, trustedBots []string) {
	if out.Repo == "" || out.Number <= 0 {
		return
	}
	org, repoName, err := ghclient.ValidateOwnerRepo(out.Repo)
	if err != nil {
		return
	}

	// 1. Inline review comment count since latest commit
	pullsEndpoint := fmt.Sprintf("repos/%s/%s/pulls/%d/comments", org, repoName, out.Number)
	if res, err := runner.Run(ctx, execx.Spec{}, "gh", "api", "--", pullsEndpoint); err == nil {
		var comments []struct {
			CreatedAt string `json:"created_at"`
		}
		if json.Unmarshal([]byte(res.Stdout), &comments) == nil {
			for _, c := range comments {
				if isAfterOrEqual(c.CreatedAt, sinceISO) {
					out.InlineReviewComments++
				}
			}
		}
	}

	// 2. Issue comments updated since latest commit (decodes user.type, author_association, performed_via_github_app.slug)
	issuesEndpoint := fmt.Sprintf("repos/%s/%s/issues/%d/comments", org, repoName, out.Number)
	if res, err := runner.Run(ctx, execx.Spec{}, "gh", "api", "--", issuesEndpoint); err == nil {
		var comments []struct {
			UpdatedAt         string `json:"updated_at"`
			AuthorAssociation string `json:"author_association"`
			Body              string `json:"body"`
			User              struct {
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"user"`
			PerformedViaGitHubApp *struct {
				Slug string `json:"slug"`
			} `json:"performed_via_github_app"`
		}
		if json.Unmarshal([]byte(res.Stdout), &comments) == nil {
			for _, c := range comments {
				if !isAfterOrEqual(c.UpdatedAt, sinceISO) {
					continue
				}
				appSlug := ""
				if c.PerformedViaGitHubApp != nil {
					appSlug = c.PerformedViaGitHubApp.Slug
				}
				trusted := IsTrustedAuthor(c.User.Login, c.User.Type, c.AuthorAssociation, appSlug, trustedBots)
				entry := PRCommentVerdict{
					Author:            c.User.Login,
					AuthorType:        c.User.Type,
					AuthorAssociation: c.AuthorAssociation,
					AppSlug:           appSlug,
					Trusted:           trusted,
					UpdatedAt:         c.UpdatedAt,
				}
				if trusted {
					entry.Verdict = ExtractVerdictLine(c.Body)
					if entry.Verdict == "" {
						continue
					}
				} else {
					entry.SanitizedBody = SanitizeUntrusted(c.Body, DefaultMaxSanitizedRunes)
					if entry.SanitizedBody == "" {
						continue
					}
				}
				out.Comments = append(out.Comments, entry)
			}
		}
	}
}

func runOnMergeHook(ctx context.Context, runner execx.Runner, hook *TrustedOnMergeHook, out *PRWatchOutcome) {
	env := []string{
		"PR_WATCH_REPO=" + out.Repo,
		"PR_WATCH_PR=" + strconv.Itoa(out.Number),
		"PR_WATCH_URL=" + out.URL,
	}

	// Execute bare script with ZERO arguments.
	// On Linux, executing via /proc/self/fd/<fd> avoids any path re-resolution; on macOS
	// (no fexecve), parent/dir/file are verified root-owned 0755 and pinned via os.Root +
	// inode check immediately prior to exec.
	res, err := runner.Run(ctx, execx.Spec{Env: env}, hook.Path)
	combined := res.Stdout
	if res.Stderr != "" {
		if combined != "" && !strings.HasSuffix(combined, "\n") {
			combined += "\n"
		}
		combined += res.Stderr
	}

	safeRepo := strings.ReplaceAll(out.Repo, "/", "-")
	if tmpFile, ferr := os.CreateTemp("", fmt.Sprintf("pr-watch-on-merge-%s-%d-*", safeRepo, out.Number)); ferr == nil {
		_, _ = tmpFile.WriteString(combined)
		out.OnMergeLog = tmpFile.Name()
		_ = tmpFile.Close()
	}

	trimmed := strings.TrimSpace(combined)
	if trimmed != "" {
		lines := strings.Split(trimmed, "\n")
		if len(lines) > 5 {
			lines = lines[len(lines)-5:]
		}
		out.OnMergeTail = lines
	}

	if err != nil {
		out.State = PRStateMergedHookFailed
		out.OnMergeExitCode = res.ExitCode
		if out.OnMergeExitCode == 0 {
			out.OnMergeExitCode = 1
		}
	}
}
