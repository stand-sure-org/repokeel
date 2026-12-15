package output_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/output"
)

func TestExitCodes(t *testing.T) {
	if got := output.CodeFromError(nil); got != output.ExitOK {
		t.Fatalf("nil error code=%d, want %d", got, output.ExitOK)
	}
	if got := output.CodeFromError(errors.New("plain")); got != output.ExitDriftOrFailed {
		t.Fatalf("plain error code=%d, want %d", got, output.ExitDriftOrFailed)
	}
	wrapped := output.WithCode(output.ExitPolicyRefused, errors.New("policy"))
	if got := output.CodeFromError(wrapped); got != output.ExitPolicyRefused {
		t.Fatalf("wrapped code=%d, want %d", got, output.ExitPolicyRefused)
	}
}

func TestWriteJSONAndMarkdownTable(t *testing.T) {
	var buf bytes.Buffer
	if err := output.WriteJSON(&buf, map[string]int{"count": 2}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"count": 2`) {
		t.Fatalf("unexpected JSON: %s", buf.String())
	}

	buf.Reset()
	if err := output.WriteMarkdownTable(&buf, []string{"Repo", "Status"}, [][]string{{"demo", "ok"}}); err != nil {
		t.Fatal(err)
	}
	table := buf.String()
	if !strings.Contains(table, "| Repo | Status |") || !strings.Contains(table, "| demo | ok |") {
		t.Fatalf("unexpected table:\n%s", table)
	}
}
