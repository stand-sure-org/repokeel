package execx

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Call records one invocation made against FakeRunner.
type Call struct {
	Dir   string
	Env   []string
	Stdin string
	Name  string
	Args  []string
}

// FakeRunner is a thread-safe test double for Runner.
type FakeRunner struct {
	mu      sync.Mutex
	Calls   []Call
	Handler func(ctx context.Context, call Call) (Result, error)
}

// Run records the invocation and delegates to Handler.
func (f *FakeRunner) Run(ctx context.Context, spec Spec, name string, args ...string) (Result, error) {
	var stdinStr string
	if spec.Stdin != nil {
		b, _ := io.ReadAll(spec.Stdin)
		stdinStr = string(b)
	}
	call := Call{
		Dir:   spec.Dir,
		Env:   append([]string(nil), spec.Env...),
		Stdin: stdinStr,
		Name:  name,
		Args:  append([]string(nil), args...),
	}
	f.mu.Lock()
	f.Calls = append(f.Calls, call)
	handler := f.Handler
	f.mu.Unlock()

	if handler == nil {
		return Result{ExitCode: 1}, fmt.Errorf("unexpected command: %s %s", name, strings.Join(args, " "))
	}
	return handler(ctx, call)
}

// SnapshotCalls returns a copy of recorded calls safe for concurrent tests.
func (f *FakeRunner) SnapshotCalls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Call, len(f.Calls))
	copy(out, f.Calls)
	return out
}
