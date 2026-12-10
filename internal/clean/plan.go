// Package clean selects, plans and runs cleanup actions.
package clean

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/runlog"
	"github.com/ChafikGhourabi/devsweep/internal/volume"
)

// Action is the one thing clean does to an item.
type Action string

// Actions.
const (
	ActionDelete  Action = "delete"
	ActionCommand Action = "command"
	ActionTrash   Action = "trash"
	ActionExport  Action = "export"
)

// Logger records one action-log line.
type Logger interface{ Append(runlog.Entry) error }

// Trasher moves backup data to the trash and purges expired entries.
type Trasher interface {
	Move(ctx context.Context, it audit.Item, resolved []string) (entry string, err error)
	ExportDockerVolume(ctx context.Context, run execx.Runner, it audit.Item) (entry string, err error)
	PurgeExpired(ctx context.Context, retentionDays int) (purged []string, freed int64, err error)
}

// Engine plans and runs clean.
type Engine struct {
	Rules  []rules.Rule
	Env    audit.Env    // the same env audit uses (Providers, Busy, Ignore, Home)
	Runner execx.Runner // runs clean commands and docker; carries clean_timeout
	Trash  Trasher
	Log    Logger
	// Protected is devsweep's state dir and every trash root.
	Protected []string
	RunID     string
	Now       func() time.Time
	// CleanTimeout bounds each clean command; zero means 30 minutes.
	CleanTimeout time.Duration

	sample func([]string) ([]volume.Probe, error) // nil: volume.Sample
}

// Options choose what to clean: by IDs, else by Level (rules.Safe by default,
// or rules.Review).
type Options struct {
	IDs   []string
	Level rules.Risk
}

// Planned is one item that will be acted on.
type Planned struct {
	Item   audit.Item
	Action Action
	How    string
}

// Excluded is an item that was considered and left out, with the reason.
// Named is true when the user named the item or its rule.
type Excluded struct {
	Item   audit.Item
	Reason string
	Named  bool
}

// Plan is the selection, before anything is touched.
type Plan struct {
	Items          []Planned
	Excluded       []Excluded
	Missing        []string // named rule/provider IDs that matched no item
	BackupNotNamed int
	FreesNow       int64 // bytes of delete and command items
	ToTrash        int64 // bytes of trash and export items
}

// ErrUnknownID is returned for an ID that is no item, rule or provider.
func ErrUnknownID(id string) error { return fmt.Errorf("unknown id: %s", id) }

// How is the short description of what clean will do to it.
func How(it audit.Item) string {
	if it.Risk == rules.Backup {
		if len(it.Paths) > 0 {
			return "move to trash"
		}
		return "export to trash"
	}
	if len(it.Clean) > 0 {
		h := strings.Join(it.Clean, " ")
		if n := len(it.Targets); n > 0 {
			h += fmt.Sprintf(" (%d)", n)
		}
		return h
	}
	return "delete"
}

// action returns the action for it, or "" when nothing can be run.
func action(it audit.Item) Action {
	switch {
	case it.Risk == rules.Backup && len(it.Paths) > 0:
		return ActionTrash
	case it.Risk == rules.Backup && it.RuleID == "docker" && len(it.Targets) == 1:
		return ActionExport
	case it.Risk == rules.Backup:
		return ""
	case len(it.Clean) > 0:
		return ActionCommand
	case len(it.Paths) > 0:
		return ActionDelete
	}
	return ""
}

// notRunnable returns the reason it cannot be selected, or "".
func notRunnable(it audit.Item) string {
	switch {
	case it.Busy:
		return "in use: " + it.BusyReason
	case len(it.Unreadable) > 0:
		return "has unreadable folders"
	case it.Risk == rules.Backup && len(it.Clean) > 0:
		return "invalid: backup with a clean command"
	case it.Risk != rules.Backup && len(it.Clean) > 0 && len(it.Exclude) > 0:
		// A tool's own command acts on its whole cache; it cannot honour
		// exclusions, so it must not run.
		return "contains excluded paths"
	case action(it) == "":
		return "nothing to clean"
	}
	return ""
}

// Plan runs a fresh audit and chooses the items to act on. It touches nothing.
func (e *Engine) Plan(ctx context.Context, opt Options) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	rep, err := audit.Run(ctx, e.Rules, e.Env)
	if err != nil {
		return Plan{}, err
	}

	known := map[string]bool{}
	itemIDs := map[string]bool{}
	ruleHasItem := map[string]bool{}
	for _, it := range rep.Items {
		known[it.ID], known[it.RuleID] = true, true
		itemIDs[it.ID] = true
		ruleHasItem[it.RuleID] = true
	}
	for _, r := range e.Rules {
		known[r.ID] = true
	}
	for _, p := range e.Env.Providers {
		if p != nil {
			known[p.Info().ID] = true
		}
	}
	var missing []string
	for _, id := range opt.IDs {
		if !known[id] {
			return Plan{}, ErrUnknownID(id)
		}
		if !itemIDs[id] && !ruleHasItem[id] && !slices.Contains(missing, id) {
			missing = append(missing, id)
		}
	}

	plan := Plan{Missing: missing}
	byIDs := len(opt.IDs) > 0
	for _, it := range rep.Items {
		named := slices.Contains(opt.IDs, it.ID) || slices.Contains(opt.IDs, it.RuleID)
		if byIDs && !named {
			continue
		}
		if !named {
			if it.Risk == rules.Backup {
				plan.Excluded = append(plan.Excluded, Excluded{Item: it, Reason: "not named"})
				plan.BackupNotNamed++
				continue
			}
			if it.Risk == rules.Review && opt.Level != rules.Review {
				continue
			}
		}
		if reason := notRunnable(it); reason != "" {
			plan.Excluded = append(plan.Excluded, Excluded{Item: it, Reason: reason, Named: named})
			continue
		}
		a := action(it)
		plan.Items = append(plan.Items, Planned{Item: it, Action: a, How: How(it)})
		if a == ActionTrash || a == ActionExport {
			plan.ToTrash += it.Bytes
		} else {
			plan.FreesNow += it.Bytes
		}
	}
	return plan, nil
}
