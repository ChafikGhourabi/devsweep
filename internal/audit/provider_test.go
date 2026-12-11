package audit

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

type fakeProvider struct {
	info  ProviderInfo
	cands []Candidate
	err   error
}

func (f fakeProvider) Info() ProviderInfo { return f.info }
func (f fakeProvider) Collect(context.Context, Env) ([]Candidate, error) {
	return f.cands, f.err
}

func fake(cands ...Candidate) fakeProvider {
	return fakeProvider{info: ProviderInfo{ID: "fake", Name: "Fake", Category: "tools"}, cands: cands}
}

func withProviders(e Env, ps ...Provider) Env {
	e.Providers = ps
	return e
}

func TestProviderPathCandidateMeasured(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "data")
	write(t, filepath.Join(dir, "a.bin"), mib)
	p := fake(Candidate{Suffix: "one", Name: "One", Risk: rules.Review, Paths: []string{dir},
		Clean: []string{"fake clean"}, Notes: "n"})
	rep := mustRun(t, nil, withProviders(env(home), p))
	it, ok := byID(rep, "fake/one")
	if !ok {
		t.Fatalf("no item: %+v", rep)
	}
	if it.Category != "tools" || it.Risk != rules.Review || it.RuleID != "fake" || it.Name != "One" ||
		it.Notes != "n" || len(it.Clean) != 1 || !near(it.Bytes, mib) {
		t.Fatalf("item %+v", it)
	}
}

func TestProviderReportedCandidate(t *testing.T) {
	home := t.TempDir()
	p := fake(Candidate{Suffix: "r", Name: "R", Risk: rules.Safe, Bytes: 5 << 20, Clean: []string{"x"}})
	rep := mustRun(t, nil, withProviders(env(home), p))
	it, ok := byID(rep, "fake/r")
	if !ok {
		t.Fatalf("no item: %+v", rep)
	}
	if it.Bytes != 5<<20 || it.Paths == nil || len(it.Paths) != 0 || it.Unreadable == nil ||
		it.Clean == nil || rep.Totals[rules.Safe] != 5<<20 {
		t.Fatalf("item %+v totals %v", it, rep.Totals)
	}
}

func TestProviderReportedZeroDropped(t *testing.T) {
	rep := mustRun(t, nil, withProviders(env(t.TempDir()),
		fake(Candidate{Suffix: "z", Name: "Z", Risk: rules.Safe})))
	if len(rep.Items) != 0 || len(skipReasons(rep, "fake")) != 1 || skipReasons(rep, "fake")[0] != "empty" {
		t.Fatalf("%+v", rep)
	}
}

func TestProviderOwnershipWithRule(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "proj", "node_modules", "a.bin"), mib)
	write(t, filepath.Join(home, "proj", "node_modules", ".cache", "b.bin"), mib)
	r := rule("cache", "x", rules.Safe, "~/proj/node_modules/.cache")
	p := fake(Candidate{Suffix: "nm", Name: "NM", Risk: rules.Review,
		Paths: []string{filepath.Join(home, "proj", "node_modules")}})
	rep := mustRun(t, []rules.Rule{r}, withProviders(env(home), p))
	c, _ := byID(rep, "cache")
	n, _ := byID(rep, "fake/nm")
	if !near(c.Bytes, mib) || !near(n.Bytes, mib) {
		t.Fatalf("cache=%d nm=%d", c.Bytes, n.Bytes)
	}
	if !near(rep.Totals[rules.Safe]+rep.Totals[rules.Review], 2*mib) {
		t.Fatalf("totals %v", rep.Totals)
	}
}

func TestProviderRuleWinsSamePath(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "a.bin"), mib)
	p := fake(Candidate{Suffix: "d", Name: "D", Risk: rules.Review, Paths: []string{filepath.Join(home, "d")}})
	rep := mustRun(t, []rules.Rule{rule("r", "x", rules.Safe, "~/d")}, withProviders(env(home), p))
	if _, ok := byID(rep, "fake/d"); ok {
		t.Fatalf("provider should lose: %+v", rep.Items)
	}
	if got := skipReasons(rep, "fake"); len(got) != 1 || got[0] != "owned by r" {
		t.Fatalf("skips %v", got)
	}
}

func TestProviderIgnoreHonoured(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "in", "a.bin"), mib)
	write(t, filepath.Join(home, "out", "a.bin"), mib)
	write(t, filepath.Join(home, "out", "sub", "b.bin"), mib)
	p := fake(
		Candidate{Suffix: "in", Name: "In", Risk: rules.Safe, Paths: []string{filepath.Join(home, "in")}},
		Candidate{Suffix: "out", Name: "Out", Risk: rules.Safe, Paths: []string{filepath.Join(home, "out")}},
	)
	e := withProviders(env(home), p)
	e.Ignore = []string{filepath.Join(home, "in"), filepath.Join(home, "out", "sub")}
	rep := mustRun(t, nil, e)
	if _, ok := byID(rep, "fake/in"); ok {
		t.Fatal("ignored candidate present")
	}
	o, ok := byID(rep, "fake/out")
	if !ok || !near(o.Bytes, mib) {
		t.Fatalf("out %+v", o)
	}
}

func TestProviderErrorsBecomeSkips(t *testing.T) {
	cases := []struct {
		name string
		p    fakeProvider
		want string
	}{
		{"notfound", fakeProvider{err: ErrNotFound}, "not found"},
		{"notrunning", fakeProvider{err: ErrNotRunning}, "not running"},
		{"wrapped", fakeProvider{err: errors.Join(errors.New("x"), ErrNotFound)}, "not found"},
		{"boom", fakeProvider{err: errors.New("boom")}, "error: boom"},
		{"empty", fakeProvider{}, "empty"},
	}
	for _, c := range cases {
		c.p.info = ProviderInfo{ID: "fake", Category: "tools"}
		rep := mustRun(t, nil, withProviders(env(t.TempDir()), c.p))
		if len(rep.Items) != 0 || len(rep.Skipped) != 1 ||
			rep.Skipped[0] != (Skip{RuleID: "fake", Category: "tools", Reason: c.want}) {
			t.Errorf("%s: %+v", c.name, rep.Skipped)
		}
	}
}

func TestProviderOtherOSSilent(t *testing.T) {
	other := "linux"
	if runtime.GOOS == "linux" {
		other = "darwin"
	}
	p := fake(Candidate{Suffix: "r", Name: "R", Risk: rules.Safe, Bytes: mib, Clean: []string{"x"}})
	p.info.Platforms = []string{other}
	rep := mustRun(t, nil, withProviders(env(t.TempDir()), p))
	if len(rep.Items) != 0 || len(rep.Skipped) != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestProviderAppliesTo(t *testing.T) {
	if !(ProviderInfo{}).AppliesTo("darwin") || (ProviderInfo{Platforms: []string{"linux"}}).AppliesTo("darwin") ||
		!(ProviderInfo{Platforms: []string{"linux", "darwin"}}).AppliesTo("darwin") {
		t.Fatal("AppliesTo")
	}
}

func TestProviderBusyCarried(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "a.bin"), mib)
	p := fake(
		Candidate{Suffix: "p", Name: "P", Risk: rules.Safe, Paths: []string{filepath.Join(home, "d")},
			Busy: true, BusyReason: "booted"},
	)
	e := withProviders(env(home), p)
	e.Busy = stubBusy{} // must not override provider busy state
	rep := mustRun(t, nil, e)
	it, _ := byID(rep, "fake/p")
	if !it.Busy || it.BusyReason != "booted" {
		t.Fatalf("%+v", it)
	}
}

func TestProviderOrderPreserved(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "a.bin"), mib)
	d := []string{filepath.Join(home, "d")}
	a := fakeProvider{info: ProviderInfo{ID: "a", Category: "c"}, cands: []Candidate{{Suffix: "x", Name: "A", Risk: rules.Safe, Paths: d}}}
	b := fakeProvider{info: ProviderInfo{ID: "b", Category: "c"}, cands: []Candidate{{Suffix: "x", Name: "B", Risk: rules.Safe, Paths: d}}}
	rep := mustRun(t, nil, withProviders(env(home), a, b))
	if _, ok := byID(rep, "a/x"); !ok {
		t.Fatalf("first provider should win: %+v", rep.Items)
	}
}

func TestProviderUnsafePathsDropped(t *testing.T) {
	home := t.TempDir()
	ok := filepath.Join(home, "ok")
	write(t, filepath.Join(ok, "a.bin"), mib)
	write(t, filepath.Join(home, "h.bin"), mib)
	bad := map[string][]string{
		"empty":     {""},
		"relative":  {"rel/dir"},
		"root":      {"/"},
		"home":      {home},
		"homeslash": {home + "/"},
		"parent":    {filepath.Dir(home)},
		"dotdot":    {filepath.Join(home, "ok", "..")},
	}
	var cands []Candidate
	for name, ps := range bad {
		cands = append(cands, Candidate{Suffix: name, Name: name, Risk: rules.Safe, Paths: ps})
	}
	cands = append(cands, Candidate{Suffix: "mixed", Name: "mixed", Risk: rules.Safe, Paths: []string{home, ok}})
	rep := mustRun(t, nil, withProviders(env(home), fake(cands...)))
	for name := range bad {
		if _, found := byID(rep, "fake/"+name); found {
			t.Errorf("unsafe candidate %s present", name)
		}
	}
	reasons := map[string]bool{}
	for _, sk := range rep.Skipped {
		reasons[sk.Reason] = true
	}
	for _, want := range []string{
		"unsafe path:  (empty path)",
		"unsafe path: rel/dir (relative path)",
		"unsafe path: / (filesystem root)",
		"unsafe path: " + home + " (home folder)",
		"unsafe path: " + filepath.Dir(home) + " (contains the home folder)",
	} {
		if !reasons[want] {
			t.Errorf("missing skip reason %q in %+v", want, rep.Skipped)
		}
	}
	m, found := byID(rep, "fake/mixed")
	if !found || len(m.Paths) != 1 || m.Paths[0] != ok {
		t.Fatalf("mixed %+v", m)
	}
}

func TestAuditDuplicateIDBackstop(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d1", "a.bin"), mib)
	write(t, filepath.Join(home, "d2", "b.bin"), mib)
	p := fakeProvider{info: ProviderInfo{ID: "p", Name: "P", Category: "tools"}, cands: []Candidate{
		{Suffix: "x", Name: "First", Risk: rules.Safe, Paths: []string{filepath.Join(home, "d1")}},
		{Suffix: "x", Name: "Second", Risk: rules.Safe, Paths: []string{filepath.Join(home, "d2")}},
	}}
	rep := mustRun(t, nil, withProviders(env(home), p))
	if len(rep.Items) != 1 || rep.Items[0].ID != "p/x" || rep.Items[0].Name != "First" {
		t.Fatalf("items %+v", rep.Items)
	}
	if got := skipReasons(rep, "p"); !reflect.DeepEqual(got, []string{"duplicate id p/x"}) {
		t.Fatalf("skips %q", got)
	}
}

type cancellingProvider struct{ cancel context.CancelFunc }

func (cancellingProvider) Info() ProviderInfo {
	return ProviderInfo{ID: "cancelling", Name: "Cancelling", Category: "tools"}
}

func (c cancellingProvider) Collect(context.Context, Env) ([]Candidate, error) {
	c.cancel()
	return nil, nil
}

func TestAuditCancelledDuringProvider(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rep, err := Run(ctx, nil, withProviders(env(t.TempDir()), cancellingProvider{cancel}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(rep.Items) != 0 || len(rep.Skipped) != 0 {
		t.Fatalf("want empty report, got %+v", rep)
	}
}

type warnProvider struct{}

func (warnProvider) Info() ProviderInfo {
	return ProviderInfo{ID: "fake", Name: "Fake", Category: "tools"}
}
func (warnProvider) Collect(_ context.Context, env Env) ([]Candidate, error) {
	env.Warn("not readable: /x")
	return nil, nil
}

func TestProviderWarnBecomesSkip(t *testing.T) {
	rep := mustRun(t, nil, withProviders(env(t.TempDir()), warnProvider{}))
	if got := skipReasons(rep, "fake"); !reflect.DeepEqual(got, []string{"not readable: /x"}) {
		t.Fatalf("skips = %v", got)
	}
}

func TestProviderInvalidRiskDropped(t *testing.T) {
	rep := mustRun(t, nil, withProviders(env(t.TempDir()),
		fake(Candidate{Suffix: "m", Name: "M", Risk: "maybe", Bytes: 1 << 20})))
	if len(rep.Items) != 0 {
		t.Fatalf("items = %v", rep.Items)
	}
	if got := skipReasons(rep, "fake"); !reflect.DeepEqual(got, []string{`invalid risk "maybe"`}) {
		t.Fatalf("skips = %v", got)
	}
}

func TestNilProviderIgnored(t *testing.T) {
	rep := mustRun(t, nil, withProviders(env(t.TempDir()), nil,
		fake(Candidate{Suffix: "r", Name: "R", Risk: rules.Safe, Bytes: 1 << 20, Clean: []string{"x"}})))
	if _, ok := byID(rep, "fake/r"); !ok {
		t.Fatalf("items = %v", rep.Items)
	}
}

type concurrentWarnProvider struct{}

func (concurrentWarnProvider) Info() ProviderInfo {
	return ProviderInfo{ID: "fake", Name: "Fake", Category: "tools"}
}
func (concurrentWarnProvider) Collect(_ context.Context, env Env) ([]Candidate, error) {
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env.Warn(fmt.Sprintf("w%d", i))
		}()
	}
	wg.Wait()
	return nil, nil
}

func TestProviderWarnConcurrent(t *testing.T) {
	rep := mustRun(t, nil, withProviders(env(t.TempDir()), concurrentWarnProvider{}))
	if got := skipReasons(rep, "fake"); len(got) != 20 {
		t.Fatalf("skips = %d: %v", len(got), got)
	}
}

func TestProviderPartlyIgnoredWithCleanDropped(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "a", "f"), mib)
	write(t, filepath.Join(home, "b", "f"), mib)
	a, b := filepath.Join(home, "a"), filepath.Join(home, "b")
	p := fake(
		Candidate{Suffix: "grp", Name: "Grp", Risk: rules.Safe, Paths: []string{a, b}, Clean: []string{"tool", "rm"}},
		Candidate{Suffix: "nocmd", Name: "NoCmd", Risk: rules.Safe, Paths: []string{a, b}},
	)
	e := withProviders(env(home), p)
	e.Ignore = []string{b}
	rep := mustRun(t, nil, e)
	if _, ok := byID(rep, "fake/grp"); ok {
		t.Fatal("partly ignored candidate with a clean command must be dropped")
	}
	if it, ok := byID(rep, "fake/nocmd"); !ok || len(it.Paths) != 1 || it.Paths[0] != a {
		t.Fatalf("no-command candidate keeps remaining paths: %+v", it)
	}
	got := skipReasons(rep, "fake")
	want := map[string]bool{"ignored: " + b: true, "partly excluded: fake/grp (" + b + ")": true}
	for _, g := range got {
		delete(want, g)
	}
	if len(want) != 0 {
		t.Fatalf("missing skips %v in %v", want, got)
	}
}

func allReasons(rep Report) []string {
	var out []string
	for _, s := range rep.Skipped {
		out = append(out, s.Reason)
	}
	return out
}

func TestProviderNothingToClean(t *testing.T) {
	home := t.TempDir()
	rep := mustRun(t, nil, withProviders(env(home),
		fake(Candidate{Suffix: "n", Name: "N", Risk: rules.Review, Bytes: 10})))
	if len(rep.Items) != 0 || !reflect.DeepEqual(allReasons(rep), []string{"nothing to clean"}) {
		t.Fatalf("%+v", rep)
	}
	rep = mustRun(t, nil, withProviders(env(home),
		fake(Candidate{Suffix: "v", Name: "V", Risk: rules.Backup, Bytes: 10})))
	if _, ok := byID(rep, "fake/v"); !ok {
		t.Fatalf("backup without clean must be kept: %+v", rep)
	}
}

func TestProviderBackupWithCleanDropped(t *testing.T) {
	home := t.TempDir()
	rep := mustRun(t, nil, withProviders(env(home),
		fake(Candidate{Suffix: "b", Name: "B", Risk: rules.Backup, Bytes: 10, Clean: []string{"x"}})))
	if len(rep.Items) != 0 || !reflect.DeepEqual(allReasons(rep), []string{"invalid: backup with a clean command"}) {
		t.Fatalf("%+v", rep)
	}
}

func TestProviderTargetsAndScopeCarried(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "data")
	write(t, filepath.Join(dir, "a.bin"), mib)
	rep := mustRun(t, nil, withProviders(env(home), fake(
		Candidate{Suffix: "r", Name: "R", Risk: rules.Safe, Bytes: 10, Clean: []string{"x"}, Targets: []string{"t1", "t2"}},
		Candidate{Suffix: "p", Name: "P", Risk: rules.Safe, Paths: []string{dir}, Scope: "sim"},
	)))
	r, _ := byID(rep, "fake/r")
	p, _ := byID(rep, "fake/p")
	if !reflect.DeepEqual(r.Targets, []string{"t1", "t2"}) || r.Scope != "" || r.Exclude == nil {
		t.Fatalf("%+v", r)
	}
	if p.Scope != "sim" || p.Targets == nil || len(p.Targets) != 0 {
		t.Fatalf("%+v", p)
	}
}

// flipProvider returns first on its first Collect and next afterwards.
type flipProvider struct {
	calls int
	first []Candidate
	next  []Candidate
}

func (f *flipProvider) Info() ProviderInfo {
	return ProviderInfo{ID: "fake", Name: "Fake", Category: "tools"}
}
func (f *flipProvider) Collect(context.Context, Env) ([]Candidate, error) {
	f.calls++
	if f.calls == 1 {
		return f.first, nil
	}
	return f.next, nil
}

func TestRecheckByCollect(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	e := env(home)
	it := Item{ID: "fake/x", Targets: []string{"a", "b", "c"}}

	p := &flipProvider{calls: 1, next: []Candidate{{Suffix: "x", Busy: true, BusyReason: "running", Targets: []string{"b", "c", "d"}}}}
	rc, err := RecheckByCollect(ctx, e, p, it)
	if err != nil || !rc.Busy || rc.BusyReason != "running" || !reflect.DeepEqual(rc.Targets, []string{"b", "c"}) {
		t.Fatalf("%+v %v", rc, err)
	}

	p = &flipProvider{calls: 1, next: []Candidate{{Suffix: "y"}}}
	if _, err := RecheckByCollect(ctx, e, p, it); !errors.Is(err, ErrGone) {
		t.Fatalf("err %v", err)
	}

	p = &flipProvider{calls: 1, next: []Candidate{{Suffix: "s", Paths: []string{"/x"}, Targets: nil}}}
	rc, err = RecheckByCollect(ctx, e, p, Item{ID: "fake/s"})
	if err != nil || rc.Targets != nil {
		t.Fatalf("%+v %v", rc, err)
	}
}
