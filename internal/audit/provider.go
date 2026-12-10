package audit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

// ProviderInfo describes a provider: Go code for a tool with structured state.
type ProviderInfo struct {
	ID, Name, Category string
	Platforms          []string // empty = all
	Tools              []string // external commands it uses, for doctor
	Notes              string
}

// AppliesTo reports whether the provider runs on goos.
func (i ProviderInfo) AppliesTo(goos string) bool {
	return len(i.Platforms) == 0 || slices.Contains(i.Platforms, goos)
}

// Candidate is one reclaimable thing a provider found.
type Candidate struct {
	Suffix     string // item ID = Info.ID + "/" + Suffix
	Name       string
	Risk       rules.Risk
	Paths      []string // measured by Run (ownership applies) when non-empty
	Bytes      int64    // tool-reported size, used only when Paths is empty
	NewestMod  time.Time
	Clean      []string
	Notes      string
	Busy       bool
	BusyReason string
}

// Provider finds candidates by asking a tool or reading structured state.
type Provider interface {
	Info() ProviderInfo
	Collect(ctx context.Context, env Env) ([]Candidate, error)
}

// Sentinel errors a provider returns from Collect; Run maps them to skip reasons.
var (
	ErrNotFound   = errors.New("not found")
	ErrNotRunning = errors.New("not running")
)

func skipReason(err error) string {
	switch {
	case errors.Is(err, ErrNotFound):
		return "not found"
	case errors.Is(err, ErrNotRunning):
		return "not running"
	}
	return "error: " + err.Error()
}

// collectProviders runs every applicable provider in order. It returns the
// path targets to measure, the already-sized reported items, and a synthetic
// rule per provider that collected without error (for the "empty" check).
func collectProviders(ctx context.Context, env Env, addSkip func(rules.Rule, string)) (ts []target, reported []Item, rs []rules.Rule) {
	for _, p := range env.Providers {
		if p == nil {
			continue
		}
		info := p.Info()
		if !info.AppliesTo(env.GOOS) {
			continue
		}
		base := rules.Rule{ID: info.ID, Name: info.Name, Category: info.Category}
		var mu sync.Mutex
		done := false
		warn := func(r string) {
			mu.Lock()
			defer mu.Unlock()
			if done || r == "" {
				return
			}
			addSkip(base, r)
		}
		cands, err := p.Collect(ctx, WithWarn(env, warn))
		mu.Lock()
		done = true
		mu.Unlock()
		if err != nil {
			addSkip(base, skipReason(err))
			continue
		}
		rs = append(rs, base)
		for _, c := range cands {
			switch c.Risk {
			case rules.Safe, rules.Review, rules.Backup:
			default:
				addSkip(base, fmt.Sprintf("invalid risk %q", string(c.Risk)))
				continue
			}
			r := base
			r.Risk, r.Notes = c.Risk, c.Notes
			r.Clean.Command = c.Clean
			id := info.ID + "/" + c.Suffix
			if len(c.Paths) == 0 {
				if c.Bytes <= 0 {
					continue
				}
				reported = append(reported, Item{
					ID: id, RuleID: info.ID, Name: c.Name, Category: info.Category, Risk: c.Risk,
					Paths: []string{}, Bytes: c.Bytes, NewestMod: c.NewestMod, Clean: orEmpty(c.Clean),
					Busy: c.Busy, BusyReason: c.BusyReason, Notes: c.Notes, Unreadable: []string{},
				})
				continue
			}
			var ps []string
			firstDropped := ""
			for _, path := range c.Paths {
				if err := paths.CheckTarget(path, env.Home); err != nil {
					addSkip(r, "unsafe path: "+path+" ("+err.Error()+")")
					if firstDropped == "" {
						firstDropped = path
					}
					continue
				}
				if ignored(path, env.Ignore) {
					addSkip(r, "ignored: "+path)
					if firstDropped == "" {
						firstDropped = path
					}
					continue
				}
				ps = append(ps, path)
			}
			if len(c.Clean) > 0 && firstDropped != "" {
				// The clean command acts on the whole candidate, not just the
				// paths that were kept: fail closed.
				addSkip(r, "partly excluded: "+id+" ("+firstDropped+")")
				continue
			}
			if len(ps) == 0 {
				continue
			}
			ts = append(ts, target{rule: r, id: id, name: c.Name, paths: ps, busy: c.Busy, busyReason: c.BusyReason})
		}
	}
	return ts, reported, rs
}
