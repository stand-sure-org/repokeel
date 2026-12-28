// Package keycheck says why an Anthropic API key does or doesn't work.
package keycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

// Cause is the outcome of a check.
type Cause string

const (
	CauseOK          Cause = "ok"
	CauseMissing     Cause = "key_missing"
	CauseRejected    Cause = "key_rejected"
	CauseUsageLimit  Cause = "usage_limit"
	CauseNoCredit    Cause = "no_credit"
	CauseRateLimited Cause = "rate_limited"
	CauseUnavailable Cause = "unavailable"
	CauseOther       Cause = "other"
)

type outcome struct {
	exit int
	text string
}

// Exit code 6 is left out: it means "refused by policy" across repokeel.
var outcomes = map[Cause]outcome{
	CauseOK:          {0, "The key works."},
	CauseOther:       {1, "The API refused the request for another reason."},
	CauseMissing:     {3, "No key found under that name."},
	CauseRejected:    {4, "The API rejected the key: it is wrong, disabled, expired or not allowed."},
	CauseUsageLimit:  {5, "A usage limit is reached. The key itself is fine; raise the limit or wait."},
	CauseNoCredit:    {7, "The credit balance is too low. The key itself is fine; add credit."},
	CauseRateLimited: {8, "Rate limited right now. The key itself is fine; try again shortly."},
	CauseUnavailable: {9, "Could not reach the API, or it is having trouble."},
}

// ExitCode is the process exit code for the cause.
func (c Cause) ExitCode() int { return outcomes[c].exit }

// Text is a one-line explanation.
func (c Cause) Text() string { return outcomes[c].text }

// Result never holds the key, only its last 4 characters.
type Result struct {
	Cause        Cause  `json:"cause"`
	Text         string `json:"text"`
	Secret       string `json:"secret"`
	Source       string `json:"source,omitempty"`
	KeyEnding    string `json:"key_ending,omitempty"`
	Workspace    string `json:"workspace_id,omitempty"`
	Organization string `json:"organization_id,omitempty"`
	APIMessage   string `json:"api_message,omitempty"`
	FnoxMessage  string `json:"fnox_message,omitempty"`
	// PaidTested is true when a real message was sent, not only free calls.
	PaidTested bool `json:"paid_tested"`
}

const (
	defaultBaseURL = "https://api.anthropic.com"
	fnoxTimeout    = 60 * time.Second
	callTimeout    = 20 * time.Second
	maxReplyBytes  = 1 << 20
	maxMessage     = 300
	minKeyForHint  = 32
)

// secretName is a plain identifier: it can't be read as a flag, or be a pasted key.
var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateName rejects anything that is not an environment-style name. The error never echoes the
// value, since the likely mistake is pasting the key itself.
func ValidateName(name string) error {
	if !secretName.MatchString(name) {
		return errors.New("pass the secret's name (letters, digits and underscores), not the key")
	}
	return nil
}

// Checker reads a key and tests it. The zero value uses fnox, the environment and the live API.
type Checker struct {
	Runner  execx.Runner
	Getenv  func(string) string
	BaseURL string
}

// Check tests the key stored under name. All calls are free unless paid is set, which also sends a
// 1-token message.
func (c Checker) Check(ctx context.Context, name string, paid bool) Result {
	res := Result{Secret: name}
	key, source, fnoxMessage := c.readKey(ctx, name)
	// Kept even when the environment had a key: that key may be a stale one hiding an fnox failure.
	res.FnoxMessage = fnoxMessage
	if key == "" {
		return res.finish(CauseMissing)
	}
	res.Source = source
	if len(key) >= minKeyForHint {
		res.KeyEnding = key[len(key)-4:]
	}

	if strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		res = res.finish(CauseRejected)
		res.Text = "The stored value can't be a key: it contains a line break, space or other invalid character. It was not sent."
		return res
	}

	r := c.call(ctx, key, http.MethodGet, "/v1/models?limit=1", nil)
	res.note(r)
	if r.status != http.StatusOK {
		return res.finish(classify(r))
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(r.body, &models); err != nil || len(models.Data) == 0 {
		res.APIMessage = "the model list was empty or unreadable"
		return res.finish(CauseOther)
	}

	// Assumes the first listed model accepts token counts; one that doesn't would show as "other".
	// Listing models works even when a usage limit blocks everything else; counting tokens does not.
	ask := map[string]any{
		"model":    models.Data[0].ID,
		"messages": []map[string]string{{"role": "user", "content": "ping"}},
	}
	r = c.call(ctx, key, http.MethodPost, "/v1/messages/count_tokens", ask)
	res.note(r)
	if r.status == http.StatusOK && paid {
		ask["max_tokens"] = 1
		r = c.call(ctx, key, http.MethodPost, "/v1/messages", ask)
		res.note(r)
		res.PaidTested = true
	}
	return res.finish(classify(r))
}

func (r Result) finish(cause Cause) Result {
	r.Cause, r.Text = cause, cause.Text()
	return r
}

func (r *Result) note(rep reply) {
	r.APIMessage = rep.message
	if rep.workspace != "" {
		r.Workspace = rep.workspace
	}
	if rep.organization != "" {
		r.Organization = rep.organization
	}
}

func (c Checker) readKey(ctx context.Context, name string) (key, source, fnoxMessage string) {
	runner := c.Runner
	if runner == nil {
		runner = execx.OSRunner{}
	}
	fctx, cancel := context.WithTimeout(ctx, fnoxTimeout)
	defer cancel()
	out, err := runner.Run(fctx, execx.Spec{}, "fnox", "get", name)
	if v := strings.TrimSpace(out.Stdout); err == nil && v != "" {
		return v, "fnox", ""
	}
	getenv := c.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	switch line, _, _ := strings.Cut(strings.TrimSpace(out.Stderr), "\n"); {
	case line != "":
		fnoxMessage = clean(line)
	case err != nil:
		fnoxMessage = clean(err.Error())
	default:
		fnoxMessage = "returned nothing"
	}
	return strings.TrimSpace(getenv(name)), "environment", fnoxMessage
}

type reply struct {
	status                           int // 0 when there was no HTTP reply
	body                             []byte
	message, workspace, organization string
}

func (c Checker) call(ctx context.Context, key, method, path string, body any) reply {
	base := c.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	// The key must not show up in any message, whatever the API or the HTTP library says.
	safe := func(s string) string { return clean(strings.ReplaceAll(s, key, "[key]")) }

	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return reply{message: safe(err.Error())}
		}
		payload = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, base+path, payload)
	if err != nil {
		return reply{message: safe(err.Error())}
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")

	// Never follow a redirect: Go would send the x-api-key header along to the new host.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return reply{message: safe(err.Error())}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return reply{message: safe(err.Error())}
	}

	r := reply{
		status:       resp.StatusCode,
		body:         raw,
		workspace:    safe(resp.Header.Get("anthropic-workspace-id")),
		organization: safe(resp.Header.Get("anthropic-organization-id")),
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			r.message = safe(e.Error.Message)
		} else {
			r.message = fmt.Sprintf("HTTP %d with no readable error", resp.StatusCode)
		}
	}
	return r
}

func classify(r reply) Cause {
	msg := strings.ToLower(r.message)
	switch {
	case r.status == http.StatusOK:
		return CauseOK
	case r.status == 0:
		return CauseUnavailable
	// Limits and credit arrive as a plain 400, so the text decides before the status does.
	case strings.Contains(msg, "usage limits"):
		return CauseUsageLimit
	case strings.Contains(msg, "credit balance"):
		return CauseNoCredit
	case r.status == http.StatusUnauthorized, r.status == http.StatusForbidden:
		return CauseRejected
	case r.status == http.StatusTooManyRequests:
		return CauseRateLimited
	case r.status == http.StatusRequestTimeout, r.status >= 500:
		return CauseUnavailable
	default:
		return CauseOther
	}
}

// clean drops control characters (terminal escapes) and shortens outside text.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxMessage {
		s = string(r[:maxMessage]) + "..."
	}
	return strings.TrimSpace(s)
}
