// Package busy detects whether the tools behind a rule are currently running.
package busy

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

// Checker checks running processes and listening ports through Runner.
type Checker struct{ Runner execx.Runner }

// Check reports whether any process in s matches a running command line or any
// port in s has a listener. It fails closed: when ps or lsof is missing or
// fails in a way that leaves the answer unknown, the result is busy with the
// reason. lsof exits 1 with empty output when nothing listens, which is not busy;
// any other lsof error, and empty ps output, is busy.
func (c Checker) Check(ctx context.Context, s rules.BusySpec) (bool, string) {
	if len(s.Processes) > 0 {
		if _, err := c.Runner.LookPath("ps"); err != nil {
			return true, "could not check running processes: ps not found"
		}
		out, err := c.Runner.Run(ctx, "ps", "-A", "-o", "args=")
		if err != nil {
			return true, fmt.Sprintf("could not check running processes: %v", err)
		}
		if strings.TrimSpace(string(out)) == "" {
			return true, "could not check running processes: empty output"
		}
		lines := strings.Split(string(out), "\n")
		for _, p := range s.Processes {
			if p == "" {
				continue
			}
			for _, l := range lines {
				if strings.Contains(l, p) {
					return true, fmt.Sprintf("process matching %q is running", p)
				}
			}
		}
	}
	if len(s.Ports) > 0 {
		if _, err := c.Runner.LookPath("lsof"); err != nil {
			return true, fmt.Sprintf("could not check port %d: lsof not found", s.Ports[0])
		}
		for _, port := range s.Ports {
			out, err := c.Runner.Run(ctx, "lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-t")
			listening := strings.TrimSpace(string(out)) != ""
			if err != nil {
				// Only a normal non-zero exit with no output means nothing
				// listens; a timeout, a start failure or any other error is
				// undecidable, so busy.
				var ee *exec.ExitError
				if listening || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || !errors.As(err, &ee) {
					return true, fmt.Sprintf("could not check port %d: %v", port, err)
				}
				continue
			}
			if err == nil && listening {
				return true, fmt.Sprintf("port %d is in use", port)
			}
		}
	}
	return false, ""
}
