package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Spec configures a single subprocess invocation.
type Spec struct {
	Dir   string
	Env   []string // Extra KEY=VALUE pairs appended to os.Environ()
	Stdin io.Reader
}

// Result holds captured stdout, stderr, and exit code from a subprocess.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner executes external commands with explicit argv slices (never via a shell).
type Runner interface {
	Run(ctx context.Context, spec Spec, name string, args ...string) (Result, error)
}

// OSRunner executes real OS subprocesses via exec.CommandContext.
type OSRunner struct{}

// Run executes name with args directly via exec.CommandContext.
func (OSRunner) Run(ctx context.Context, spec Spec, name string, args ...string) (Result, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	if len(spec.Env) > 0 {
		cmd.Env = append(os.Environ(), spec.Env...)
	}
	if spec.Stdin != nil {
		cmd.Stdin = spec.Stdin
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	res := Result{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err == nil {
		return res, nil
	}

	cmdDesc := name
	if len(args) > 0 {
		cmdDesc = name + " " + strings.Join(args, " ")
	}
	errDetail := strings.TrimSpace(res.Stderr)
	if len(errDetail) > 300 {
		errDetail = errDetail[:300] + "..."
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		if errDetail != "" {
			return res, fmt.Errorf("%s exited %d: %s (%w)", cmdDesc, res.ExitCode, errDetail, err)
		}
		return res, fmt.Errorf("%s exited %d: %w", cmdDesc, res.ExitCode, err)
	}
	res.ExitCode = -1
	if errDetail != "" {
		return res, fmt.Errorf("%s failed: %s (%w)", cmdDesc, errDetail, err)
	}
	return res, fmt.Errorf("%s failed: %w", cmdDesc, err)
}
