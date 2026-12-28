package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/keycheck"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func TestKeyCheckOutputAndExitCode(t *testing.T) {
	key := "fake-key-" + strings.Repeat("q", 40) + "WXYZ"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid x-api-key"}}`))
	}))
	defer srv.Close()
	checker := keycheck.Checker{BaseURL: srv.URL, Runner: &execx.FakeRunner{Handler: func(context.Context, execx.Call) (execx.Result, error) {
		return execx.Result{Stdout: key}, nil
	}}}
	for _, asJSON := range []bool{false, true} {
		cmd := newKeyCheckCmdWith(&GlobalFlags{JSON: asJSON}, checker)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs([]string{"MY_KEY"})
		if code := output.CodeFromError(cmd.Execute()); code != 4 {
			t.Fatalf("json=%v: exit code %d, want 4", asJSON, code)
		}
		if strings.Contains(out.String(), "qqqq") || !strings.Contains(out.String(), "WXYZ") {
			t.Fatalf("json=%v: want only the key's ending, got %s", asJSON, out.String())
		}
		if asJSON && !json.Valid(out.Bytes()) {
			t.Fatalf("not pure JSON: %s", out.String())
		}
	}
}

func TestKeyCheckUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"sk-pasted-key"}, {"A", "B"}} {
		cmd := newKeyCheckCmd(&GlobalFlags{})
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		if code := output.CodeFromError(cmd.Execute()); code != output.ExitUsage {
			t.Fatalf("%v: exit code %d, want %d", args, code, output.ExitUsage)
		}
	}
}
