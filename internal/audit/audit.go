// Package audit turns rules into sized, de-duplicated cleanup items.
package audit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/size"
)

// BusyChecker reports whether the tools behind a rule are running.
type BusyChecker interface {
	Check(context.Context, rules.BusySpec) (bool, string)
}

// Env is everything Run needs from the outside world.
type Env struct {
	Home, GOOS string
	Getenv     func(string) string
	Runner     execx.Runner
	Busy       BusyChecker
	Now        time.Time
	Ignore     []string
	Providers  []Provider

	warn func(reason string)
}

// Warn reports a provider-level drop (a path or entry it could not use); Run
// records it as a skip on the calling provider. It must be called during
// Collect (any goroutine, before Collect returns); later calls are ignored.
// No-op outside Run.
func (e Env) Warn(reason string) {
	if e.warn != nil {
		e.warn(reason)
	}
}

// WithWarn returns a copy of e whose Warn calls f.
func WithWarn(e Env, f func(reason string)) Env {
	e.warn = f
	return e
}

// Item is one reclaimable thing.
type Item struct {
	ID         string     `json:"id"`
	RuleID     string     `json:"rule_id"`
	Name       string     `json:"name"`
	Category   string     `json:"category"`
	Risk       rules.Risk `json:"risk"`
	Paths      []string   `json:"paths"`
	Bytes      int64      `json:"bytes"`
	NewestMod  time.Time  `json:"newest_mod"`
	Clean      []string   `json:"clean"`
	Busy       bool       `json:"busy"`
	BusyReason string     `json:"busy_reason"`
	Notes      string     `json:"notes"`
	Unreadable []string   `json:"unreadable"`
	// Exclude lists paths under Paths that clean must never remove: ignored
	// folders, other targets' paths and cloud folders, each spelled as a
	// lexical descendant of the Paths entry that contains it.
	Exclude []string `json:"exclude"`
	// Targets and Scope are the provider's own identifiers for what to act
	// on; both are empty for rules.
	Targets []string `json:"targets"`
	Scope   string   `json:"scope"`
}

// Skip is a reason a rule, provider or path was dropped; it may appear
// alongside items.
type Skip struct {
	RuleID   string `json:"rule_id"`
	Category string `json:"category"`
	Reason   string `json:"reason"`
}

// Report is the audit result.
type Report struct {
	Items   []Item               `json:"items"`
	Totals  map[rules.Risk]int64 `json:"totals"`
	Skipped []Skip               `json:"skipped"`
}

type target struct {
	rule  rules.Rule
	id    string
	name  string
	paths []string
	child bool

	targets []string
	scope   string

	busy       bool // set by providers; rules are checked via BusyChecker
	busyReason string
}

// Run audits rs. Sizes never double count: each path is owned by the most
// specific target containing it, and hard links are counted once. It returns
// ctx.Err() and an empty report when ctx is cancelled.
func Run(ctx context.Context, rs []rules.Rule, env Env) (Report, error) {
	rep := Report{
		Items:   []Item{},
		Skipped: []Skip{},
		Totals:  map[rules.Risk]int64{rules.Safe: 0, rules.Review: 0, rules.Backup: 0},
	}
	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}

	var targets []target
	normalPaths := map[string]bool{}
	var resolvedRules []rules.Rule
	skipped := map[string]map[string]bool{} // rule id -> reasons already recorded
	addSkip := func(r rules.Rule, reason string) {
		if skipped[r.ID] == nil {
			skipped[r.ID] = map[string]bool{}
		}
		if skipped[r.ID][reason] {
			return
		}
		skipped[r.ID][reason] = true
		rep.Skipped = append(rep.Skipped, Skip{RuleID: r.ID, Category: r.Category, Reason: reason})
	}
	providerIDs := map[string]bool{}
	for _, p := range env.Providers {
		if p == nil {
			continue
		}
		providerIDs[p.Info().ID] = true
	}
	for _, r := range rs {
		if !r.AppliesTo(env.GOOS) {
			continue
		}
		if providerIDs[r.ID] {
			addSkip(r, "conflicts with provider "+r.ID)
			continue
		}
		resolved, reasons := rules.Resolve(ctx, r, env.Runner, env.GOOS, env.Home, env.Getenv)
		for _, reason := range reasons {
			addSkip(r, reason)
		}
		if len(resolved) == 0 {
			if len(reasons) == 0 {
				addSkip(r, "not found")
			}
			continue
		}
		var ps []rules.Resolved
		firstDropped := ""
		for _, p := range resolved {
			if paths.Ignored(p.Path, env.Ignore) {
				if firstDropped == "" {
					firstDropped = p.Path
				}
				continue
			}
			ps = append(ps, p)
		}
		if firstDropped == "" {
			firstDropped = firstUnsafe(reasons)
		}
		if len(ps) == 0 {
			addSkip(r, "ignored")
			continue
		}
		if len(r.Clean.Command) > 0 && firstDropped != "" {
			// The clean command acts on the whole tool cache, not just the
			// paths that were kept: fail closed.
			addSkip(r, "partly excluded: "+r.ID+" ("+firstDropped+")")
			continue
		}
		resolvedRules = append(resolvedRules, r)
		if !r.EachChild {
			var plain []string
			for _, p := range ps {
				normalPaths[p.Path] = true
				plain = append(plain, p.Path)
			}
			targets = append(targets, target{rule: r, id: r.ID, name: r.Name, paths: plain})
			continue
		}
		for _, p := range ps {
			entries, err := os.ReadDir(p.Path)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					addSkip(r, "not readable: "+p.Path)
				}
				continue
			}
			for _, e := range entries {
				cp := filepath.Join(p.Path, e.Name())
				if !e.IsDir() {
					// A symlinked directory is never a target, but its age
					// cannot be checked, so say so when min_age applies.
					if r.MinAgeDays > 0 && e.Type()&fs.ModeSymlink != 0 {
						if fi, serr := os.Stat(cp); serr == nil && fi.IsDir() && !paths.Ignored(cp, env.Ignore) {
							addSkip(r, "could not check age: "+cp)
						}
					}
					continue
				}
				if paths.Ignored(cp, env.Ignore) {
					continue
				}
				if err := paths.CheckTarget(cp, env.Home); err != nil {
					addSkip(r, "unsafe path: "+cp+" ("+err.Error()+")")
					continue
				}
				id, name := r.ID+"/"+e.Name(), r.Name+": "+e.Name()
				if len(r.Paths) > 1 {
					id, name = r.ID+"/"+p.Key+"/"+e.Name(), r.Name+": "+p.Key+" "+e.Name()
				}
				targets = append(targets, target{rule: r, id: id, name: name, paths: []string{cp}, child: true})
			}
		}
	}
	provTargets, reported, provRules := collectProviders(ctx, env, addSkip)
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	targets = append(targets, provTargets...)
	resolvedRules = append(resolvedRules, provRules...)

	// Decide min_age first: a child that is too new must not claim paths,
	// exclusions or inodes, so totals do not depend on target order.
	cloud := paths.CloudDirs(env.Home)
	aged := targets[:0]
	for _, t := range targets {
		if t.child && t.rule.MinAgeDays > 0 {
			threshold := now.AddDate(0, 0, -t.rule.MinAgeDays)
			newest, err := size.Newest(ctx, t.paths[0], cloud, threshold)
			if cerr := ctx.Err(); cerr != nil {
				return Report{}, cerr
			}
			if newest.After(threshold) {
				addSkip(t.rule, fmt.Sprintf("newer than %d days", t.rule.MinAgeDays))
				continue
			}
			if errors.Is(err, size.ErrIncomplete) {
				addSkip(t.rule, "could not check age: "+t.paths[0])
				continue
			}
		}
		aged = append(aged, t)
	}
	targets = aged

	// Drop each_child children that another target owns outright.
	kept := targets[:0]
	for _, t := range targets {
		if t.child && normalPaths[t.paths[0]] {
			continue
		}
		kept = append(kept, t)
	}
	targets = kept

	// Backstop: an ID is used once. The first target or reported item keeps it.
	usedIDs := map[string]bool{}
	uniq := targets[:0]
	for _, t := range targets {
		if usedIDs[t.id] {
			addSkip(t.rule, "duplicate id "+t.id)
			continue
		}
		usedIDs[t.id] = true
		uniq = append(uniq, t)
	}
	targets = uniq
	keptReported := reported[:0]
	for _, it := range reported {
		if usedIDs[it.ID] {
			addSkip(rules.Rule{ID: it.RuleID, Category: it.Category}, "duplicate id "+it.ID)
			continue
		}
		usedIDs[it.ID] = true
		keptReported = append(keptReported, it)
	}
	reported = keptReported

	skip := cloud
	seen := size.NewInodeSet()
	measuredBy := map[string]string{}
	var items []Item
	ruleItems := map[string][]int{}
	ruleSpec := map[string]rules.Rule{}
	for i, t := range targets {
		it := Item{
			ID: t.id, RuleID: t.rule.ID, Name: t.name, Category: t.rule.Category,
			Risk: t.rule.Risk, Clean: orEmpty(t.rule.Clean.Command), Notes: t.rule.Notes,
			Busy: t.busy, BusyReason: t.busyReason, Unreadable: []string{},
			Paths: []string{}, Exclude: []string{}, Targets: orEmpty(t.targets), Scope: t.scope,
		}
		owner := ""
		var files int64 // content check: an empty dir still has allocated blocks on ext4
		exclSeen := map[string]bool{}
		for _, p := range t.paths {
			if o, dup := measuredBy[p]; dup {
				owner = o // same path already owned by an earlier target: first wins
				continue
			}
			measuredBy[p] = t.rule.ID
			it.Paths = append(it.Paths, p)
			var others []string
			for j, o := range targets {
				if j != i {
					others = append(others, o.paths...)
				}
			}
			excl := exclusions(p, env.Ignore, others, cloud)
			for _, e := range excl {
				if !exclSeen[e] {
					exclSeen[e] = true
					it.Exclude = append(it.Exclude, e)
				}
			}
			res, err := size.Measure(ctx, p, size.Options{Exclude: excl, Skip: skip, Seen: seen})
			if cerr := ctx.Err(); cerr != nil {
				return Report{}, cerr
			}
			if err != nil {
				it.Unreadable = append(it.Unreadable, p)
				continue
			}
			it.Bytes += res.Bytes
			files += res.Files
			if res.NewestMod.After(it.NewestMod) {
				it.NewestMod = res.NewestMod
			}
			it.Unreadable = append(it.Unreadable, res.Unreadable...)
		}
		sort.Strings(it.Exclude)
		if files == 0 && len(it.Unreadable) == 0 {
			if owner != "" && owner != t.rule.ID {
				addSkip(t.rule, "owned by "+owner)
			}
			continue
		}
		ruleItems[t.rule.ID] = append(ruleItems[t.rule.ID], len(items))
		ruleSpec[t.rule.ID] = t.rule
		items = append(items, it)
	}

	for _, it := range reported {
		ruleItems[it.RuleID] = append(ruleItems[it.RuleID], len(items))
		items = append(items, it)
	}

	for _, r := range resolvedRules {
		if len(ruleItems[r.ID]) == 0 && len(skipped[r.ID]) == 0 {
			addSkip(r, "empty")
		}
	}

	if env.Busy != nil {
		for id, idxs := range ruleItems {
			spec := ruleSpec[id].Busy
			if len(spec.Processes) == 0 && len(spec.Ports) == 0 {
				continue
			}
			b, reason := env.Busy.Check(ctx, spec)
			for _, i := range idxs {
				items[i].Busy, items[i].BusyReason = b, reason
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return Report{}, err
	}

	sort.SliceStable(items, func(a, b int) bool {
		if items[a].Category != items[b].Category {
			return items[a].Category < items[b].Category
		}
		if items[a].Bytes != items[b].Bytes {
			return items[a].Bytes > items[b].Bytes
		}
		return items[a].ID < items[b].ID
	})
	for _, it := range items {
		rep.Totals[it.Risk] += it.Bytes
	}
	if items != nil {
		rep.Items = items
	}
	return rep, nil
}

// exclusions returns every candidate that lies strictly under p in any
// symlink form, each spelled as a lexical descendant of p. A candidate that
// reaches p through a symlink inside it yields every spelling, so the data is
// kept under its real name too.
func exclusions(p string, candidates ...[]string) []string {
	var out []string
	for _, list := range candidates {
		for _, c := range list {
			for _, rel := range paths.UnderAll(c, p) {
				if rel == "." {
					continue
				}
				if e := filepath.Join(p, rel); !slices.Contains(out, e) {
					out = append(out, e)
				}
			}
		}
	}
	return out
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// firstUnsafe returns the path of the first "unsafe path: <p> (<why>)" reason
// from rules.Resolve, or "".
func firstUnsafe(reasons []string) string {
	for _, r := range reasons {
		rest, ok := strings.CutPrefix(r, "unsafe path: ")
		if !ok {
			continue
		}
		if i := strings.LastIndex(rest, " ("); i > 0 {
			rest = rest[:i]
		}
		return rest
	}
	return ""
}
