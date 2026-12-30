// Package release gathers the facts a person needs before tagging a release.
//
// It only reads. Every statement comes from GitHub by a fixed rule, and anything it can't
// find out is reported as unknown, never as a pass.
package release

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

// Verdict is the brief's recommendation. The person tagging decides.
type Verdict string

const (
	Hold     Verdict = "HOLD"
	YourCall Verdict = "YOUR CALL"
	Go       Verdict = "GO"
)

const (
	maxFiles   = 300 // GitHub lists no more files than this in a comparison
	maxCommits = 400
	workers    = 6
)

// Options says what to brief.
type Options struct {
	Org, Repo string
	From      string // tag; empty means the highest version tag
	To        string // branch, tag or SHA; empty means the default branch
	Version   string // empty means suggest one
	Critical  map[string]string
	// TagCommand replaces the suggested git command: {version}, {commit} and {repo} are filled in.
	TagCommand string
}

// Merge is one step on the default branch since the last release.
type Merge struct {
	SHA      string   `json:"sha"`
	PR       int      `json:"pr,omitempty"`
	Title    string   `json:"title"`
	Problems []string `json:"problems,omitempty"`
	Unknown  []string `json:"unknown,omitempty"`
	Untested []string `json:"untested,omitempty"`

	body string
}

// Earlier is a workflow that passed on an earlier commit but has no pass on the target.
type Earlier struct {
	Workflow     string   `json:"workflow"`
	SHA          string   `json:"sha"`
	FilesChanged []string `json:"files_changed_since,omitempty"`
	Unknown      string   `json:"unknown,omitempty"`
}

// Brief is everything reported about a candidate release.
type Brief struct {
	Repo        string              `json:"repo"`
	From        string              `json:"from,omitempty"`
	Target      string              `json:"target"`
	Version     string              `json:"version,omitempty"`
	VersionWhy  string              `json:"version_why,omitempty"`
	Verdict     Verdict             `json:"verdict"`
	Blockers    []string            `json:"blockers,omitempty"`
	Attention   []string            `json:"attention,omitempty"`
	Merges      []Merge             `json:"merges"`
	Critical    map[string][]string `json:"critical_files,omitempty"`
	Upgrade     []string            `json:"upgrade_notes,omitempty"`
	Passed      []string            `json:"checks_passed_on_target,omitempty"`
	EarlierOnly []Earlier           `json:"passed_on_earlier_commit_only,omitempty"`

	tagCommand string
}

// DefaultCritical maps a label to a pattern for paths that deserve a look.
var DefaultCritical = map[string]string{
	"access and secrets": `(?i)(^|/)[^/]*(auth|login|permission|polic|guard|secret|credential|token|crypt|sanitiz)[^/]*(/|$)`,
	"CI and governance":  `(?i)^\.github/(workflows|actions|CODEOWNERS)|(^|/)CODEOWNERS$`,
	"install and deploy": `(?i)(^|/)(install|deploy|launchd|k8s|helm|charts|terraform)[^/]*(/|$)|(^|/)Dockerfile`,
	"data migrations":    `(?i)(^|/)migrations?(/|$)|\.sql$`,
	"dependencies":       `(?i)(^|/)(go\.(mod|sum)|package(-lock)?\.json|pnpm-lock\.yaml|yarn\.lock|uv\.lock|poetry\.lock|pyproject\.toml|requirements[^/]*\.txt|Cargo\.(toml|lock)|Directory\.Packages\.props|[^/]+\.csproj)$`,
}

var (
	versionRE  = regexp.MustCompile(`^(v?)(\d+)\.(\d+)\.(\d+)$`)
	untestedRE = regexp.MustCompile(`(?i)\b(not|never)\s+(yet\s+|been\s+)*(tested|tried|verified|exercised|sent|run)\b|\b(untested|unverified)\b`)
	headingRE  = regexp.MustCompile(`^##\s+\[?(v?\d+\.\d+\.\d+)\]?`)
	upgradeRE  = regexp.MustCompile(`(?i)upgrad|breaking|migrat|action required`)
	breakingRE = regexp.MustCompile(`(?m)^[a-z]+(\([^)]*\))?!:|^BREAKING[ -]CHANGE:`)
	featureRE  = regexp.MustCompile(`^feat(\([^)]*\))?:`)
	testPathRE = regexp.MustCompile(`(?i)(^|/)(tests?|__tests__|testdata|fixtures)/|_test\.go$|\.test\.[jt]sx?$|(^|/)test_[^/]*\.py$|\.md$`)
)

// Build gathers the facts and works out the recommendation.
func Build(ctx context.Context, gh *ghclient.Client, o Options) (*Brief, error) {
	patterns := map[string]*regexp.Regexp{}
	critical := o.Critical
	if critical == nil {
		critical = DefaultCritical
	}
	for label, p := range critical {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("critical path %q: %w", label, err)
		}
		patterns[label] = re
	}
	if o.Version != "" && !versionRE.MatchString(o.Version) {
		return nil, fmt.Errorf("version %q is not MAJOR.MINOR.PATCH", o.Version)
	}

	repo, err := gh.GetRepo(ctx, o.Org, o.Repo)
	if err != nil {
		return nil, err
	}
	if o.To == "" {
		o.To = repo.DefaultBranch
	}
	target, err := gh.ResolveCommit(ctx, o.Org, o.Repo, o.To)
	if err != nil {
		return nil, fmt.Errorf("find %s: %w", o.To, err)
	}
	tags, err := gh.ListTags(ctx, o.Org, o.Repo)
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	b := &Brief{Repo: o.Org + "/" + o.Repo, Target: target.SHA, Critical: map[string][]string{}, tagCommand: o.TagCommand}
	from, err := pickFrom(tags, o.From, target.SHA)
	if err != nil {
		return nil, err
	}
	if err := b.checkBranch(ctx, gh, o, repo.DefaultBranch); err != nil {
		return nil, err
	}

	if from == nil {
		b.attend("There is no earlier version tag, so this brief can't list what changed. Review the whole repository.")
		b.checkTarget(ctx, gh, o, nil)
	} else {
		b.From = from.Name
		cmp, err := gh.CompareAll(ctx, o.Org, o.Repo, from.Commit.SHA, target.SHA)
		if err != nil {
			return nil, fmt.Errorf("compare %s with the target: %w", from.Name, err)
		}
		switch cmp.Status {
		case "ahead":
		case "identical", "behind":
			b.block("There is nothing new since %s.", from.Name)
		default:
			b.block("The target doesn't contain %s (GitHub says %s).", from.Name, clean(cmp.Status))
		}
		if len(cmp.Commits) < cmp.TotalCommits || len(cmp.Commits) > maxCommits {
			b.attend("Unknown: only part of the %d commits could be read.", cmp.TotalCommits)
		}
		steps := firstParents(cmp.Commits, target.SHA)
		if len(steps) > maxCommits {
			steps = steps[:maxCommits]
		}
		b.readMerges(ctx, gh, o, repo.DefaultBranch, steps)
		b.readFiles(cmp, patterns)
		b.checkTarget(ctx, gh, o, steps)
	}
	b.readChangelog(ctx, gh, o, from)
	b.pickVersion(o.Version, tags)
	b.decide()
	return b, nil
}

func (b *Brief) block(format string, a ...any) {
	b.Blockers = append(b.Blockers, fmt.Sprintf(format, a...))
}
func (b *Brief) attend(format string, a ...any) {
	b.Attention = append(b.Attention, fmt.Sprintf(format, a...))
}

func (b *Brief) checkBranch(ctx context.Context, gh *ghclient.Client, o Options, branch string) error {
	tip, err := gh.ResolveCommit(ctx, o.Org, o.Repo, branch)
	if err != nil {
		return fmt.Errorf("find %s: %w", branch, err)
	}
	if tip.SHA == b.Target {
		return nil
	}
	cmp, err := gh.CompareAll(ctx, o.Org, o.Repo, b.Target, tip.SHA)
	if err != nil {
		return fmt.Errorf("compare the target with %s: %w", branch, err)
	}
	if cmp.Status != "ahead" {
		b.block("The target commit is not on %s.", clean(branch))
		return nil
	}
	b.attend("%s has %d newer commit(s) that this release would leave out.", clean(branch), cmp.TotalCommits)
	return nil
}

// firstParents follows the default branch's own line back from head, newest first.
func firstParents(commits []ghclient.Commit, head string) []ghclient.Commit {
	bySHA := map[string]ghclient.Commit{}
	for _, c := range commits {
		bySHA[c.SHA] = c
	}
	var out []ghclient.Commit
	for {
		c, ok := bySHA[head]
		if !ok {
			return out
		}
		delete(bySHA, head)
		out = append(out, c)
		if len(c.Parents) == 0 {
			return out
		}
		head = c.Parents[0].SHA
	}
}

func parallel(n int, do func(i int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, workers)
	for i := range n {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			do(i)
		}()
	}
	wg.Wait()
}

func (b *Brief) readMerges(ctx context.Context, gh *ghclient.Client, o Options, branch string, steps []ghclient.Commit) {
	b.Merges = make([]Merge, len(steps))
	parallel(len(steps), func(i int) { b.Merges[i] = readMerge(ctx, gh, o, branch, steps[i]) })
	for _, m := range b.Merges {
		for _, p := range m.Problems {
			b.block("%s: %s", m.Label(), p)
		}
		for _, u := range m.Unknown {
			b.attend("Unknown for %s: %s", m.Label(), u)
		}
		for _, u := range m.Untested {
			b.attend("%s says: %s", m.Label(), u)
		}
	}
}

// Label names a merge briefly.
func (m Merge) Label() string {
	if m.PR == 0 {
		return "Commit " + short(m.SHA)
	}
	return fmt.Sprintf("#%d", m.PR)
}

func readMerge(ctx context.Context, gh *ghclient.Client, o Options, branch string, c ghclient.Commit) Merge {
	title, _, _ := strings.Cut(c.Commit.Message, "\n")
	m := Merge{SHA: c.SHA, Title: clean(title), body: c.Commit.Message}
	pulls, err := gh.CommitPulls(ctx, o.Org, o.Repo, c.SHA)
	if err != nil {
		m.Unknown = append(m.Unknown, "its pull request couldn't be read")
		return m
	}
	var pr *ghclient.PullRequest
	for i := range pulls {
		if pulls[i].MergedAt != "" && pulls[i].Base.Ref == branch {
			pr = &pulls[i]
			break
		}
	}
	if pr == nil {
		m.Problems = append(m.Problems, "reached "+clean(branch)+" without a pull request")
		return m
	}
	m.PR, m.Title, m.body = pr.Number, clean(pr.Title), pr.Title+"\n"+pr.Body
	m.Untested = untested(pr.Body)

	reviews, err := gh.PullReviews(ctx, o.Org, o.Repo, pr.Number)
	if err != nil {
		m.Unknown = append(m.Unknown, "its reviews couldn't be read")
	} else if p := reviewProblem(reviews, pr); p != "" {
		m.Problems = append(m.Problems, p)
	}
	checks, err := gh.CommitChecks(ctx, o.Org, o.Repo, pr.Head.SHA)
	if err != nil {
		m.Unknown = append(m.Unknown, "its checks couldn't be read")
		return m
	}
	_, failed, pending, cancelled := sortChecks(checks)
	if len(cancelled) > 0 {
		m.Unknown = append(m.Unknown, "cancelled checks: "+strings.Join(cancelled, ", "))
	}
	if len(failed) > 0 {
		m.Problems = append(m.Problems, "failed checks: "+strings.Join(failed, ", "))
	}
	if len(pending) > 0 {
		m.Unknown = append(m.Unknown, "checks that never finished: "+strings.Join(pending, ", "))
	}
	if len(checks) == 0 {
		m.Unknown = append(m.Unknown, "no checks are recorded")
	}
	return m
}

// reviewProblem says what is missing from the approval of the commit that was merged.
func reviewProblem(reviews []ghclient.Review, pr *ghclient.PullRequest) string {
	latest := map[string]ghclient.Review{}
	for _, r := range reviews {
		if r.User.Login == pr.User.Login || r.State == "COMMENTED" || r.State == "PENDING" {
			continue
		}
		latest[r.User.Login] = r
	}
	approved, older := false, false
	for _, r := range latest {
		switch {
		case r.State == "CHANGES_REQUESTED":
			return "merged while " + clean(r.User.Login) + " still requested changes"
		case r.State == "APPROVED" && r.CommitID == pr.Head.SHA:
			approved = true
		case r.State == "APPROVED":
			older = true
		}
	}
	if approved {
		return ""
	}
	if older {
		return "approved, but on an earlier commit than the one merged"
	}
	return "merged without an approval"
}

// sortChecks groups checks by outcome. A cancelled check counts only if it has no pass.
func sortChecks(checks []ghclient.CheckResult) (passed, failed, pending, cancelled []string) {
	passedNames := map[string]bool{}
	for _, c := range checks {
		if c.Conclusion == "success" {
			passedNames[c.Name] = true
		}
	}
	for _, c := range checks {
		name := clean(c.Name)
		switch {
		case c.Status != "completed":
			pending = append(pending, name)
		case c.Conclusion == "success":
			passed = append(passed, name)
		case c.Conclusion == "skipped" || c.Conclusion == "neutral":
		case c.Conclusion == "cancelled":
			if !passedNames[c.Name] {
				cancelled = append(cancelled, name)
			}
		default:
			failed = append(failed, name+" ("+clean(c.Conclusion)+")")
		}
	}
	return unique(passed), unique(failed), unique(pending), unique(cancelled)
}

func (b *Brief) readFiles(cmp ghclient.Comparison, patterns map[string]*regexp.Regexp) {
	if len(cmp.Files) >= maxFiles {
		b.attend("Unknown: GitHub lists only the first %d changed files, so critical files may be missing here.", maxFiles)
	}
	for _, f := range cmp.Files {
		if testPathRE.MatchString(f.Filename) {
			continue
		}
		for label, re := range patterns {
			if re.MatchString(f.Filename) {
				b.Critical[label] = append(b.Critical[label], clean(f.Filename))
			}
		}
	}
	for _, label := range sortedKeys(b.Critical) {
		b.attend("Changes to %s: %d file(s).", label, len(b.Critical[label]))
	}
}

// checkTarget reports the checks on the exact commit, and the workflows that passed only earlier.
func (b *Brief) checkTarget(ctx context.Context, gh *ghclient.Client, o Options, steps []ghclient.Commit) {
	checks, err := gh.CommitChecks(ctx, o.Org, o.Repo, b.Target)
	if err != nil {
		b.attend("Unknown: the target's checks couldn't be read.")
	} else {
		passed, failed, pending, cancelled := sortChecks(checks)
		b.Passed = passed
		if len(cancelled) > 0 {
			b.attend("Cancelled on the target: %s.", strings.Join(cancelled, ", "))
		}
		if len(failed) > 0 {
			b.block("Checks failed on the target: %s.", strings.Join(failed, ", "))
		}
		if len(pending) > 0 {
			b.block("Checks still running on the target: %s.", strings.Join(pending, ", "))
		}
		if len(passed) == 0 {
			b.block("No check has passed on the target commit.")
		}
	}

	type result struct {
		runs []ghclient.WorkflowRun
		err  error
	}
	shas := []string{b.Target}
	for _, s := range steps {
		if s.SHA != b.Target {
			shas = append(shas, s.SHA)
		}
	}
	results := make([]result, len(shas))
	parallel(len(shas), func(i int) {
		results[i].runs, results[i].err = gh.CommitWorkflowRuns(ctx, o.Org, o.Repo, shas[i])
	})
	seen, unread := map[string]bool{}, 0
	for i, r := range results {
		if r.err != nil {
			unread++
			continue
		}
		for _, run := range r.runs {
			// "dynamic" runs are GitHub's own housekeeping, named after each update.
			if run.Conclusion != "success" || run.Event == "pull_request" || run.Event == "dynamic" || seen[run.Name] {
				continue
			}
			seen[run.Name] = true
			if i > 0 {
				b.EarlierOnly = append(b.EarlierOnly, b.earlier(ctx, gh, o, run.Name, shas[i]))
			}
		}
	}
	if unread > 0 {
		b.attend("Unknown: workflow runs couldn't be read for %d commit(s).", unread)
	}
	for _, e := range b.EarlierOnly {
		if e.Unknown != "" {
			b.attend("%q passed on %s, not on the target. Unknown: %s.", e.Workflow, short(e.SHA), e.Unknown)
			continue
		}
		b.attend("%q passed on %s, not on the target. Changed since: %d file(s).", e.Workflow, short(e.SHA), len(e.FilesChanged))
	}
}

func (b *Brief) earlier(ctx context.Context, gh *ghclient.Client, o Options, name, sha string) Earlier {
	e := Earlier{Workflow: clean(name), SHA: sha}
	cmp, err := gh.CompareAll(ctx, o.Org, o.Repo, sha, b.Target)
	if err != nil {
		e.Unknown = "what changed since couldn't be read"
		return e
	}
	if len(cmp.Files) >= maxFiles {
		e.Unknown = "too many files changed since to list"
	}
	for _, f := range cmp.Files {
		e.FilesChanged = append(e.FilesChanged, clean(f.Filename))
	}
	return e
}

func (b *Brief) readChangelog(ctx context.Context, gh *ghclient.Client, o Options, from *ghclient.Tag) {
	text, err := gh.FileAt(ctx, o.Org, o.Repo, "CHANGELOG.md", b.Target)
	if err != nil {
		if ghclient.IsStatus(err, 404) {
			b.attend("There is no CHANGELOG.md, so upgrade steps are unknown.")
		} else {
			b.attend("Unknown: CHANGELOG.md couldn't be read, so upgrade steps are missing here.")
		}
		return
	}
	last := ""
	if from != nil {
		last = from.Name
	}
	var top string
	top, b.Upgrade = upgradeNotes(text, last)
	if top != "" && newer(top, last) {
		b.Version, b.VersionWhy = matchPrefix(top, last), "the newest version in CHANGELOG.md"
	}
	if len(b.Upgrade) > 0 {
		b.attend("CHANGELOG.md has upgrade notes.")
	}
}

// upgradeNotes returns the changelog's newest version and the upgrade sections newer than last.
func upgradeNotes(text, last string) (top string, notes []string) {
	inUpgrade := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			inUpgrade = false
			m := headingRE.FindStringSubmatch(line)
			if m == nil {
				continue // "Unreleased", for one: its changes are in the target too
			}
			if last != "" && !newer(m[1], last) {
				return top, notes
			}
			if top == "" {
				top = m[1]
			}
			continue
		}
		if strings.HasPrefix(line, "### ") {
			inUpgrade = upgradeRE.MatchString(line)
			continue
		}
		if s := clean(line); inUpgrade && s != "" {
			notes = append(notes, s)
		}
	}
	return top, notes
}

func (b *Brief) pickVersion(asked string, tags []ghclient.Tag) {
	if asked != "" {
		b.Version, b.VersionWhy = asked, "you asked for it"
	}
	if b.Version == "" && b.From != "" {
		if m := versionRE.FindStringSubmatch(b.From); m != nil {
			b.Version, b.VersionWhy = b.bump(m)
		}
	}
	if b.Version == "" {
		b.attend("No version could be suggested. Pass --version.")
		return
	}
	for _, t := range tags {
		if t.Name == b.Version {
			b.block("Tag %s already exists.", b.Version)
		}
	}
}

func (b *Brief) bump(m []string) (string, string) {
	level, why := 2, "no features or breaking changes found in the pull requests"
	for _, mg := range b.Merges {
		if breakingRE.MatchString(mg.body) {
			level, why = 0, mg.Label()+" is marked as breaking"
			break
		}
		if level == 2 && featureRE.MatchString(mg.body) {
			level, why = 1, mg.Label()+" adds a feature"
		}
	}
	n := [3]int{}
	for i := range n {
		fmt.Sscan(m[i+2], &n[i])
	}
	if level == 0 && n[0] == 0 {
		level = 1 // before 1.0 a breaking change is a minor release
	}
	n[level]++
	for i := level + 1; i < 3; i++ {
		n[i] = 0
	}
	return fmt.Sprintf("%s%d.%d.%d", m[1], n[0], n[1], n[2]), why
}

func (b *Brief) decide() {
	switch {
	case len(b.Blockers) > 0:
		b.Verdict = Hold
	case len(b.Attention) > 0:
		b.Verdict = YourCall
	default:
		b.Verdict = Go
	}
}

// TagCommand is what the person deciding runs, or "" if the brief says hold.
func (b *Brief) TagCommand() string {
	if b.Verdict == Hold || !versionRE.MatchString(b.Version) {
		return ""
	}
	if b.tagCommand != "" {
		return strings.NewReplacer("{version}", b.Version, "{commit}", b.Target, "{repo}", b.Repo).Replace(b.tagCommand)
	}
	return fmt.Sprintf("git tag -a %s %s -m %q && git push origin %s", b.Version, b.Target, b.Version, b.Version)
}

func pickFrom(tags []ghclient.Tag, asked, target string) (*ghclient.Tag, error) {
	var best *ghclient.Tag
	for i := range tags {
		t := &tags[i]
		if asked != "" {
			if t.Name == asked {
				return t, nil
			}
			continue
		}
		if versionRE.MatchString(t.Name) && t.Commit.SHA != target && (best == nil || newer(t.Name, best.Name)) {
			best = t
		}
	}
	if asked != "" {
		return nil, fmt.Errorf("there is no tag %q", asked)
	}
	return best, nil
}

// newer reports whether version a is higher than b. Anything beats a b that isn't a version.
func newer(a, b string) bool {
	x, y := versionRE.FindStringSubmatch(a), versionRE.FindStringSubmatch(b)
	if x == nil || y == nil {
		return x != nil
	}
	for i := 2; i <= 4; i++ {
		var p, q int
		fmt.Sscan(x[i], &p)
		fmt.Sscan(y[i], &q)
		if p != q {
			return p > q
		}
	}
	return false
}

func matchPrefix(version, like string) string {
	if !versionRE.MatchString(like) {
		return version
	}
	version = strings.TrimPrefix(version, "v")
	if strings.HasPrefix(like, "v") {
		return "v" + version
	}
	return version
}

// untested returns the sentences in which a pull request says something wasn't tried.
func untested(body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		for _, s := range strings.SplitAfter(line, ". ") {
			if untestedRE.MatchString(s) {
				out = append(out, clean(strings.Trim(s, " *-")))
			}
		}
	}
	return unique(out)
}

// clean makes text written by others safe to show on one line: no control or invisible
// characters, and nothing that Markdown would turn into a link, an image or HTML.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case r < 0x20 || (r >= 0x7f && r <= 0x9f), r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e,
			r >= 0x2060 && r <= 0x2069, r == 0xfeff, r >= 0xe0000 && r <= 0xe007f:
			return -1
		}
		return r
	}, s)
	s = strings.NewReplacer("<", "‹", ">", "›", "](", "] (").Replace(strings.TrimSpace(s))
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

func short(sha string) string { return sha[:min(7, len(sha))] }

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
