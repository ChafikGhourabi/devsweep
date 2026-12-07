// Package execx runs external commands behind a mockable interface.
package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner runs external commands and locates executables.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	LookPath(name string) (string, error)
}

// OSRunner runs real commands. Zero Timeout means 10 seconds.
type OSRunner struct{ Timeout time.Duration }

// Run executes the command and returns its stdout only.
func (r OSRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	t := r.Timeout
	if t == 0 {
		t = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// Run from a neutral directory with a locked-down environment so results
	// never depend on the caller's project and tools never download anything.
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(),
		"GOTOOLCHAIN=local",
		"COREPACK_ENABLE_NETWORK=0",
		"HOMEBREW_NO_AUTO_UPDATE=1",
		"HOMEBREW_NO_ANALYTICS=1",
		"npm_config_update_notifier=false",
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = 200 * time.Millisecond
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			// Let callers tell a timeout or cancellation from a command failure.
			err = errors.Join(err, ctx.Err())
		}
		return out.Bytes(), err
	}
	return out.Bytes(), nil
}

// LookPath finds name on PATH.
func (OSRunner) LookPath(name string) (string, error) { return exec.LookPath(name) }

// FakeRunner is a test double keyed by "name arg1 arg2".
type FakeRunner struct {
	Out     map[string][]byte
	Err     map[string]error
	Missing map[string]bool
	Calls   []string
}

// Run records the call and returns canned output.
func (f *FakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := strings.Join(append([]string{name}, args...), " ")
	f.Calls = append(f.Calls, key)
	if err, ok := f.Err[key]; ok {
		return f.Out[key], err
	}
	if out, ok := f.Out[key]; ok {
		return out, nil
	}
	return nil, fmt.Errorf("fake: no output for %s", key)
}

// LookPath reports the tool as missing when listed in Missing.
func (f *FakeRunner) LookPath(name string) (string, error) {
	if f.Missing[name] {
		return "", fmt.Errorf("fake: %s not found", name)
	}
	return "/fake/" + name, nil
}
