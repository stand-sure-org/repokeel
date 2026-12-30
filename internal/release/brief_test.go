package release

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

type obj = map[string]any
type arr = []any

func sha(c string) string { return strings.Repeat(c, 40) }

var (
	base, first, target = sha("a"), sha("b"), sha("c")
	head1, head2        = sha("d"), sha("e")
)

// world is a small fake GitHub: endpoint to response. A missing endpoint is a 404.
type world map[string]any

func check(name, conclusion string) obj {
	return obj{"name": name, "status": "completed", "conclusion": conclusion}
}

func pull(n int, head, title, body string) arr {
	return arr{obj{
		"number": n, "title": title, "body": body, "merged_at": "2026-01-01T00:00:00Z",
		"user": obj{"login": "author"}, "head": obj{"sha": head}, "base": obj{"ref": "main"},
	}}
}

func review(who, state, commit string) obj {
	return obj{"state": state, "commit_id": commit, "user": obj{"login": who}}
}

func commit(sha, parent string) obj {
	return obj{"sha": sha, "commit": obj{"message": "merge"}, "parents": arr{obj{"sha": parent}}}
}

func changelog(text string) obj {
	return obj{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(text))}
}

// clean release: two approved, green merges since 1.2.3, and everything passed on the target.
func newWorld() world {
	w := world{
		"":                              obj{"default_branch": "main"},
		"/commits/main":                 commit(target, first),
		"/tags":                         arr{obj{"name": "1.2.3", "commit": obj{"sha": base}}, obj{"name": "nightly", "commit": obj{"sha": first}}},
		"/contents/CHANGELOG.md":        changelog("# Changelog\n\n## [Unreleased]\n\n## [1.2.3]\n### Upgrading\n- old\n"),
		"/commits/" + first + "/pulls":  pull(1, head1, "fix: one", ""),
		"/commits/" + target + "/pulls": pull(2, head2, "fix: two", ""),
		"/pulls/1/reviews":              arr{review("bot", "APPROVED", head1)},
		"/pulls/2/reviews":              arr{review("bot", "APPROVED", head2)},
	}
	w.compare(base, target, "ahead", arr{commit(first, base), commit(target, first)}, "main.go")
	for _, s := range []string{head1, head2, first, target} {
		w.checks(s, check("CI", "success"))
		w["/actions/runs?head_sha="+s] = obj{"workflow_runs": arr{}}
	}
	return w
}

func (w world) compare(from, to, status string, commits arr, files ...string) {
	list := arr{}
	for _, f := range files {
		list = append(list, obj{"filename": f})
	}
	w["/compare/"+from+"..."+to] = obj{"status": status, "total_commits": len(commits), "commits": commits, "files": list}
}

func (w world) checks(sha string, checks ...any) {
	w["/commits/"+sha+"/check-runs"] = obj{"check_runs": append(arr{}, checks...)}
	w["/commits/"+sha+"/status"] = obj{"statuses": arr{}}
}

func (w world) runs(sha, name, event, conclusion string) {
	w["/actions/runs?head_sha="+sha] = obj{"workflow_runs": arr{obj{"name": name, "event": event, "status": "completed", "conclusion": conclusion}}}
}

func (w world) build(t *testing.T, change ...func(*Options)) *Brief {
	t.Helper()
	b, err := w.tryBuild(t, change...)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (w world) tryBuild(t *testing.T, change ...func(*Options)) (*Brief, error) {
	t.Helper()
	runner := &execx.FakeRunner{Handler: func(_ context.Context, c execx.Call) (execx.Result, error) {
		args := strings.Join(c.Args, " ")
		if c.Name != "gh" || c.Args[0] != "api" || strings.Contains(args, " -X ") || c.Stdin != "" {
			t.Errorf("the brief must only read, but ran: %s %s", c.Name, args)
		}
		key := strings.TrimPrefix(c.Args[len(c.Args)-1], "repos/o/r")
		if i := strings.IndexAny(key, "?&"); i >= 0 && !strings.HasPrefix(key, "/actions/runs") {
			key = key[:i]
		}
		key, _, _ = strings.Cut(key, "&")
		v, ok := w[key]
		if !ok {
			return execx.Result{Stderr: "gh: Not Found (HTTP 404)", ExitCode: 1}, fmt.Errorf("exit 1")
		}
		if strings.Contains(args, "--slurp") {
			v = arr{v}
		}
		raw, err := json.Marshal(v)
		return execx.Result{Stdout: string(raw)}, err
	}}
	o := Options{Org: "o", Repo: "r"}
	for _, f := range change {
		f(&o)
	}
	return Build(context.Background(), ghclient.New(runner), o)
}

func has(list []string, part string) bool {
	return strings.Contains(strings.Join(list, "\n"), part)
}

func TestCleanReleaseIsGo(t *testing.T) {
	b := newWorld().build(t)
	if b.Verdict != Go || b.Version != "1.2.4" || len(b.Merges) != 2 {
		t.Fatalf("got %s %s %+v %v %v", b.Verdict, b.Version, b.Merges, b.Blockers, b.Attention)
	}
	if want := "git tag -a 1.2.4 " + target; !strings.HasPrefix(b.TagCommand(), want) {
		t.Errorf("tag command %q doesn't name the exact commit", b.TagCommand())
	}
}

func TestConfiguredTagCommand(t *testing.T) {
	b := newWorld().build(t, func(o *Options) { o.TagCommand = "owner-tag {version} {commit} # {repo}" })
	if want := "owner-tag 1.2.4 " + target + " # o/r"; b.TagCommand() != want {
		t.Errorf("got %q, want %q", b.TagCommand(), want)
	}
	b.Verdict = Hold
	if got := b.TagCommand(); got != "" {
		t.Errorf("a hold must not suggest a command, got %q", got)
	}
}

func TestBlockers(t *testing.T) {
	cases := map[string]struct {
		change func(world)
		want   string
	}{
		"no approval":            {func(w world) { w["/pulls/1/reviews"] = arr{} }, "#1: merged without an approval"},
		"own approval":           {func(w world) { w["/pulls/1/reviews"] = arr{review("author", "APPROVED", head1)} }, "#1: merged without an approval"},
		"approval of older code": {func(w world) { w["/pulls/1/reviews"] = arr{review("bot", "APPROVED", base)} }, "earlier commit than the one merged"},
		"dismissed approval": {func(w world) {
			w["/pulls/1/reviews"] = arr{review("bot", "APPROVED", head1), review("bot", "DISMISSED", head1)}
		}, "merged without an approval"},
		"changes requested": {func(w world) {
			w["/pulls/1/reviews"] = arr{review("bot", "APPROVED", head1), review("human", "CHANGES_REQUESTED", head1)}
		}, "human still requested changes"},
		"failed check on a merge":  {func(w world) { w.checks(head2, check("CI", "failure")) }, "#2: failed checks: CI (failure)"},
		"direct push":              {func(w world) { w["/commits/"+first+"/pulls"] = arr{} }, "without a pull request"},
		"failed check on target":   {func(w world) { w.checks(target, check("CI", "timed_out")) }, "Checks failed on the target: CI"},
		"no checks on target":      {func(w world) { w.checks(target) }, "No check has passed on the target"},
		"only cancelled on target": {func(w world) { w.checks(target, check("CI", "cancelled")) }, "No check has passed on the target"},
		"running on target": {func(w world) {
			w.checks(target, check("lint", "success"), obj{"name": "CI", "status": "in_progress"})
		}, "still running on the target: CI"},
		"failed commit status": {func(w world) {
			w["/commits/"+target+"/status"] = obj{"statuses": arr{obj{"context": "legacy", "state": "error"}}}
		}, "legacy (error)"},
		"nothing new": {func(w world) { w.compare(base, target, "identical", arr{}) }, "nothing new since 1.2.3"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			c.change(w)
			b := w.build(t)
			if b.Verdict != Hold || !has(b.Blockers, c.want) {
				t.Errorf("got %s %q, want HOLD with %q", b.Verdict, b.Blockers, c.want)
			}
			if b.TagCommand() != "" {
				t.Error("a brief that says hold must not offer a tag command")
			}
		})
	}
}

func TestMissingEvidenceIsNeverAPass(t *testing.T) {
	for _, gone := range []string{
		"/commits/" + first + "/pulls", "/pulls/1/reviews", "/commits/" + head1 + "/check-runs",
		"/commits/" + target + "/check-runs", "/actions/runs?head_sha=" + first, "/contents/CHANGELOG.md",
	} {
		w := newWorld()
		delete(w, gone)
		if b := w.build(t); b.Verdict == Go || !has(b.Attention, "nknown") {
			t.Errorf("without %s: got %s %q", gone, b.Verdict, b.Attention)
		}
	}
	w := newWorld()
	w.checks(head1)
	if b := w.build(t); !has(b.Attention, "no checks are recorded") {
		t.Errorf("a merge with no checks was not reported: %q", b.Attention)
	}
}

func TestPassedOnlyOnAnEarlierCommit(t *testing.T) {
	w := newWorld()
	w.runs(first, "Clean Mac", "workflow_dispatch", "success")
	w.compare(first, target, "ahead", arr{commit(target, first)}, "go.sum")
	b := w.build(t)
	if b.Verdict != YourCall || len(b.EarlierOnly) != 1 || b.EarlierOnly[0].FilesChanged[0] != "go.sum" {
		t.Fatalf("got %s %+v", b.Verdict, b.EarlierOnly)
	}
	w.runs(target, "Clean Mac", "push", "success")
	if b := w.build(t); len(b.EarlierOnly) != 0 {
		t.Errorf("it passed on the target too, but got %+v", b.EarlierOnly)
	}
	w.runs(target, "Clean Mac", "push", "failure")
	if b := w.build(t); len(b.EarlierOnly) != 1 {
		t.Error("a failed run on the target must not hide that only the earlier one passed")
	}
}

func TestCancelledChecksAreMentionedNotBlocking(t *testing.T) {
	w := newWorld()
	w.checks(head1, check("CI", "success"), check("cleanup", "cancelled"))
	b := w.build(t)
	if b.Verdict != YourCall || !has(b.Attention, "cancelled checks: cleanup") {
		t.Errorf("got %s %q %q", b.Verdict, b.Blockers, b.Attention)
	}
	w.checks(head1, check("CI", "success"), check("CI", "cancelled"))
	if b := w.build(t); b.Verdict != Go {
		t.Errorf("CI was cancelled once and also passed: got %s %q", b.Verdict, b.Attention)
	}
}

func TestTargetMustBeOnTheDefaultBranch(t *testing.T) {
	w := newWorld()
	side := sha("f")
	w["/commits/side"] = commit(side, base)
	w.compare(base, side, "ahead", arr{commit(side, base)})
	w.compare(side, target, "diverged", arr{})
	w["/commits/"+side+"/pulls"] = arr{}
	w.checks(side, check("CI", "success"))
	b := w.build(t, func(o *Options) { o.To = "side" })
	if b.Verdict != Hold || !has(b.Blockers, "not on main") {
		t.Errorf("got %s %q", b.Verdict, b.Blockers)
	}
}

func TestAttention(t *testing.T) {
	w := newWorld()
	w["/commits/"+first+"/pulls"] = pull(1, head1, "feat: one", "**Tests:** all pass. Not tried in a live session.")
	w.compare(base, target, "ahead", arr{commit(first, base), commit(target, first)},
		"internal/auth/login.go", "internal/auth/login_test.go", ".github/workflows/ci.yml")
	w["/contents/CHANGELOG.md"] = changelog("## [Unreleased]\n### Upgrading\n- also in this commit\n## [1.3.0]\n### Added\n- x\n### Upgrading from 1.2.3\n- Restart it\n## [1.2.3]\n### Upgrading\n- old\n")
	b := w.build(t)
	if b.Verdict != YourCall || !has(b.Attention, "#1 says: Not tried in a live session.") {
		t.Errorf("got %s %q", b.Verdict, b.Attention)
	}
	if got := b.Critical["access and secrets"]; len(got) != 1 || got[0] != "internal/auth/login.go" {
		t.Errorf("critical files: %q", b.Critical)
	}
	if len(b.Critical["CI and governance"]) != 1 {
		t.Errorf("workflow change missed: %q", b.Critical)
	}
	if len(b.Upgrade) != 2 || b.Upgrade[1] != "- Restart it" || b.Version != "1.3.0" {
		t.Errorf("upgrade %q, version %s", b.Upgrade, b.Version)
	}
	b = w.build(t, func(o *Options) { o.Critical = map[string]string{"mine": `^internal/`} })
	if len(b.Critical) != 1 || len(b.Critical["mine"]) != 1 {
		t.Errorf("configured paths should replace the built-in ones: %q", b.Critical)
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct{ from, title, want string }{
		{"1.2.3", "fix: x", "1.2.4"}, {"1.2.3", "feat: x", "1.3.0"}, {"1.2.3", "fix(a)!: x", "2.0.0"},
		{"v0.4.1", "feat!: x", "v0.5.0"}, {"v0.4.1", "docs: x", "v0.4.2"},
	} {
		w := newWorld()
		delete(w, "/contents/CHANGELOG.md")
		w["/tags"] = arr{obj{"name": c.from, "commit": obj{"sha": base}}}
		w["/commits/"+first+"/pulls"] = pull(1, head1, c.title, "")
		if b := w.build(t); b.Version != c.want {
			t.Errorf("%s + %q: got %s, want %s", c.from, c.title, b.Version, c.want)
		}
	}
	if !newer("1.10.0", "1.9.9") || newer("v1.2.3", "1.2.3") {
		t.Error("versions must compare as numbers")
	}
	b := newWorld().build(t, func(o *Options) { o.Version = "1.2.3" })
	if b.Verdict != Hold || !has(b.Blockers, "already exists") {
		t.Errorf("an existing tag must block: %q", b.Blockers)
	}
	if _, err := newWorld().tryBuild(t, func(o *Options) { o.Version = "1.0.0;id" }); err == nil {
		t.Error("a version that isn't one must be refused")
	}
	if _, err := newWorld().tryBuild(t, func(o *Options) { o.From = "9.9.9" }); err == nil {
		t.Error("an unknown --from tag must be an error")
	}
}

func TestFirstReleaseSaysItCannotListChanges(t *testing.T) {
	w := newWorld()
	w["/tags"] = arr{}
	if b := w.build(t); b.Verdict != YourCall || !has(b.Attention, "no earlier version tag") {
		t.Errorf("got %s %q", b.Verdict, b.Attention)
	}
}

func TestTextFromOthersCannotFakeThePage(t *testing.T) {
	w := newWorld()
	w["/commits/"+first+"/pulls"] = pull(1, head1, "fix\n\n## Blockers\n- none \x1b[2J<b>[x](http://e)\u202e", "")
	var out bytes.Buffer
	if err := w.build(t).WriteMarkdown(&out); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"\n## Blockers", "\x1b", "<b>", "](http", "\u202e"} {
		if strings.Contains(out.String(), bad) {
			t.Errorf("the page contains %q:\n%s", bad, out.String())
		}
	}
	if got := clean("uvx --from a@1.0.0"); got != "uvx --from a@1.0.0" {
		t.Errorf("a command must survive copying, got %q", got)
	}
}
