package keycheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

// Built at run time so secret scanners never see a key-shaped literal.
var fakeKey = "fake-key-" + strings.Repeat("q", 40) + "WXYZ"

func fnox(stdout, stderr string, err error) *execx.FakeRunner {
	return &execx.FakeRunner{Handler: func(context.Context, execx.Call) (execx.Result, error) {
		return execx.Result{Stdout: stdout, Stderr: stderr}, err
	}}
}

type step struct {
	status int
	body   string
}

const modelList = `{"data":[{"id":"model-x"}]}`

func apiErr(msg string) string {
	b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"message": msg}})
	return string(b)
}

// api serves the given steps by path; a path with no step fails the test.
func api(t *testing.T, steps map[string]step) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := steps[r.URL.Path]
		if !ok {
			t.Errorf("unexpected call to %s", r.URL.Path)
			return
		}
		if got := r.Header.Get("x-api-key"); got != fakeKey {
			t.Errorf("the key was not sent")
		}
		w.Header().Set("anthropic-workspace-id", "wrkspc_example")
		w.Header().Set("anthropic-organization-id", "org-example")
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(s.body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func mustNotLeak(t *testing.T, res Result) {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), fakeKey[:len(fakeKey)-4]) || strings.Contains(string(b), fakeKey[:9]) {
		t.Fatalf("the result holds more than the key's ending: %s", b)
	}
}

func TestCheckCauses(t *testing.T) {
	const models, count, messages = "/v1/models", "/v1/messages/count_tokens", "/v1/messages"
	ok := step{200, modelList}
	limit := "You have reached your specified workspace API usage limits. You will regain access on 2030-01-01 at 00:00 UTC."
	tests := []struct {
		name  string
		paid  bool
		steps map[string]step
		want  Cause
		exit  int
	}{
		{"works", false, map[string]step{models: ok, count: {200, `{}`}}, CauseOK, 0},
		{"works, paid", true, map[string]step{models: ok, count: {200, `{}`}, messages: {200, `{}`}}, CauseOK, 0},
		{"rejected", false, map[string]step{models: {401, apiErr("invalid x-api-key")}}, CauseRejected, 4},
		{"forbidden", false, map[string]step{models: {403, apiErr("no")}}, CauseRejected, 4},
		{"usage limit", false, map[string]step{models: ok, count: {400, apiErr(limit)}}, CauseUsageLimit, 5},
		{"no credit, seen only when paid", true, map[string]step{models: ok, count: {200, `{}`}, messages: {400, apiErr("Your credit balance is too low")}}, CauseNoCredit, 7},
		{"rate limited", false, map[string]step{models: {429, apiErr("slow down")}}, CauseRateLimited, 8},
		{"overloaded", false, map[string]step{models: ok, count: {529, apiErr("overloaded")}}, CauseUnavailable, 9},
		{"error page", false, map[string]step{models: {502, "<html>"}}, CauseUnavailable, 9},
		{"other refusal", false, map[string]step{models: ok, count: {400, apiErr("odd")}}, CauseOther, 1},
		{"no models", false, map[string]step{models: {200, `{"data":[]}`}}, CauseOther, 1},
		{"the API echoes the key", false, map[string]step{models: {401, apiErr("bad key " + fakeKey)}}, CauseRejected, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := Checker{Runner: fnox(fakeKey+"\n", "", nil), BaseURL: api(t, tt.steps).URL}.Check(context.Background(), "MY_KEY", tt.paid)
			if res.Cause != tt.want || res.Cause.ExitCode() != tt.exit || res.Text == "" {
				t.Fatalf("got %+v (exit %d), want %s (exit %d)", res, res.Cause.ExitCode(), tt.want, tt.exit)
			}
			if res.KeyEnding != "WXYZ" || res.Source != "fnox" || res.Workspace != "wrkspc_example" || res.Organization != "org-example" {
				t.Fatalf("details missing: %+v", res)
			}
			if res.PaidTested != tt.paid {
				t.Fatalf("PaidTested = %v", res.PaidTested)
			}
			mustNotLeak(t, res)
		})
	}
}

func TestExitCodesAreDistinctAndAvoidPolicyCode(t *testing.T) {
	seen := map[int]Cause{}
	for c, o := range outcomes {
		if o.exit == 2 || o.exit == 6 {
			t.Errorf("%s uses exit code %d, which means something else in repokeel", c, o.exit)
		}
		if other, dup := seen[o.exit]; dup {
			t.Errorf("%s and %s share exit code %d", c, other, o.exit)
		}
		seen[o.exit] = c
	}
}

func TestKeySources(t *testing.T) {
	srv := api(t, map[string]step{"/v1/models": {200, modelList}, "/v1/messages/count_tokens": {200, `{}`}})
	broken := fnox("", "secret not found\nmore", errors.New("exit 1"))

	res := Checker{Runner: broken, Getenv: func(string) string { return fakeKey }, BaseURL: srv.URL}.Check(context.Background(), "MY_KEY", false)
	if res.Cause != CauseOK || res.Source != "environment" || res.FnoxMessage != "secret not found" {
		t.Fatalf("environment fallback: %+v", res)
	}
	if got := broken.SnapshotCalls()[0]; got.Name != "fnox" || strings.Join(got.Args, " ") != "get MY_KEY" {
		t.Fatalf("fnox call: %+v", got)
	}

	res = Checker{Runner: broken, Getenv: func(string) string { return "" }, BaseURL: "http://unused.invalid"}.Check(context.Background(), "MY_KEY", false)
	if res.Cause != CauseMissing || res.FnoxMessage != "secret not found" {
		t.Fatalf("missing key: %+v", res)
	}
}

func TestShortKeyShowsNoEnding(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	res := Checker{Runner: fnox("hunter2", "", nil), BaseURL: srv.URL}.Check(context.Background(), "MY_KEY", false)
	if res.KeyEnding != "" || res.Cause != CauseRejected {
		t.Fatalf("got %+v", res)
	}
}

func TestNetworkErrorIsUnavailableAndDoesNotLeak(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	res := Checker{Runner: fnox(fakeKey, "", nil), BaseURL: srv.URL}.Check(context.Background(), "MY_KEY", false)
	if res.Cause != CauseUnavailable || res.APIMessage == "" {
		t.Fatalf("got %+v", res)
	}
	mustNotLeak(t, res)
}

func TestMalformedKeyIsRejectedWithoutBeingSent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a malformed key was sent") }))
	defer srv.Close()
	for name, sep := range map[string]string{"line break": "\n", "space": " ", "tab": "\t", "control": "\x01", "not ASCII": "\u00e9"} {
		t.Run(name, func(t *testing.T) {
			res := Checker{Runner: fnox(fakeKey[:20]+sep+fakeKey[20:], "", nil), BaseURL: srv.URL}.Check(context.Background(), "MY_KEY", false)
			if res.Cause != CauseRejected || !strings.Contains(res.Text, "not sent") {
				t.Fatalf("got %+v", res)
			}
			mustNotLeak(t, res)
		})
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the key was sent to another host") }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	if res := (Checker{Runner: fnox(fakeKey, "", nil), BaseURL: srv.URL}).Check(context.Background(), "MY_KEY", false); res.Cause != CauseOther {
		t.Fatalf("got %+v", res)
	}
}

func TestValidateNameNeverEchoesTheValue(t *testing.T) {
	for _, bad := range []string{"", "--help", "a b", "sk-" + fakeKey} {
		err := ValidateName(bad)
		if err == nil || (bad != "" && strings.Contains(err.Error(), bad)) {
			t.Errorf("a bad name gave %v", err)
		}
	}
	if err := ValidateName("ANTHROPIC_API_KEY"); err != nil {
		t.Error(err)
	}
}

func TestCleanDropsTerminalEscapes(t *testing.T) {
	if got := clean("a\x1b[31mb\nc"); strings.ContainsAny(got, "\x1b\n") {
		t.Fatalf("got %q", got)
	}
}
