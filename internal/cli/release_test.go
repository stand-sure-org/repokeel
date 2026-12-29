package cli

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/config"
	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func TestReleaseBriefExitCodes(t *testing.T) {
	runner := &execx.FakeRunner{Handler: func(context.Context, execx.Call) (execx.Result, error) {
		return execx.Result{Stderr: "gh: Not Found (HTTP 404)", ExitCode: 1}, fmt.Errorf("exit 1")
	}}
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"brief"}, output.ExitUsage},
		{[]string{"brief", "no-slash"}, output.ExitUsage},
		{[]string{"brief", "o/../r"}, output.ExitUsage},
		{[]string{"brief", "o/r"}, output.ExitDriftOrFailed},
	} {
		cmd := newReleaseCmdWith(&GlobalFlags{}, runner)
		cmd.SetArgs(c.args)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		if got := output.CodeFromError(cmd.Execute()); got != c.want {
			t.Errorf("%q: exit %d, want %d", c.args, got, c.want)
		}
	}
}

func TestReleaseCriticalPathsPerRepo(t *testing.T) {
	r := config.ReleaseConfig{Repos: map[string]config.RepoReleaseConfig{"O/R": {CriticalPaths: map[string]string{"x": "y"}}}}
	if r.CriticalPaths("o/r")["x"] != "y" || r.CriticalPaths("o/other") != nil {
		t.Error("critical paths must match owner/repo without case, and only that repo")
	}
}
