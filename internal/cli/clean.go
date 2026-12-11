package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/clean"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/format"
	"github.com/ChafikGhourabi/devsweep/internal/lock"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/runlog"
)

// cleanHow says how an item is cleaned; it is what clean prints and does.
func cleanHow(it audit.Item) string { return clean.How(it) }

func (d Deps) stdin() io.Reader {
	if d.Stdin != nil {
		return d.Stdin
	}
	return os.Stdin
}

func (d Deps) stdinIsTerminal() bool {
	if d.StdinIsTerminal != nil {
		return *d.StdinIsTerminal
	}
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// newCleanEngine builds the engine and wires the trash store. On a real run
// the runner (clean commands and the Docker export) carries clean_timeout;
// tests inject their own through Env.
func newCleanEngine(st state, lg clean.Logger, runID string) *clean.Engine {
	runner := longRunner(st)
	return &clean.Engine{
		Rules: st.Rules, Env: st.Env, Runner: runner, Trash: st.Trash, Log: lg,
		Protected: st.Protected, RunID: runID, CleanTimeout: st.Cfg.CleanTimeout,
	}
}

// longRunner returns the runner for long operations (clean commands, Docker
// export and restore) and sets it on the trash store.
func longRunner(st state) execx.Runner {
	runner := st.Env.Runner
	if st.RealEnv {
		timeout := st.Cfg.CleanTimeout
		if timeout <= 0 {
			timeout = 30 * time.Minute
		}
		runner = execx.OSRunner{Timeout: timeout}
	}
	st.Trash.Runner = runner
	return runner
}

type prompter struct {
	r   *bufio.Reader
	out io.Writer
}

// ask prints q and reads one line; EOF gives "". A cancelled ctx returns its
// error, even while the read is still blocked.
func (p *prompter) ask(ctx context.Context, q string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	fmt.Fprint(p.out, q)
	got := make(chan string, 1)
	go func() {
		line, _ := p.r.ReadString('\n')
		got <- line
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case line := <-got:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return strings.ToLower(strings.TrimSpace(line)), nil
	}
}

func isYes(a string) bool { return a == "y" || a == "yes" }

func newCleanCmd(out io.Writer, deps Deps) *cobra.Command {
	var level string
	var dryRun, yes, interactive, asJSON bool
	cmd := &cobra.Command{
		Use:   "clean [ID...]",
		Short: "Clean the selected items (safe by default), after one confirmation",
		RunE: func(cmd *cobra.Command, args []string) error {
			if yes && interactive {
				return errors.New("--yes and --interactive cannot be used together")
			}
			if asJSON && !dryRun && !yes {
				return errors.New("--json needs --dry-run or --yes")
			}
			var lvl rules.Risk
			switch level {
			case "safe":
				lvl = rules.Safe
			case "review":
				lvl = rules.Review
			default:
				return fmt.Errorf("invalid level %q (use safe or review)", level)
			}
			return runClean(cmd, out, deps, cleanArgs{
				ids: args, level: lvl, dryRun: dryRun, yes: yes, interactive: interactive, asJSON: asJSON,
			})
		},
	}
	cmd.Flags().StringVar(&level, "level", "safe", "what to clean without naming it: safe or review")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan and change nothing")
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation")
	cmd.Flags().BoolVarP(&interactive, "interactive", "i", false, "ask once per item")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON (needs --dry-run or --yes)")
	return cmd
}

type cleanArgs struct {
	ids                              []string
	level                            rules.Risk
	dryRun, yes, interactive, asJSON bool
}

func runClean(cmd *cobra.Command, out io.Writer, deps Deps, a cleanArgs) error {
	ctx := cmd.Context()
	errw := cmd.ErrOrStderr()
	st, err := deps.resolve()
	if err != nil {
		return err
	}
	warnSkipped(errw, st.Warnings)
	warnConfig(errw, st.ConfigWarnings)
	if st.RootsErr != nil {
		return fmt.Errorf("trash: %w", st.RootsErr)
	}
	term := deps.stdinIsTerminal()
	if !term && !a.yes && !a.dryRun {
		return errors.New("clean needs a terminal to confirm; use --yes or --dry-run")
	}

	runID := runlog.NewRunID(time.Now())
	var lg clean.Logger
	var rlog *runlog.Log
	if !a.dryRun {
		lk, err := lock.Acquire(filepath.Join(st.Dirs.State, "lock"))
		switch {
		case errors.Is(err, lock.ErrHeld):
			return errTrashLockHeld
		case err != nil:
			return err
		}
		defer func() { _ = lk.Release() }()
		rlog, err = runlog.Open(filepath.Join(st.Dirs.State, "log.jsonl"))
		if err != nil {
			return err
		}
		defer func() { _ = rlog.Close() }()
		lg = rlog
	}
	eng := newCleanEngine(st, lg, runID)

	plan, err := eng.Plan(ctx, clean.Options{IDs: a.ids, Level: a.level})
	if err != nil {
		return err
	}
	if !a.dryRun && a.yes {
		for _, pl := range plan.Items {
			if pl.Item.Risk == rules.Backup {
				return fmt.Errorf("refusing to move %s to the trash without a prompt; run without --yes", pl.Item.Name)
			}
		}
	}

	if !a.dryRun && st.Cfg.AutoPurge {
		if err := autoPurge(ctx, st, rlog, runID, ifJSON(a.asJSON, errw, out), errw); err != nil {
			return err
		}
	}

	if a.dryRun {
		if a.asJSON {
			return writeJSON(out, dryRunJSON(plan))
		}
		printPlan(out, plan)
		return nil
	}
	if !a.asJSON {
		printPlan(out, plan)
	}
	if deps.AfterPlan != nil {
		deps.AfterPlan()
	}

	pr := &prompter{r: bufio.NewReader(deps.stdin()), out: out}
	var askErr error
	var approve clean.Approver
	if len(plan.Items) > 0 && !a.yes {
		if a.interactive {
			approve = func(p clean.Planned) clean.Decision {
				ans, err := pr.ask(ctx, fmt.Sprintf("Clean %s (%s, %s)? [y/N/q]", p.Item.Name, format.Bytes(p.Item.Bytes), p.How))
				if err != nil {
					askErr = err
					return clean.Quit
				}
				switch {
				case isYes(ans):
					return clean.Yes
				case ans == "q" || ans == "quit":
					return clean.Quit
				}
				return clean.No
			}
		} else {
			var sum int64
			for _, pl := range plan.Items {
				sum += pl.Item.Bytes
			}
			ans, err := pr.ask(ctx, fmt.Sprintf("Clean %d items, %s? [y/N]", len(plan.Items), format.Bytes(sum)))
			if err != nil {
				return err
			}
			if !isYes(ans) {
				fmt.Fprintln(out, "nothing cleaned")
				return nil
			}
		}
	}
	if nothingToDo(plan) {
		if a.asJSON {
			return writeJSON(out, runJSON(plan, clean.Result{RunID: runID}))
		}
		return nil // printPlan already said so
	}

	res := markInterrupted(eng.Run(ctx, plan, approve), askErr)
	if res.LogErr != nil {
		fmt.Fprintf(errw, "warning: could not write log: %v\n", res.LogErr)
	}
	if a.asJSON {
		if err := writeJSON(out, runJSON(plan, res)); err != nil {
			return err
		}
	} else {
		printResult(out, res)
	}
	if askErr != nil {
		return askErr
	}
	if code := res.ExitCode(); code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// markInterrupted flags a run that ended because a prompt was cancelled
// (Ctrl-C at an -i question), so the JSON and the exit code say interrupted.
func markInterrupted(res clean.Result, askErr error) clean.Result {
	if askErr != nil {
		res.Interrupted = true
	}
	return res
}

// ifJSON returns to when json is set, else w. Notices must not corrupt JSON.
func ifJSON(asJSON bool, to, w io.Writer) io.Writer {
	if asJSON {
		return to
	}
	return w
}

// nothingToDo is true when nothing is selected and nothing named needs a report.
func nothingToDo(p clean.Plan) bool {
	return len(p.Items) == 0 && len(p.Missing) == 0 && !hasNamedExcluded(p)
}

func hasNamedExcluded(p clean.Plan) bool {
	for _, x := range p.Excluded {
		if x.Named {
			return true
		}
	}
	return false
}

// autoPurge removes trash entries older than the retention, write-ahead: it
// lists the expired ids, logs "started" for each, purges them one by one and
// logs "ok" or "error" for each. If a started line cannot be written nothing
// is purged.
func autoPurge(ctx context.Context, st state, lg clean.Logger, runID string, w, errw io.Writer) error {
	ids, err := st.Trash.Expired(st.Cfg.TrashRetentionDays)
	if err != nil {
		fmt.Fprintf(errw, "warning: auto-purge: %v\n", err)
		return nil
	}
	entry := func(id, result string, perr error) error {
		e := runlog.Entry{Time: time.Now(), Run: runID, Action: runlog.ActionPurge, Entry: id, Result: result}
		if perr != nil {
			e.Error = perr.Error()
		}
		return lg.Append(e)
	}
	for _, id := range ids {
		if err := entry(id, runlog.ResultStarted, nil); err != nil {
			return err
		}
	}
	var purged int
	var freed int64
	// fail returns the log error: exit 2 once anything was purged (the run is
	// no longer "before any change"), a plain error otherwise.
	fail := func(err error) error {
		if purged > 0 {
			fmt.Fprintf(w, "purged %d expired trash entries (freed %s)\n", purged, format.Bytes(freed))
			return &ExitError{Code: 2, Err: err}
		}
		return err
	}
	for i, id := range ids {
		if cerr := ctx.Err(); cerr != nil {
			// Ctrl-C: the ids not yet purged get a terminal line.
			var lerr error
			for _, rest := range ids[i:] {
				if e := entry(rest, runlog.ResultError, errors.New("interrupted")); e != nil && lerr == nil {
					lerr = e
				}
			}
			if purged > 0 {
				fmt.Fprintf(w, "purged %d expired trash entries (freed %s)\n", purged, format.Bytes(freed))
			}
			if lerr != nil {
				fmt.Fprintf(errw, "warning: could not write log: %v\n", lerr)
			}
			return cerr
		}
		n, f, perr := st.Trash.Purge(ctx, []string{id})
		if perr == nil && n == 1 {
			purged++
			freed += f
			err = entry(id, runlog.ResultOK, nil)
		} else {
			if perr == nil {
				perr = errors.New("not purged")
			}
			fmt.Fprintf(errw, "warning: auto-purge %s: %v\n", id, perr)
			err = entry(id, runlog.ResultError, perr)
		}
		if err != nil {
			return fail(err)
		}
	}
	if purged > 0 {
		fmt.Fprintf(w, "purged %d expired trash entries (freed %s)\n", purged, format.Bytes(freed))
	}
	return nil
}

func printPlan(out io.Writer, p clean.Plan) {
	if len(p.Items) > 0 {
		rows := [][]string{{"RISK", "NAME", "SIZE", "HOW"}}
		for _, pl := range p.Items {
			rows = append(rows, []string{string(pl.Item.Risk), pl.Item.Name, format.Bytes(pl.Item.Bytes), pl.How})
		}
		format.Table(out, rows)
	}
	for _, x := range p.Excluded {
		if x.Reason == "not named" {
			continue
		}
		fmt.Fprintf(out, "not selected: %s (%s)\n", x.Item.Name, x.Reason)
	}
	for _, id := range p.Missing {
		fmt.Fprintf(out, "nothing found for %s\n", id)
	}
	if p.BackupNotNamed > 0 {
		fmt.Fprintf(out, "%d backup items not selected (name one to move it to the trash)\n", p.BackupNotNamed)
	}
	if nothingToDo(p) {
		fmt.Fprintln(out, "nothing to clean")
		return
	}
	if len(p.Items) == 0 {
		return
	}
	fmt.Fprintf(out, "frees %s now · %s to trash\n", format.Bytes(p.FreesNow), format.Bytes(p.ToTrash))
}

func count(res clean.Result, s clean.Status) int {
	n := 0
	for _, it := range res.Items {
		if it.Status == s {
			n++
		}
	}
	return n
}

func printResult(out io.Writer, res clean.Result) {
	for _, it := range res.Items {
		switch it.Status {
		case clean.StatusDone:
			if it.Action == clean.ActionTrash || it.Action == clean.ActionExport {
				fmt.Fprintf(out, "trashed %s  entry %s\n", it.Name, it.Entry)
			} else {
				fmt.Fprintf(out, "done %s  frees %s\n", it.Name, format.Bytes(it.Bytes))
			}
		case clean.StatusSkipped:
			fmt.Fprintf(out, "skipped %s: %s\n", it.Name, it.Reason)
		case clean.StatusFailed:
			fmt.Fprintf(out, "failed %s: %s\n", it.Name, it.Reason)
		case clean.StatusPartial:
			fmt.Fprintf(out, "partial %s: %s\n", it.Name, it.Reason)
		case clean.StatusDeclined:
			fmt.Fprintf(out, "declined %s\n", it.Name)
		}
	}
	line := fmt.Sprintf("done %d · partial %d · skipped %d · failed %d",
		count(res, clean.StatusDone), count(res, clean.StatusPartial), count(res, clean.StatusSkipped), count(res, clean.StatusFailed))
	if n := count(res, clean.StatusDeclined); n > 0 {
		line += fmt.Sprintf(" · declined %d", n)
	}
	fmt.Fprintln(out, line)
	freed := format.ExactBytes(uint64(max(res.Freed, 0)))
	if res.FreedErr != nil {
		freed = "could not measure"
	}
	fmt.Fprintf(out, "estimated %s · actually freed %s · moved to trash %s\n", format.Bytes(res.Estimated), freed, format.Bytes(res.ToTrash))
}

func writeJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func dryRunJSON(p clean.Plan) map[string]any {
	type item struct {
		ID     string     `json:"id"`
		Name   string     `json:"name"`
		Risk   rules.Risk `json:"risk"`
		Bytes  int64      `json:"bytes"`
		How    string     `json:"how"`
		Action string     `json:"action"`
	}
	type excl struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Reason string `json:"reason"`
	}
	items, excluded := []item{}, []excl{}
	for _, pl := range p.Items {
		items = append(items, item{pl.Item.ID, pl.Item.Name, pl.Item.Risk, pl.Item.Bytes, pl.How, string(pl.Action)})
	}
	for _, x := range p.Excluded {
		excluded = append(excluded, excl{x.Item.ID, x.Item.Name, x.Reason})
	}
	missing := p.Missing
	if missing == nil {
		missing = []string{}
	}
	return map[string]any{
		"dry_run": true, "items": items, "excluded": excluded, "missing": missing,
		"backup_not_named": p.BackupNotNamed, "frees_now": p.FreesNow, "to_trash": p.ToTrash,
	}
}

func runJSON(plan clean.Plan, res clean.Result) map[string]any {
	type item struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Action string `json:"action"`
		Status string `json:"status"`
		Reason string `json:"reason"`
		Bytes  int64  `json:"bytes"`
		Entry  string `json:"entry"`
	}
	items := []item{}
	for _, it := range res.Items {
		items = append(items, item{it.ID, it.Name, string(it.Action), string(it.Status), it.Reason, it.Bytes, it.Entry})
	}
	type excl struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Reason string `json:"reason"`
		Named  bool   `json:"named"`
	}
	excluded := []excl{}
	for _, x := range plan.Excluded {
		excluded = append(excluded, excl{x.Item.ID, x.Item.Name, x.Reason, x.Named})
	}
	var freedErr any
	if res.FreedErr != nil {
		freedErr = res.FreedErr.Error()
	}
	return map[string]any{
		"run_id": res.RunID, "items": items, "excluded": excluded, "freed_error": freedErr,
		"done": count(res, clean.StatusDone), "partial": count(res, clean.StatusPartial),
		"skipped": count(res, clean.StatusSkipped), "failed": count(res, clean.StatusFailed),
		"declined":  count(res, clean.StatusDeclined),
		"estimated": res.Estimated, "freed": res.Freed, "to_trash": res.ToTrash,
		"interrupted": res.Interrupted,
	}
}
