package clean

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/runlog"
	"github.com/ChafikGhourabi/devsweep/internal/testfs"
	"github.com/ChafikGhourabi/devsweep/internal/volume"
)

type fakeLog struct {
	mu      sync.Mutex
	entries []runlog.Entry
	fail    func(runlog.Entry) bool
}

func (l *fakeLog) Append(e runlog.Entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil && l.fail(e) {
		return errors.New("disk full")
	}
	l.entries = append(l.entries, e)
	return nil
}

func (l *fakeLog) last() runlog.Entry { return l.entries[len(l.entries)-1] }

func (l *fakeLog) has(action, result string) bool {
	return slices.ContainsFunc(l.entries, func(e runlog.Entry) bool { return e.Action == action && e.Result == result })
}

type fakeTrash struct {
	moved    [][]string
	exported []string
	err      error
	hook     func()
}

func (f *fakeTrash) Move(_ context.Context, _ audit.Item, resolved []string) (string, error) {
	if f.hook != nil {
		f.hook()
	}
	f.moved = append(f.moved, resolved)
	if f.err != nil {
		return "", f.err
	}
	return "20260101-000000-1", nil
}

func (f *fakeTrash) ExportDockerVolume(_ context.Context, _ execx.Runner, it audit.Item) (string, error) {
	f.exported = append(f.exported, it.ID)
	if f.err != nil {
		return "", f.err
	}
	return "20260101-000000-2", nil
}

func (f *fakeTrash) PurgeExpired(context.Context, int) ([]string, int64, error) { return nil, 0, nil }

type stubBusy struct{ busy bool }

func (s stubBusy) Check(context.Context, rules.BusySpec) (bool, string) {
	return s.busy, "tool running"
}

type recProv struct {
	id string
	fn func() (audit.Recheck, error)
}

func (p recProv) Info() audit.ProviderInfo { return audit.ProviderInfo{ID: p.id} }
func (recProv) Collect(context.Context, audit.Env) ([]audit.Candidate, error) {
	return nil, nil
}
func (p recProv) Recheck(context.Context, audit.Env, audit.Item) (audit.Recheck, error) {
	return p.fn()
}

type rig struct {
	w   *testfs.World
	e   *Engine
	log *fakeLog
	tr  *fakeTrash
	run *execx.FakeRunner
}

func newRig(t *testing.T) *rig {
	t.Helper()
	w := testfs.NewWorld(t)
	run := &execx.FakeRunner{Out: map[string][]byte{}, Err: map[string]error{}, Missing: map[string]bool{}}
	lg, tr := &fakeLog{}, &fakeTrash{}
	return &rig{w: w, log: lg, tr: tr, run: run, e: &Engine{
		Rules:     []rules.Rule{{ID: "r"}},
		Env:       audit.Env{Home: w.Home, GOOS: "linux", Runner: run, Busy: stubBusy{}},
		Runner:    run,
		Trash:     tr,
		Log:       lg,
		Protected: []string{w.State},
		RunID:     "run-1",
	}}
}

func (r *rig) dir(rel string, size int) string {
	r.w.WriteFile(filepath.Join(rel, "f"), size)
	return filepath.Join(r.w.Home, rel)
}

func del(id, p string, bytes int64) Planned {
	it := audit.Item{ID: id, RuleID: "r", Name: id, Risk: rules.Safe, Paths: []string{p}, Bytes: bytes}
	return Planned{Item: it, Action: ActionDelete, How: "delete"}
}

func withRule(pl Planned, id string) Planned { pl.Item.RuleID = id; return pl }

func one(plan ...Planned) Plan { return Plan{Items: plan} }

func (r *rig) do(plan Plan, ap Approver) Result {
	return r.e.Run(context.Background(), plan, ap)
}

func gone(p string) bool { _, err := os.Lstat(p); return os.IsNotExist(err) }

func wantStatus(t *testing.T, res Result, i int, st Status, reason string) {
	t.Helper()
	if i >= len(res.Items) {
		t.Fatalf("only %d items: %+v", len(res.Items), res.Items)
	}
	it := res.Items[i]
	if it.Status != st || (reason != "" && !strings.Contains(it.Reason, reason)) {
		t.Fatalf("item %d = %+v, want %s %q", i, it, st, reason)
	}
}

func TestRunDeletesPaths(t *testing.T) {
	r := newRig(t)
	p := r.dir("cache", 100)
	res := r.do(one(del("a", p, 1234)), nil)
	wantStatus(t, res, 0, StatusDone, "")
	if !gone(p) || res.Estimated != 1234 || res.Items[0].Bytes != 1234 || res.ExitCode() != 0 || res.RunID != "run-1" {
		t.Fatalf("%+v", res)
	}
	if len(r.log.entries) != 2 {
		t.Fatalf("log = %+v", r.log.entries)
	}
	s, d := r.log.entries[0], r.log.entries[1]
	if s.Action != "clean" || s.Result != "started" || d.Action != "clean" || d.Result != "ok" || d.Bytes != 1234 || d.Paths[0] != p || d.Run != "run-1" {
		t.Fatalf("log = %+v", r.log.entries)
	}
}

func cmdItem(id string, targets []string, paths []string, clean ...string) Planned {
	it := audit.Item{ID: id, RuleID: "r", Name: id, Risk: rules.Safe, Clean: clean, Targets: targets, Paths: paths, Bytes: 5}
	return Planned{Item: it, Action: ActionCommand}
}

func TestRunCommandItem(t *testing.T) {
	r := newRig(t)
	r.run.Out["tool clean"] = nil
	res := r.do(one(cmdItem("c", nil, nil, "tool", "clean")), nil)
	wantStatus(t, res, 0, StatusDone, "")
	if !slices.Equal(r.run.Calls, []string{"tool clean"}) {
		t.Fatalf("calls %v", r.run.Calls)
	}

	// targets: only live ones, in chunks of 50
	r2 := newRig(t)
	var all, live []string
	for i := range 120 {
		all = append(all, fmt.Sprintf("t%03d", i))
		if i%2 == 0 {
			live = append(live, fmt.Sprintf("t%03d", i)) // 60 live
		}
	}
	r2.e.Env.Providers = []audit.Provider{recProv{id: "p", fn: func() (audit.Recheck, error) { return audit.Recheck{Targets: live}, nil }}}
	for _, chunk := range [][]string{live[:50], live[50:]} {
		r2.run.Out["tool rm "+strings.Join(chunk, " ")] = nil
	}
	res = r2.do(one(withRule(cmdItem("c", all, nil, "tool", "rm"), "p")), nil)
	wantStatus(t, res, 0, StatusDone, "")
	wantCalls := []string{"tool rm " + strings.Join(live[:50], " "), "tool rm " + strings.Join(live[50:], " ")}
	if !slices.Equal(r2.run.Calls, wantCalls) {
		t.Fatalf("calls %v", r2.run.Calls)
	}

	// none live
	r3 := newRig(t)
	r3.e.Env.Providers = []audit.Provider{recProv{id: "p", fn: func() (audit.Recheck, error) { return audit.Recheck{Targets: []string{}}, nil }}}
	res = r3.do(one(withRule(cmdItem("c", all[:3], nil, "tool", "rm"), "p")), nil)
	wantStatus(t, res, 0, StatusSkipped, "nothing left to remove")
	if len(r3.run.Calls) != 0 {
		t.Fatalf("calls %v", r3.run.Calls)
	}
}

func TestRunCommandNoTargetsStillRuns(t *testing.T) {
	r := newRig(t)
	r.e.Env.Providers = []audit.Provider{recProv{id: "p", fn: func() (audit.Recheck, error) { return audit.Recheck{Targets: nil}, nil }}}
	r.run.Out["sim delete unavailable"] = nil
	res := r.do(one(withRule(cmdItem("c", nil, nil, "sim", "delete", "unavailable"), "p")), nil)
	wantStatus(t, res, 0, StatusDone, "")
	if !slices.Equal(r.run.Calls, []string{"sim delete unavailable"}) {
		t.Fatalf("calls %v", r.run.Calls)
	}
}

func TestRunCommandBinaryMissing(t *testing.T) {
	r := newRig(t)
	r.run.Missing["tool"] = true
	p := r.dir("cache", 10)
	res := r.do(one(cmdItem("c", nil, []string{p}, "tool", "clean")), nil)
	wantStatus(t, res, 0, StatusDone, "")
	if !gone(p) || len(r.run.Calls) != 0 {
		t.Fatal("paths were not deleted as a fallback")
	}
	res = r.do(one(cmdItem("c2", nil, nil, "tool", "clean")), nil)
	wantStatus(t, res, 0, StatusSkipped, "tool not found")
	if res.ExitCode() != 2 {
		t.Fatal("exit")
	}
}

func TestRunCommandFailureNoFallback(t *testing.T) {
	r := newRig(t)
	p := r.dir("cache", 10)
	r.run.Err["tool clean"] = errors.New("exit status 1")
	res := r.do(one(cmdItem("c", nil, []string{p}, "tool", "clean")), nil)
	wantStatus(t, res, 0, StatusFailed, "exit status 1")
	if gone(p) {
		t.Fatal("paths touched after a command failure")
	}
	if !r.log.has("fail", "error") {
		t.Fatalf("log %+v", r.log.entries)
	}
	r.run.Err["tool clean"] = errors.Join(errors.New("signal: killed"), context.DeadlineExceeded)
	res = r.do(one(cmdItem("c", nil, []string{p}, "tool", "clean")), nil)
	wantStatus(t, res, 0, StatusFailed, "timed out")
}

func TestRunZeroTimeoutUsesDefault(t *testing.T) {
	r := newRig(t)
	if r.e.timeout() != 30*time.Minute {
		t.Fatalf("timeout %v", r.e.timeout())
	}
	r.e.CleanTimeout = time.Minute
	if r.e.timeout() != time.Minute {
		t.Fatal("explicit timeout ignored")
	}
}

func trashItem(id string, paths []string, exclude ...string) Planned {
	it := audit.Item{ID: id, RuleID: "r", Name: id, Risk: rules.Backup, Paths: paths, Exclude: exclude, Bytes: 700}
	return Planned{Item: it, Action: ActionTrash}
}

func TestRunBackupMovesToTrash(t *testing.T) {
	r := newRig(t)
	p := r.dir("data", 10)
	res := r.do(one(trashItem("b", []string{p})), nil)
	wantStatus(t, res, 0, StatusDone, "")
	real, _ := filepath.EvalSymlinks(p)
	if len(r.tr.moved) != 1 || r.tr.moved[0][0] != real || gone(p) {
		t.Fatalf("moved %v", r.tr.moved)
	}
	if res.ToTrash != 700 || res.Estimated != 0 || res.Items[0].Entry == "" || res.ExitCode() != 0 {
		t.Fatalf("%+v", res)
	}
	if r.log.entries[0].Action != "trash" || r.log.last().Entry == "" {
		t.Fatalf("log %+v", r.log.entries)
	}

	res = r.do(one(trashItem("b2", []string{p}, filepath.Join(p, "f"))), nil)
	wantStatus(t, res, 0, StatusSkipped, "contains excluded paths")
	if len(r.tr.moved) != 1 {
		t.Fatal("Move called for an item with exclusions")
	}

	r.tr.err = errors.New("cannot trash on this volume")
	res = r.do(one(trashItem("b3", []string{p})), nil)
	wantStatus(t, res, 0, StatusFailed, "cannot trash")
	if res.ToTrash != 0 {
		t.Fatal("failed move counted")
	}
}

func TestRunExportItem(t *testing.T) {
	r := newRig(t)
	pl := Planned{Item: audit.Item{ID: "docker/vol", RuleID: "docker", Name: "vol", Risk: rules.Backup, Targets: []string{"vol"}, Bytes: 9}, Action: ActionExport}
	r.e.Env.Providers = []audit.Provider{recProv{id: "docker", fn: func() (audit.Recheck, error) { return audit.Recheck{Targets: []string{"vol"}}, nil }}}
	res := r.do(one(pl), nil)
	wantStatus(t, res, 0, StatusDone, "")
	if !slices.Equal(r.tr.exported, []string{"docker/vol"}) || res.ToTrash != 9 || res.Items[0].Entry == "" {
		t.Fatalf("%+v", res)
	}
	r.tr.err = errors.New("not enough free space to export vol")
	res = r.do(one(pl), nil)
	wantStatus(t, res, 0, StatusFailed, "not enough free space")
}

func TestRunRecheckBusy(t *testing.T) {
	r := newRig(t)
	p := r.dir("cache", 10)
	r.e.Rules = []rules.Rule{{ID: "r", Busy: rules.BusySpec{Processes: []string{"tool"}}}}
	r.e.Env.Busy = stubBusy{busy: true}
	res := r.do(one(del("a", p, 5)), nil)
	wantStatus(t, res, 0, StatusSkipped, "in use: tool running")
	if gone(p) || !r.log.has("skip", "ok") {
		t.Fatal("busy item touched or not logged")
	}

	pl := withRule(cmdItem("c", nil, nil, "tool", "x"), "p")
	for _, c := range []struct {
		rc     audit.Recheck
		err    error
		reason string
	}{
		{audit.Recheck{Busy: true, BusyReason: "daemon up"}, nil, "in use: daemon up"},
		{audit.Recheck{}, errors.New("boom"), "could not re-check: boom"},
		{audit.Recheck{}, audit.ErrGone, "no longer present"},
	} {
		r.e.Env.Providers = []audit.Provider{recProv{id: "p", fn: func() (audit.Recheck, error) { return c.rc, c.err }}}
		res = r.do(one(pl), nil)
		wantStatus(t, res, 0, StatusSkipped, c.reason)
	}
	if len(r.run.Calls) != 0 {
		t.Fatal("command ran")
	}
}

func TestRunPathChangedAfterPlan(t *testing.T) {
	r := newRig(t)
	canary := filepath.Join(r.w.Canary, "dir")

	// folder replaced by a symlink to the canary
	p := r.dir("cache", 10)
	pl := del("a", p, 1)
	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	r.w.Symlink(canary, p)
	res := r.do(one(pl), nil)
	wantStatus(t, res, 0, StatusSkipped, "is a symlink: "+p)
	if !r.log.has("skip", "ok") {
		t.Fatalf("log %+v", r.log.entries)
	}

	// swapped intermediate directory, stale project with a scope
	scope := filepath.Join(r.w.Home, "Projects")
	r.w.WriteFile("Projects/proj/node_modules/f", 1)
	np := filepath.Join(scope, "proj", "node_modules")
	pl = del("s", np, 1)
	pl.Item.Scope = scope
	if err := os.RemoveAll(filepath.Join(scope, "proj")); err != nil {
		t.Fatal(err)
	}
	r.w.Symlink(r.w.Canary, filepath.Join(scope, "proj"))
	res = r.do(one(pl), nil)
	wantStatus(t, res, 0, StatusSkipped, "path goes through a symlink")

	// replaced by Home
	h := r.dir("h", 1)
	pl = del("h", h, 1)
	_ = os.RemoveAll(h)
	r.w.Symlink(r.w.Home, h)
	res = r.do(one(pl), nil)
	wantStatus(t, res, 0, StatusSkipped, "unsafe path")

	// replaced by a symlink into the state directory
	st := r.dir("st", 1)
	pl = del("st", st, 1)
	_ = os.RemoveAll(st)
	inState := filepath.Join(r.w.State, "trash")
	if err := os.MkdirAll(inState, 0o700); err != nil {
		t.Fatal(err)
	}
	r.w.Symlink(inState, st)
	res = r.do(one(pl), nil)
	wantStatus(t, res, 0, StatusSkipped, "")
	if !strings.Contains(res.Items[0].Reason, "(devsweep state)") && !strings.Contains(res.Items[0].Reason, "is a symlink") {
		t.Fatalf("reason %q", res.Items[0].Reason)
	}
	if _, err := os.Stat(inState); err != nil {
		t.Fatal("state touched")
	}
	if _, err := os.Stat(filepath.Join(canary, "nested", "canary.txt")); err != nil {
		t.Fatal("canary touched")
	}
}

func TestRunPathInStateDirSkipped(t *testing.T) {
	r := newRig(t)
	p := filepath.Join(r.w.State, "trash")
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	// state lives outside home here; also protect a folder inside home
	inHome := r.dir(".local/state/devsweep", 1)
	r.e.Protected = append(r.e.Protected, inHome)
	res := r.do(one(del("a", inHome, 1)), nil)
	wantStatus(t, res, 0, StatusSkipped, "(devsweep state)")
	if gone(inHome) {
		t.Fatal("state removed")
	}
}

func TestRunAlreadyRemoved(t *testing.T) {
	r := newRig(t)
	p := r.dir("cache", 10)
	pl := del("a", p, 99)
	_ = os.RemoveAll(p)
	res := r.do(one(pl), nil)
	wantStatus(t, res, 0, StatusSkipped, "already removed")
	if res.Items[0].Bytes != 0 || res.Estimated != 0 || len(r.log.entries) != 1 || r.log.last().Action != "skip" {
		t.Fatalf("%+v log %+v", res, r.log.entries)
	}
	// a trash item whose paths are all gone is skipped too and never moved
	tp := r.dir("t", 1)
	tpl := trashItem("t", []string{tp})
	_ = os.RemoveAll(tp)
	res = r.do(one(tpl), nil)
	wantStatus(t, res, 0, StatusSkipped, "already removed")
	if len(r.tr.moved) != 0 || res.ToTrash != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestRunPartialRemove(t *testing.T) {
	r := newRig(t)
	r.w.WriteFile("c/sub/f", 10)
	r.w.WriteFile("c/other", 10)
	sub := filepath.Join(r.w.Home, "c", "sub")
	// an entry that stays: swap nothing; make c itself undeletable by locking home
	_ = sub
	p := filepath.Join(r.w.Home, "c")
	if err := os.Chmod(r.w.Home, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.w.Home, 0o755) })
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	res := r.do(one(del("a", p, 20)), nil)
	wantStatus(t, res, 0, StatusPartial, "")
	if res.Items[0].Reason == "" || res.ExitCode() != 2 {
		t.Fatalf("%+v", res)
	}
	if !r.log.has("clean", "partial") || r.log.last().Error == "" {
		t.Fatalf("log %+v", r.log.entries)
	}
}

func TestRunDeclinedAndQuit(t *testing.T) {
	r := newRig(t)
	a, b, c := r.dir("a", 1), r.dir("b", 1), r.dir("c", 1)
	plan := one(del("a", a, 1), del("b", b, 1), del("c", c, 1))
	res := r.do(plan, func(p Planned) Decision {
		if p.Item.ID == "b" {
			return No
		}
		return Yes
	})
	wantStatus(t, res, 1, StatusDeclined, "")
	if !gone(a) || gone(b) || !gone(c) || res.ExitCode() != 0 || !r.log.has("skip", "declined") {
		t.Fatalf("%+v", res)
	}

	r = newRig(t)
	a, b, c = r.dir("a", 1), r.dir("b", 1), r.dir("c", 1)
	res = r.do(one(del("a", a, 1), del("b", b, 1), del("c", c, 1)), func(p Planned) Decision {
		if p.Item.ID == "b" {
			return Quit
		}
		return Yes
	})
	if len(res.Items) != 1 || !res.Quit || !gone(a) || gone(b) || gone(c) || res.ExitCode() != 0 {
		t.Fatalf("%+v", res)
	}

	// an attempted item that failed makes it 2
	r = newRig(t)
	r.run.Err["tool x"] = errors.New("bad")
	res = r.do(one(cmdItem("c", nil, nil, "tool", "x"), del("z", r.dir("z", 1), 1)), func(p Planned) Decision {
		if p.Item.ID == "z" {
			return Quit
		}
		return Yes
	})
	if !res.Quit || res.ExitCode() != 2 {
		t.Fatalf("%+v", res)
	}
}

func TestRunInterrupted(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cr := &cancelRunner{FakeRunner: r.run, cancel: cancel}
	r.e.Runner = cr
	later := r.dir("later", 1)
	res := r.e.Run(ctx, one(cmdItem("c", nil, nil, "tool", "x"), del("later", later, 1)), nil)
	wantStatus(t, res, 0, StatusFailed, "interrupted")
	if !res.Interrupted || res.ExitCode() != 130 || len(res.Items) != 1 || gone(later) {
		t.Fatalf("%+v", res)
	}

	// cancel from the approver while a delete item is about to run: it completes, the next never starts
	r = newRig(t)
	ctx, cancel = context.WithCancel(context.Background())
	a, b := r.dir("a", 1), r.dir("b", 1)
	res = r.e.Run(ctx, one(del("a", a, 1), del("b", b, 1)), func(Planned) Decision { cancel(); return Yes })
	wantStatus(t, res, 0, StatusDone, "")
	if !gone(a) || gone(b) || !res.Interrupted || res.ExitCode() != 130 || len(res.Items) != 1 {
		t.Fatalf("%+v", res)
	}
}

type cancelRunner struct {
	*execx.FakeRunner
	cancel func()
}

func (c *cancelRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	c.cancel()
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRunKilledMidItemLeavesStartedLine(t *testing.T) {
	r := newRig(t)
	p := r.dir("data", 1)
	r.tr.hook = runtime.Goexit
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.do(one(trashItem("b", []string{p})), nil)
	}()
	<-done
	if len(r.log.entries) != 1 || r.log.last().Result != "started" || r.log.last().Action != "trash" {
		t.Fatalf("log %+v", r.log.entries)
	}
}

func TestRunLogFailureStopsBeforeNextItem(t *testing.T) {
	r := newRig(t)
	a, b := r.dir("a", 1), r.dir("b", 1)
	r.log.fail = func(e runlog.Entry) bool { return e.Item == "b" && e.Result == "started" }
	res := r.do(one(del("a", a, 1), del("b", b, 1)), nil)
	if res.LogErr == nil || res.ExitCode() != 2 || !gone(a) || gone(b) {
		t.Fatalf("%+v", res)
	}
}

func TestRunFreedSpace(t *testing.T) {
	r := newRig(t)
	p := r.dir("cache", 10)
	tp := r.dir("data", 10)
	var calls [][]string
	r.e.sample = func(ps []string) ([]volume.Probe, error) {
		calls = append(calls, slices.Clone(ps))
		free := uint64(1000)
		if len(calls) > 1 {
			free = 5000
		}
		return []volume.Probe{{Path: "x", Dev: 1, Free: free}}, nil
	}
	res := r.do(one(del("a", p, 1), trashItem("b", []string{tp})), nil)
	if len(calls) != 2 || res.Freed != 4000 {
		t.Fatalf("calls %v res %+v", calls, res)
	}
	for _, c := range calls {
		if !slices.Contains(c, p) || !slices.Contains(c, tp) || !slices.Contains(c, r.w.Home) {
			t.Fatalf("sampled %v", c)
		}
	}
	if res.ToTrash != 700 {
		t.Fatalf("%+v", res)
	}
}

func TestRunNeverTouchesOutside(t *testing.T) {
	r := newRig(t)
	victim := filepath.Join(r.w.Canary, "dir")
	res := r.do(one(del("a", victim, 1)), nil)
	wantStatus(t, res, 0, StatusSkipped, "(outside home)")
	if !strings.Contains(res.Items[0].Reason, "unsafe path: ") {
		t.Fatalf("reason %q", res.Items[0].Reason)
	}
	if _, err := os.Stat(filepath.Join(victim, "nested", "canary.txt")); err != nil {
		t.Fatal("canary touched")
	}
}

func TestRunPlanSkipsAndExitCodes(t *testing.T) {
	r := newRig(t)
	plan := Plan{
		Missing:  []string{"gone-rule"},
		Excluded: []Excluded{{Item: audit.Item{ID: "x", Name: "X"}, Reason: "in use: y", Named: true}, {Item: audit.Item{ID: "q"}, Reason: "not named"}},
	}
	res := r.do(plan, nil)
	if len(res.Items) != 2 || res.Items[0].Reason != "nothing found for gone-rule" || res.Items[1].Reason != "in use: y" || res.ExitCode() != 2 {
		t.Fatalf("%+v", res)
	}
	if (Result{}).ExitCode() != 0 || (Result{Items: []ItemResult{{Status: StatusDeclined}}}).ExitCode() != 0 {
		t.Fatal("exit 0 cases")
	}
}

type plainProv struct{ id string }

func (p plainProv) Info() audit.ProviderInfo { return audit.ProviderInfo{ID: p.id} }
func (plainProv) Collect(context.Context, audit.Env) ([]audit.Candidate, error) {
	return nil, nil
}

func TestRunFailsClosedWhenItCannotRecheck(t *testing.T) {
	// targets, provider without a Rechecker
	r := newRig(t)
	r.e.Env.Providers = []audit.Provider{plainProv{id: "p"}}
	res := r.do(one(withRule(cmdItem("c", []string{"a", "b"}, nil, "tool", "rm"), "p")), nil)
	wantStatus(t, res, 0, StatusSkipped, "could not re-check: no re-check available")
	if len(r.run.Calls) != 0 {
		t.Fatalf("calls %v", r.run.Calls)
	}
	// targets, rule item
	res = r.do(one(cmdItem("c", []string{"a"}, nil, "tool", "rm")), nil)
	wantStatus(t, res, 0, StatusSkipped, "could not re-check: no re-check available")

	// rule with a busy spec but no busy checker
	p := r.dir("cache", 1)
	r.e.Rules = []rules.Rule{{ID: "r", Busy: rules.BusySpec{Processes: []string{"tool"}}}}
	r.e.Env.Busy = nil
	res = r.do(one(del("a", p, 1)), nil)
	wantStatus(t, res, 0, StatusSkipped, "could not check busy state")
	if gone(p) {
		t.Fatal("deleted without a busy check")
	}

	// neither a rule nor a provider
	res = r.do(one(withRule(del("u", p, 1), "mystery")), nil)
	wantStatus(t, res, 0, StatusSkipped, "could not re-check: unknown rule mystery")
	if gone(p) {
		t.Fatal("deleted an item of an unknown rule")
	}
}

func TestRunFreedErrSurfaced(t *testing.T) {
	for _, failOn := range []int{1, 2} {
		r := newRig(t)
		p := r.dir("cache", 1)
		n := 0
		r.e.sample = func([]string) ([]volume.Probe, error) {
			n++
			if n == failOn {
				return nil, errors.New("statfs failed")
			}
			return []volume.Probe{{Dev: 1, Free: uint64(1000 * n)}}, nil
		}
		res := r.do(one(del("a", p, 1)), nil)
		wantStatus(t, res, 0, StatusDone, "")
		if res.FreedErr == nil || res.Freed != 0 {
			t.Fatalf("failOn %d: %+v", failOn, res)
		}
	}
}

func TestRunFailedVersusPartial(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	// nothing removed (a single file in a read-only home): failed;
	// TestRunPartialRemove covers some removed: partial.
	r := newRig(t)
	single := r.w.WriteFile("single", 1)
	t.Cleanup(func() { _ = os.Chmod(r.w.Home, 0o755) })
	if err := os.Chmod(r.w.Home, 0o555); err != nil {
		t.Fatal(err)
	}
	res := r.do(one(del("a", single, 1)), nil)
	wantStatus(t, res, 0, StatusFailed, "")
	if !r.log.has("fail", "error") || gone(single) {
		t.Fatalf("%+v log %+v", res, r.log.entries)
	}
}

func TestRunDeclinedLogFailure(t *testing.T) {
	r := newRig(t)
	r.log.fail = func(e runlog.Entry) bool { return e.Result == "declined" }
	res := r.do(one(del("a", r.dir("a", 1), 1)), func(Planned) Decision { return No })
	if res.LogErr == nil || len(res.Items) != 1 || res.Items[0].Status != StatusDeclined {
		t.Fatalf("%+v", res)
	}
}

func TestRunFallbackDeleteChecksHome(t *testing.T) {
	r := newRig(t)
	r.run.Missing["tool"] = true
	victim := filepath.Join(r.w.Canary, "dir")
	res := r.do(one(cmdItem("c", nil, []string{victim}, "tool", "clean")), nil)
	wantStatus(t, res, 0, StatusSkipped, "(outside home)")
}
