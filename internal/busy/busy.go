// Package busy detects whether the tools behind a rule are currently running.
package busy

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

// Checker checks running processes and listening ports through Runner.
type Checker struct{ Runner execx.Runner }

// Check reports whether any process in s matches a running command line or any
// port in s has a listener. A missing ps or lsof means that part is not busy.
func (c Checker) Check(ctx context.Context, s rules.BusySpec) (bool, string) {
	if len(s.Processes) > 0 {
		if _, err := c.Runner.LookPath("ps"); err == nil {
			if out, err := c.Runner.Run(ctx, "ps", "-A", "-o", "args="); err == nil {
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
		}
	}
	if len(s.Ports) > 0 {
		if _, err := c.Runner.LookPath("lsof"); err == nil {
			for _, port := range s.Ports {
				out, err := c.Runner.Run(ctx, "lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-t")
				if err == nil && strings.TrimSpace(string(out)) != "" {
					return true, fmt.Sprintf("port %d is in use", port)
				}
			}
		}
	}
	return false, ""
}
