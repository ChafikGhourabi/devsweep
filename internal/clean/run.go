package clean

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/runlog"
	"github.com/ChafikGhourabi/devsweep/internal/volume"
)

// Decision is the answer to one item's approval prompt.
type Decision int

// Decisions.
const (
	Yes Decision = iota
	No
	Quit
)

// Approver decides whether one planned item runs. A nil Approver means yes.
type Approver func(p Planned) Decision

// Status is the outcome of one item.
type Status string

// Statuses.
const (
	StatusDone     Status = "done"
	StatusPartial  Status = "partial"
	StatusSkipped  Status = "skipped"
	StatusFailed   Status = "failed"
	StatusDeclined Status = "declined"
)

// ItemResult is what happened to one item.
type ItemResult struct {
	ID, Name string
	Action   Action
	Status   Status
	Reason   string
	Bytes    int64
	Entry    string // trash entry id
}

// Result is the outcome of a whole run.
type Result struct {
	RunID                     string
	Items                     []ItemResult
	Interrupted, Quit         bool
	LogErr                    error
	Estimated, Freed, ToTrash int64
}

// ExitCode is 130 when interrupted, 2 when anything was skipped, failed or
// partial (named missing ids and excluded named items are skipped items) or
// the log failed, else 0.
func (r Result) ExitCode() int {
	if r.Interrupted {
		return 130
	}
	if r.LogErr != nil {
		return 2
	}
	for _, it := range r.Items {
		switch it.Status {
		case StatusSkipped, StatusFailed, StatusPartial:
			return 2
		}
	}
	return 0
}

const (
	defaultCleanTimeout = 30 * time.Minute
	chunkSize           = 50
)

func (e *Engine) timeout() time.Duration {
	if e.CleanTimeout > 0 {
		return e.CleanTimeout
	}
	return defaultCleanTimeout
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) logEntry(en runlog.Entry) error {
	if e.Log == nil {
		return nil
	}
	en.Run = e.RunID
	en.Time = e.now()
	return e.Log.Append(en)
}

func logAction(a Action) string {
	if a == ActionTrash || a == ActionExport {
		return runlog.ActionTrash
	}
	return runlog.ActionClean
}

func base(pl Planned) runlog.Entry {
	it := pl.Item
	return runlog.Entry{Item: it.ID, Rule: it.RuleID, Paths: it.Paths, Command: it.Clean}
}

// run is the state of one Run call.
type run struct {
	e   *Engine
	res Result
}

// Run acts on the plan item by item. Per item: approve, re-check, log
// "started", perform the one action, log the outcome. A delete or trash move
// finishes even when ctx is cancelled; a clean command is killed. After each
// item a cancelled ctx stops the run with Interrupted. Log failures stop the
// run before the next action.
func (e *Engine) Run(ctx context.Context, plan Plan, approve Approver) (res Result) {
	r := &run{e: e, res: Result{RunID: e.RunID}}

	// Plan-time skips first.
	for _, id := range plan.Missing {
		if !r.skip(id, id, "", "nothing found for "+id, runlog.Entry{Item: id}) {
			return r.res
		}
	}
	for _, x := range plan.Excluded {
		if !x.Named {
			continue
		}
		if !r.skip(x.Item.ID, x.Item.Name, "", x.Reason, runlog.Entry{Item: x.Item.ID, Rule: x.Item.RuleID}) {
			return r.res
		}
	}

	var planned []string
	for _, pl := range plan.Items {
		planned = append(planned, pl.Item.Paths...)
	}
	planned = append(planned, e.Env.Home)
	sample := e.sample
	if sample == nil {
		sample = volume.Sample
	}
	var before []volume.Probe
	var sampleErr error
	if len(plan.Items) > 0 {
		before, sampleErr = sample(planned)
	}
	defer func() {
		// Measure free space after the last action.
		if len(plan.Items) > 0 && sampleErr == nil {
			if after, err := sample(planned); err == nil {
				r.res.Freed = max(0, volume.Freed(before, after))
			}
		}
		res = r.res
	}()

	for _, pl := range plan.Items {
		if ctx.Err() != nil {
			r.res.Interrupted = true
			break
		}
		d := Yes
		if approve != nil {
			d = approve(pl)
		}
		if d == Quit {
			r.res.Quit = true
			break
		}
		if d == No {
			if err := e.logEntry(withResult(withAction(base(pl), runlog.ActionSkip), runlog.ResultDeclined)); err != nil {
				r.res.LogErr = err
				break
			}
			r.add(pl, StatusDeclined, "declined", 0, "")
			continue
		}
		if !r.item(ctx, pl) {
			break
		}
		if ctx.Err() != nil {
			r.res.Interrupted = true
			break
		}
	}
	return r.res
}

func withAction(en runlog.Entry, a string) runlog.Entry { en.Action = a; return en }
func withResult(en runlog.Entry, s string) runlog.Entry { en.Result = s; return en }

func (r *run) add(pl Planned, s Status, reason string, bytes int64, entry string) {
	r.res.Items = append(r.res.Items, ItemResult{
		ID: pl.Item.ID, Name: pl.Item.Name, Action: pl.Action,
		Status: s, Reason: reason, Bytes: bytes, Entry: entry,
	})
	if s != StatusDone {
		return
	}
	switch pl.Action {
	case ActionTrash, ActionExport:
		r.res.ToTrash += bytes
	default:
		r.res.Estimated += bytes
	}
}

// skip records a skipped item and its skip log line; false when logging failed.
func (r *run) skip(id, name string, a Action, reason string, en runlog.Entry) bool {
	en.Action, en.Result, en.Error = runlog.ActionSkip, runlog.ResultOK, reason
	r.res.Items = append(r.res.Items, ItemResult{ID: id, Name: name, Action: a, Status: StatusSkipped, Reason: reason})
	if err := r.e.logEntry(en); err != nil {
		r.res.LogErr = err
		return false
	}
	return true
}

// item runs one approved item; false stops the run (log failure).
func (r *run) item(ctx context.Context, pl Planned) bool {
	e, it := r.e, pl.Item
	skip := func(reason string) bool {
		en := base(pl)
		r.res.Items = append(r.res.Items, ItemResult{ID: it.ID, Name: it.Name, Action: pl.Action, Status: StatusSkipped, Reason: reason})
		en.Action, en.Result, en.Error = runlog.ActionSkip, runlog.ResultOK, reason
		if err := e.logEntry(en); err != nil {
			r.res.LogErr = err
			return false
		}
		return true
	}

	live, reason := e.recheck(ctx, it)
	if reason != "" {
		return skip(reason)
	}
	checked, err := CheckPaths(it, e.Env.Home, e.Protected)
	if err != nil {
		return skip(err.Error())
	}
	var resolved []string
	allGone := len(checked) > 0
	for _, c := range checked {
		if !c.Gone {
			allGone = false
			resolved = append(resolved, c.Resolved)
		}
	}

	if pl.Action == ActionDelete || pl.Action == ActionTrash {
		for _, p := range resolved {
			if !e.underHome(p) {
				return skip("unsafe path: " + p + " (outside home)")
			}
		}
	}

	switch pl.Action {
	case ActionTrash:
		if len(it.Exclude) > 0 {
			return skip("contains excluded paths")
		}
		if e.Trash == nil {
			return skip("trash is not available")
		}
	case ActionExport:
		if e.Trash == nil {
			return skip("trash is not available")
		}
	case ActionCommand:
		if _, err := e.Runner.LookPath(it.Clean[0]); err != nil {
			if len(it.Paths) == 0 {
				return skip(it.Clean[0] + " not found")
			}
			pl.Action = ActionDelete // the binary is missing: delete the measured paths instead
		}
	}

	// Started line, before anything is touched.
	started := withResult(withAction(base(pl), logAction(pl.Action)), runlog.ResultStarted)
	started.Bytes = it.Bytes
	if err := e.logEntry(started); err != nil {
		r.res.LogErr = err
		r.res.Items = append(r.res.Items, ItemResult{ID: it.ID, Name: it.Name, Action: pl.Action, Status: StatusSkipped, Reason: "could not write log: " + err.Error()})
		return false
	}

	var (
		status = StatusDone
		why    string
		bytes  = it.Bytes
		entry  string
	)
	detached := context.WithoutCancel(ctx)
	switch pl.Action {
	case ActionDelete:
		if allGone {
			why, bytes = "already removed", 0
			break
		}
		status, why = r.remove(checked)
	case ActionCommand:
		if err := r.command(ctx, it, live); err != nil {
			status, why = StatusFailed, err.Error()
		}
	case ActionTrash:
		if allGone {
			why, bytes = "already removed", 0
			break
		}
		entry, err = e.Trash.Move(detached, it, resolved)
		if err != nil {
			status, why = StatusFailed, err.Error()
		}
	case ActionExport:
		entry, err = e.Trash.ExportDockerVolume(ctx, e.Runner, it)
		if err != nil {
			status, why = StatusFailed, err.Error()
			if ctx.Err() != nil && errors.Is(err, context.Canceled) {
				why = "interrupted"
			}
		}
	}
	if status != StatusDone {
		bytes = 0
	}

	done := base(pl)
	done.Action, done.Entry, done.Bytes = logAction(pl.Action), entry, bytes
	switch status {
	case StatusDone:
		done.Result = runlog.ResultOK
	case StatusPartial:
		done.Result, done.Error = runlog.ResultPartial, why
	default:
		done.Action, done.Result, done.Error = runlog.ActionFail, runlog.ResultError, why
	}
	r.add(pl, status, why, bytes, entry)
	if err := e.logEntry(done); err != nil {
		r.res.LogErr = err
		return false
	}
	return true
}

// recheck re-reads busy state and live targets. It returns the live targets
// (nil: no filtering) or the skip reason.
func (e *Engine) recheck(ctx context.Context, it audit.Item) (live []string, reason string) {
	var rule *rules.Rule
	for i := range e.Rules {
		if e.Rules[i].ID == it.RuleID {
			rule = &e.Rules[i]
			break
		}
	}
	if rule != nil {
		spec := rule.Busy
		if e.Env.Busy != nil && (len(spec.Processes) > 0 || len(spec.Ports) > 0) {
			if busy, why := e.Env.Busy.Check(ctx, spec); busy {
				return nil, "in use: " + why
			}
		}
		return nil, ""
	}
	for _, p := range e.Env.Providers {
		if p == nil || p.Info().ID != it.RuleID {
			continue
		}
		rc, ok := p.(audit.Rechecker)
		if !ok {
			return it.Targets, "" // no re-read available: act on the audited targets
		}
		got, err := rc.Recheck(ctx, e.Env, it)
		switch {
		case errors.Is(err, audit.ErrGone):
			return nil, "no longer present"
		case err != nil:
			return nil, "could not re-check: " + err.Error()
		case got.Busy:
			return nil, "in use: " + got.BusyReason
		}
		if len(it.Targets) > 0 {
			if len(got.Targets) == 0 {
				return nil, "nothing left to remove"
			}
			return got.Targets, ""
		}
		return nil, ""
	}
	return it.Targets, ""
}

// homes returns the spellings of Env.Home that paths may live under.
func (e *Engine) homes() []string {
	allow := []string{filepath.Clean(e.Env.Home)}
	if real, err := filepath.EvalSymlinks(e.Env.Home); err == nil && !slices.Contains(allow, real) {
		allow = append(allow, real)
	}
	return allow
}

func (e *Engine) underHome(p string) bool {
	for _, h := range e.homes() {
		if rel, ok := paths.Under(p, h); ok && rel != "." {
			return true
		}
	}
	return false
}

// remove deletes every checked path.
func (r *run) remove(checked []Checked) (Status, string) {
	allow := r.e.homes()
	var removed int
	var first error
	for _, c := range checked {
		res := Remove(c, RemoveOptions{Allow: allow})
		removed += res.Removed
		if res.Err != nil && first == nil {
			first = res.Err
		}
	}
	switch {
	case first == nil:
		return StatusDone, ""
	case removed == 0:
		return StatusFailed, first.Error()
	}
	return StatusPartial, first.Error()
}

// command runs it.Clean (plus the live targets in chunks of 50) under the
// clean timeout; an interrupt kills it.
func (r *run) command(ctx context.Context, it audit.Item, live []string) error {
	cctx, cancel := context.WithTimeout(ctx, r.e.timeout())
	defer cancel()
	argvs := [][]string{it.Clean}
	if len(it.Targets) > 0 {
		argvs = nil
		for chunk := range slices.Chunk(live, chunkSize) {
			argvs = append(argvs, append(slices.Clone(it.Clean), chunk...))
		}
	}
	for _, argv := range argvs {
		_, err := r.e.Runner.Run(cctx, argv[0], argv[1:]...)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return errors.New("interrupted")
		case errors.Is(err, context.DeadlineExceeded):
			return fmt.Errorf("timed out after %s", r.e.timeout())
		default:
			return err
		}
	}
	return nil
}
