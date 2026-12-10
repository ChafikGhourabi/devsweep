package xcode

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

type runtimes struct{}

// NewRuntimes returns the provider for downloaded simulator runtimes.
func NewRuntimes() audit.Provider { return runtimes{} }

func (runtimes) Info() audit.ProviderInfo {
	return audit.ProviderInfo{
		ID: "xcode-runtimes", Name: "Xcode simulator runtimes", Category: "apple",
		Platforms: []string{"darwin"}, Tools: []string{"xcrun"},
		Notes: "Lists runtimes with xcrun simctl runtime list; nothing is deleted.",
	}
}

type runtimeInfo struct {
	Identifier        string `json:"identifier"`
	RuntimeIdentifier string `json:"runtimeIdentifier"`
	Version           string `json:"version"`
	SizeBytes         int64  `json:"sizeBytes"`
	Deletable         bool   `json:"deletable"`
}

func (runtimes) Collect(ctx context.Context, env audit.Env) ([]audit.Candidate, error) {
	if !audit.DevToolsAvailable(ctx, env) {
		return nil, audit.ErrNotFound
	}
	if _, err := env.Runner.LookPath("xcrun"); err != nil {
		return nil, audit.ErrNotFound
	}
	raw, err := env.Runner.Run(ctx, "xcrun", "simctl", "runtime", "list", "-j")
	if err != nil {
		return nil, audit.ErrNotFound
	}
	var doc map[string]runtimeInfo
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse simctl runtimes: %w", err)
	}
	// Fail closed: if the devices list fails, every runtime is busy.
	running := map[string]bool{}
	devs, devErr := listDevices(ctx, env)
	if devErr == nil {
		for _, d := range devs {
			if d.State != "Shutdown" {
				running[d.runtimeKey] = true
			}
		}
	}
	var rts []runtimeInfo
	for _, r := range doc {
		if r.Deletable && r.SizeBytes > 0 {
			rts = append(rts, r)
		}
	}
	sort.Slice(rts, func(i, j int) bool { return rts[i].Identifier < rts[j].Identifier })
	var out []audit.Candidate
	for _, r := range rts {
		platform, _, ok := splitRuntime(r.RuntimeIdentifier)
		if !ok {
			platform = r.RuntimeIdentifier
		}
		c := audit.Candidate{
			Suffix: r.Identifier,
			Name:   fmt.Sprintf("Simulator runtime %s %s", platform, r.Version),
			Risk:   rules.Review,
			Bytes:  r.SizeBytes,
			Clean:  []string{"xcrun", "simctl", "runtime", "delete", r.Identifier},
			Notes:  "Re-download from Xcode › Settings › Components",
		}
		if devErr != nil {
			c.Busy, c.BusyReason = true, "could not check running simulators"
		} else if running[r.RuntimeIdentifier] {
			c.Busy, c.BusyReason = true, "a simulator on this runtime is running"
		}
		out = append(out, c)
	}
	return out, nil
}

// Recheck re-reads the item just before clean acts on it.
func (p runtimes) Recheck(ctx context.Context, env audit.Env, it audit.Item) (audit.Recheck, error) {
	return audit.RecheckByCollect(ctx, env, p, it)
}
