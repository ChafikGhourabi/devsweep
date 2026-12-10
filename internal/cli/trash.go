package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/ChafikGhourabi/devsweep/internal/format"
	"github.com/ChafikGhourabi/devsweep/internal/lock"
	"github.com/ChafikGhourabi/devsweep/internal/runlog"
	"github.com/ChafikGhourabi/devsweep/internal/trash"
)

var olderThanRe = regexp.MustCompile(`^[0-9]+d$`)

func newTrashCmd(out io.Writer, deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "trash", Short: "List, restore or purge what clean moved to the trash"}

	var asJSON bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List trash entries (writes nothing)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTrashList(cmd, out, deps, asJSON)
		},
	}
	list.Flags().BoolVar(&asJSON, "json", false, "print JSON")

	restore := &cobra.Command{
		Use:   "restore <entry-id>",
		Short: "Move a trash entry back to where it came from",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTrashRestore(cmd, out, deps, args[0])
		},
	}

	var older string
	var yes bool
	purge := &cobra.Command{
		Use:   "purge",
		Short: "Permanently delete trash entries (all, or older than N days)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			days := 0
			if cmd.Flags().Changed("older-than") {
				if !olderThanRe.MatchString(older) {
					return fmt.Errorf("invalid --older-than %q (use <N>d, for example 30d)", older)
				}
				n, err := strconv.Atoi(older[:len(older)-1])
				if err != nil {
					return fmt.Errorf("invalid --older-than %q (use <N>d, for example 30d)", older)
				}
				if n < 1 {
					return errors.New("older-than must be at least 1 day")
				}
				days = n
			}
			return runTrashPurge(cmd, out, deps, days, yes)
		},
	}
	purge.Flags().StringVar(&older, "older-than", "", "purge only entries older than <N>d, without asking")
	purge.Flags().BoolVar(&yes, "yes", false, "skip the confirmation")

	cmd.AddCommand(list, restore, purge)
	return cmd
}

func runTrashList(cmd *cobra.Command, out io.Writer, deps Deps, asJSON bool) error {
	errw := cmd.ErrOrStderr()
	st, err := deps.resolve()
	if err != nil {
		return err
	}
	if st.RootsErr != nil {
		return fmt.Errorf("trash: %w", st.RootsErr)
	}
	infos, err := st.Trash.List(cmd.Context())
	if err != nil {
		return err
	}
	now := st.Env.Now
	if now.IsZero() {
		now = time.Now()
	}
	retention := time.Duration(st.Cfg.TrashRetentionDays) * 24 * time.Hour
	if asJSON {
		type entry struct {
			ID      string    `json:"id"`
			Name    string    `json:"name"`
			Kind    string    `json:"kind"`
			Bytes   int64     `json:"bytes"`
			Created time.Time `json:"created"`
			Expires time.Time `json:"expires"`
			Paths   []string  `json:"paths"`
		}
		es := []entry{}
		for _, in := range infos {
			ps := []string{}
			for _, mv := range in.Paths {
				ps = append(ps, mv.Original)
			}
			es = append(es, entry{in.ID, in.Name, string(in.Kind), in.SizeNow, in.Created, in.Created.Add(retention), ps})
		}
		noteUnreadable(errw, st)
		return writeJSON(out, es)
	}
	if len(infos) == 0 {
		fmt.Fprintln(out, "trash is empty")
		noteUnreadable(errw, st)
		return nil
	}
	rows := [][]string{{"ID", "NAME", "KIND", "SIZE", "AGE", "EXPIRES"}}
	for _, in := range infos {
		name := in.Name
		if in.Pending {
			name += " (incomplete)"
		}
		expires := expiresIn(in.Created.Add(retention).Sub(now))
		rows = append(rows, []string{in.ID, name, string(in.Kind), format.Bytes(in.SizeNow), format.Age(now.Sub(in.Created)), expires})
	}
	format.Table(out, rows)
	noteUnreadable(errw, st)
	return nil
}

// expiresIn renders the time left, day-granular: "in 12d", "today", "expired".
func expiresIn(left time.Duration) string {
	switch days := int(left.Hours() / 24); {
	case left <= 0:
		return "expired"
	case days < 1:
		return "today"
	default:
		return fmt.Sprintf("in %dd", days)
	}
}

// noteUnreadable tells the user about entries that cannot be read. Those are
// never listed, restored or purged.
func noteUnreadable(errw io.Writer, st state) {
	if n, err := st.Trash.Unreadable(); err == nil && n > 0 {
		fmt.Fprintf(errw, "%d unreadable trash entries skipped\n", n)
	}
}

var errTrashLockHeld = errors.New("another devsweep clean, restore or purge is running")

// openLocked takes the lock and opens the log; release must be deferred.
func openLocked(st state) (lg *runlog.Log, release func(), err error) {
	lk, err := lock.Acquire(filepath.Join(st.Dirs.State, "lock"))
	switch {
	case errors.Is(err, lock.ErrHeld):
		return nil, nil, errTrashLockHeld
	case err != nil:
		return nil, nil, err
	}
	lg, err = runlog.Open(filepath.Join(st.Dirs.State, "log.jsonl"))
	if err != nil {
		_ = lk.Release()
		return nil, nil, err
	}
	return lg, func() { _ = lg.Close(); _ = lk.Release() }, nil
}

func runTrashRestore(cmd *cobra.Command, out io.Writer, deps Deps, id string) error {
	ctx := cmd.Context()
	errw := cmd.ErrOrStderr()
	st, err := deps.resolve()
	if err != nil {
		return err
	}
	warnConfig(errw, st.ConfigWarnings)
	if st.RootsErr != nil {
		return fmt.Errorf("trash: %w", st.RootsErr)
	}
	// An unknown id fails before the lock, so nothing is created.
	if _, err := st.Trash.Manifest(id); err != nil {
		return err
	}
	lg, release, err := openLocked(st)
	if err != nil {
		return err
	}
	defer release()
	longRunner(st)

	pre, err := st.Trash.Manifest(id)
	if err != nil {
		return err
	}
	runID := runlog.NewRunID(time.Now())
	e := runlog.Entry{
		Time: time.Now(), Run: runID, Action: runlog.ActionRestore, Entry: id,
		Item: pre.ItemID, Rule: pre.RuleID, Bytes: pre.Bytes, Result: runlog.ResultStarted,
	}
	for _, mv := range pre.Paths {
		e.Paths = append(e.Paths, mv.Original)
	}
	if err := lg.Append(e); err != nil {
		return err
	}
	finish := func(result string, rerr error) {
		e.Time, e.Result = time.Now(), result
		if rerr != nil {
			e.Error = rerr.Error()
		}
		if lerr := lg.Append(e); lerr != nil {
			fmt.Fprintf(errw, "warning: could not write log: %v\n", lerr)
		}
	}

	m, err := st.Trash.Restore(ctx, id)
	switch {
	case err == nil:
		finish(runlog.ResultOK, nil)
		if m.Kind == trash.KindDocker && m.Docker != nil {
			fmt.Fprintf(out, "restored docker volume %s\n", m.Docker.Name)
		} else {
			fmt.Fprintf(out, "restored %s (%d paths)\n", m.Name, len(m.Paths))
		}
		return nil
	case m.ID != "":
		// Moved back, but not completely or not cleanly: partial.
		finish(runlog.ResultPartial, err)
		return &ExitError{Code: 2, Err: err}
	default:
		finish(runlog.ResultError, err)
		return err
	}
}

func runTrashPurge(cmd *cobra.Command, out io.Writer, deps Deps, days int, yes bool) error {
	ctx := cmd.Context()
	errw := cmd.ErrOrStderr()
	st, err := deps.resolve()
	if err != nil {
		return err
	}
	warnConfig(errw, st.ConfigWarnings)
	if st.RootsErr != nil {
		return fmt.Errorf("trash: %w", st.RootsErr)
	}
	if days == 0 && !yes && !deps.stdinIsTerminal() {
		return errors.New("purge needs a terminal to confirm; use --yes")
	}
	lg, release, err := openLocked(st)
	if err != nil {
		return err
	}
	defer release()

	runID := runlog.NewRunID(time.Now())
	entry := func(id, result string, perr error) error {
		e := runlog.Entry{Time: time.Now(), Run: runID, Action: runlog.ActionPurge, Entry: id, Result: result}
		if perr != nil {
			e.Error = perr.Error()
		}
		return lg.Append(e)
	}

	if days > 0 {
		return purgeOlderThan(ctx, out, errw, st, days, entry, deps.AfterPurgeEntry)
	}

	infos, err := st.Trash.List(ctx)
	if err != nil {
		return err
	}
	noteUnreadable(errw, st)
	if len(infos) == 0 {
		fmt.Fprintln(out, "trash is empty")
		return nil
	}
	if !yes {
		var sum int64
		for _, in := range infos {
			sum += in.SizeNow
		}
		pr := &prompter{r: bufio.NewReader(deps.stdin()), out: out}
		ans, err := pr.ask(ctx, fmt.Sprintf("Purge %d entries, %s? [y/N]", len(infos), format.Bytes(sum)))
		if err != nil {
			return err
		}
		if !isYes(ans) {
			fmt.Fprintln(out, "nothing purged")
			return nil
		}
	}
	ids := make([]string, 0, len(infos))
	for _, in := range infos {
		ids = append(ids, in.ID)
	}
	return purgeEach(ctx, out, errw, st, ids, entry, deps.AfterPurgeEntry)
}

func purgeOlderThan(ctx context.Context, out, errw io.Writer, st state, days int, entry func(id, result string, err error) error, hook func(string)) error {
	ids, err := st.Trash.Expired(days)
	if err != nil {
		return err
	}
	return purgeEach(ctx, out, errw, st, ids, entry, hook)
}

// purgeEach purges the ids one by one, write-ahead: ctx check, "started",
// Purge, then "ok" or "error". If a started line cannot be written the
// partial summary is printed and the error returned.
func purgeEach(ctx context.Context, out, errw io.Writer, st state, ids []string, entry func(id, result string, err error) error, hook func(string)) error {
	var purged, failed int
	var freed int64
	var interrupted error
	for _, id := range ids {
		if interrupted = ctx.Err(); interrupted != nil {
			break
		}
		if err := entry(id, runlog.ResultStarted, nil); err != nil {
			fmt.Fprintf(out, "purged %d entries (freed %s)\n", purged, format.Bytes(freed))
			return err
		}
		n, f, perr := st.Trash.Purge(ctx, []string{id})
		if perr == nil && n == 1 {
			purged++
			freed += f
			perr = entry(id, runlog.ResultOK, nil)
		} else {
			if perr == nil {
				perr = errors.New("not purged")
			}
			failed++
			fmt.Fprintf(errw, "failed to purge %s: %v\n", id, perr)
			perr = entry(id, runlog.ResultError, perr)
		}
		if perr != nil {
			fmt.Fprintf(errw, "warning: could not write log: %v\n", perr)
		}
		if hook != nil {
			hook(id)
		}
	}
	return purgeResult(out, purged, freed, failed, interrupted)
}

func purgeResult(out io.Writer, purged int, freed int64, failed int, interrupted error) error {
	fmt.Fprintf(out, "purged %d entries (freed %s)\n", purged, format.Bytes(freed))
	switch {
	case interrupted != nil:
		return interrupted
	case failed > 0 && purged > 0:
		return &ExitError{Code: 2}
	case failed > 0:
		return &ExitError{Code: 1, Err: errors.New("nothing could be purged")}
	}
	return nil
}
