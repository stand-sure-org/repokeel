package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/cli"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func runCLI(stdin string, args ...string) (string, error) {
	cmd := cli.NewRootCmd()
	var out bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestSpecGuardBlocksInputItCannotRead(t *testing.T) {
	// Exit code 2 is what makes Claude Code block the edit.
	for _, in := range []string{"", "{", `{"tool_name":"write_file","tool_input":{"path":"x"}}`} {
		if _, err := runCLI(in, "spec-guard"); output.CodeFromError(err) != 2 {
			t.Errorf("input %q: exit code %d, want 2", in, output.CodeFromError(err))
		}
	}
}

func TestSpecGuardIgnoresBrokenConfig(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfg, []byte("org: [unclosed"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REPOKEEL_CONFIG", cfg)
	out, err := runCLI(`{"tool_name":"Write","tool_input":{"file_path":"/x/README.md","content":""}}`, "spec-guard")
	if err != nil || out != "" {
		t.Errorf("out=%q err=%v, want silence", out, err)
	}
}

func TestSpecGuardPrintSettings(t *testing.T) {
	out, err := runCLI("", "spec-guard", "--print-settings", "--command", "/opt/repokeel", "--root", "/work/widgets")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"Edit(//work/widgets/.specify/**)"`, `"Write(//work/widgets/specs/**)"`, `"/opt/repokeel"`, `"onFailure": "block"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	for _, root := range []string{"relative", "/", "/work/*"} {
		if _, err := runCLI("", "spec-guard", "--print-settings", "--root", root); output.CodeFromError(err) != output.ExitUsage {
			t.Errorf("root %q: err=%v, want a usage error", root, err)
		}
	}
}

func TestSpecGuardStagedNeverFailsTheCommit(t *testing.T) {
	// Outside any repository the check can't run; it must still exit 0.
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	t.Chdir(t.TempDir())
	if _, err := runCLI("", "spec-guard", "--staged"); err != nil {
		t.Fatalf("--staged returned %v, want success", err)
	}
}
