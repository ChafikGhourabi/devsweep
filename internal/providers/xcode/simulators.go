// Package xcode holds the Xcode simulator and runtime providers.
package xcode

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

type simulators struct{}

// NewSimulators returns the provider for Xcode simulator devices.
func NewSimulators() audit.Provider { return simulators{} }

func (simulators) Info() audit.ProviderInfo {
	return audit.ProviderInfo{
		ID: "xcode-simulators", Name: "Xcode simulators", Category: "apple",
		Platforms: []string{"darwin"}, Tools: []string{"xcrun"},
		Notes: "Lists simulators with xcrun simctl; nothing is deleted.",
	}
}

type device struct {
	UDID        string `json:"udid"`
	Name        string `json:"name"`
	State       string `json:"state"`
	IsAvailable bool   `json:"isAvailable"`
	DataPath    string `json:"dataPath"`
}

type deviceEntry struct {
	device
	runtimeKey string
}

// listDevices returns every device from `simctl list -j devices`, sorted by
// name then UDID. A missing xcrun or a failing simctl is audit.ErrNotFound.
func listDevices(ctx context.Context, env audit.Env) ([]deviceEntry, error) {
	if _, err := env.Runner.LookPath("xcrun"); err != nil {
		return nil, audit.ErrNotFound
	}
	out, err := env.Runner.Run(ctx, "xcrun", "simctl", "list", "-j", "devices")
	if err != nil {
		return nil, audit.ErrNotFound
	}
	var doc struct {
		Devices map[string][]device `json:"devices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("parse simctl devices: %w", err)
	}
	var all []deviceEntry
	for key, ds := range doc.Devices {
		for _, d := range ds {
			all = append(all, deviceEntry{device: d, runtimeKey: key})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Name != all[j].Name {
			return all[i].Name < all[j].Name
		}
		return all[i].UDID < all[j].UDID
	})
	return all, nil
}

// splitRuntime parses the tail of a key like
// com.apple.CoreSimulator.SimRuntime.iOS-26-5 into platform "iOS" and
// version "26.5".
func splitRuntime(key string) (platform, version string, ok bool) {
	tail := key[strings.LastIndex(key, ".")+1:]
	p, v, found := strings.Cut(tail, "-")
	if !found || p == "" || v == "" {
		return "", "", false
	}
	return p, strings.ReplaceAll(v, "-", "."), true
}

func runtimeLabel(key string) string {
	p, v, ok := splitRuntime(key)
	if !ok {
		return key
	}
	return p + " " + v
}

func devicesRoot(env audit.Env) string {
	return filepath.Join(env.Home, "Library/Developer/CoreSimulator/Devices")
}

func (simulators) Collect(ctx context.Context, env audit.Env) ([]audit.Candidate, error) {
	if !audit.DevToolsAvailable(ctx, env) {
		return nil, audit.ErrNotFound
	}
	devs, err := listDevices(ctx, env)
	if err != nil {
		return nil, err
	}
	root := devicesRoot(env)
	type unavail struct{ dir, udid string }
	groupBusy := false
	var unavailable []unavail
	var out []audit.Candidate
	for _, d := range devs {
		if d.DataPath == "" {
			continue
		}
		dir := filepath.Clean(filepath.Dir(d.DataPath))
		if !filepath.IsAbs(d.DataPath) || filepath.Dir(dir) != root {
			env.Warn(fmt.Sprintf("dropped %s (outside %s)", dir, root))
			continue
		}
		if !d.IsAvailable {
			unavailable = append(unavailable, unavail{dir, d.UDID})
			if d.State != "Shutdown" {
				groupBusy = true
			}
			continue
		}
		c := audit.Candidate{
			Suffix: d.UDID,
			Name:   fmt.Sprintf("Simulator: %s (%s)", d.Name, runtimeLabel(d.runtimeKey)),
			Risk:   rules.Review,
			Paths:  []string{dir},
			Scope:  root,
			Clean:  []string{"xcrun", "simctl", "delete", d.UDID},
			Notes:  "Apps and data installed on this simulator are lost",
		}
		if d.State != "Shutdown" {
			state := strings.ToLower(d.State)
			if state == "" {
				state = "unknown"
			}
			c.Busy, c.BusyReason = true, "simulator is "+state
		}
		out = append(out, c)
	}
	if len(unavailable) > 0 {
		sort.Slice(unavailable, func(i, j int) bool { return unavailable[i].dir < unavailable[j].dir })
		dirs := make([]string, len(unavailable))
		clean := []string{"xcrun", "simctl", "delete"}
		for i, u := range unavailable {
			dirs[i] = u.dir
			clean = append(clean, u.udid)
		}
		group := audit.Candidate{
			Suffix: "unavailable",
			Name:   fmt.Sprintf("Simulators on removed runtimes (%d)", len(unavailable)),
			Risk:   rules.Safe,
			Paths:  dirs,
			Scope:  root,
			Clean:  clean,
			Notes:  "Their runtime is gone; they can never boot again",
		}
		if groupBusy {
			group.Busy, group.BusyReason = true, "a simulator in this group is running"
		}
		out = append([]audit.Candidate{group}, out...)
	}
	return out, nil
}

// Recheck re-reads the item just before clean acts on it.
func (p simulators) Recheck(ctx context.Context, env audit.Env, it audit.Item) (audit.Recheck, error) {
	return audit.RecheckByCollect(ctx, env, p, it)
}
