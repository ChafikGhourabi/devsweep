package audit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

const mib = 1 << 20

func mustRun(t *testing.T, rs []rules.Rule, e Env) Report {
	t.Helper()
	rep, err := Run(context.Background(), rs, e)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestAuditRunCancelled(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "f"), mib)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rep, err := Run(ctx, []rules.Rule{rule("r", "x", rules.Safe, "~/d")}, env(home))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(rep.Items) != 0 || len(rep.Skipped) != 0 {
		t.Fatalf("want empty report, got %+v", rep)
	}
}

type stubBusy struct{}

func (stubBusy) Check(context.Context, rules.BusySpec) (bool, string) { return true, "stub busy" }

func write(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i%251 + 1)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func env(home string) Env {
	return Env{Home: home, GOOS: runtime.GOOS, Getenv: func(string) string { return "" },
		Runner: &execx.FakeRunner{}, Now: time.Now()}
}

func rule(id, cat string, risk rules.Risk, paths ...string) rules.Rule {
	r := rules.Rule{ID: id, Name: id, Category: cat, Risk: risk}
	for _, p := range paths {
		r.Paths = append(r.Paths, rules.PathSpec{Path: p})
	}
	return r
}

func byID(rep Report, id string) (Item, bool) {
	for _, it := range rep.Items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

func near(got, want int64) bool {
	d := got - want
	if d < 0 {
		d = -d
	}
	return d <= 64*1024
}

func TestAuditOwnershipNoDoubleCount(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, ".gradle", "a.bin"), mib/2)
	write(t, filepath.Join(home, ".gradle", "caches", "b.bin"), 3*mib/2)
	rep := mustRun(t, []rules.Rule{
		rule("a", "x", rules.Safe, "~/.gradle"),
		rule("b", "x", rules.Safe, "~/.gradle/caches"),
	}, env(home))
	a, _ := byID(rep, "a")
	b, _ := byID(rep, "b")
	if !near(a.Bytes, mib/2) || !near(b.Bytes, 3*mib/2) {
		t.Fatalf("a=%d b=%d", a.Bytes, b.Bytes)
	}
	if !near(rep.Totals[rules.Safe], 2*mib) {
		t.Fatalf("total %d", rep.Totals[rules.Safe])
	}
}

func TestAuditEachChildExcludesOwned(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, ".cache", "uv", "u.bin"), mib)
	write(t, filepath.Join(home, ".cache", "codacy", "c.bin"), mib)
	write(t, filepath.Join(home, ".cache", "loose.bin"), mib)
	ec := rule("cache", "x", rules.Safe, "~/.cache")
	ec.EachChild = true
	rep := mustRun(t, []rules.Rule{ec, rule("uv", "y", rules.Safe, "~/.cache/uv")}, env(home))
	if _, ok := byID(rep, "cache/uv"); ok {
		t.Fatal("owned child must be dropped")
	}
	it, ok := byID(rep, "cache/codacy")
	if !ok || it.Name != "cache: codacy" || it.Paths[0] != filepath.Join(home, ".cache", "codacy") {
		t.Fatalf("%+v", rep.Items)
	}
	if len(rep.Items) != 2 {
		t.Fatalf("items %+v", rep.Items)
	}
}

func TestAuditMinAge(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "c", "old", "f"), mib)
	write(t, filepath.Join(home, "c", "new", "f"), mib)
	old := time.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(filepath.Join(home, "c", "old", "f"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(home, "c", "old"), old, old); err != nil {
		t.Fatal(err)
	}
	r := rule("c", "x", rules.Review, "~/c")
	r.EachChild, r.MinAgeDays = true, 30
	rep := mustRun(t, []rules.Rule{r}, env(home))
	if len(rep.Items) != 1 || rep.Items[0].ID != "c/old" {
		t.Fatalf("%+v", rep.Items)
	}
}

func TestAuditSharedInodes(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "one", "f"), mib)
	if err := os.MkdirAll(filepath.Join(home, "two"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(home, "one", "f"), filepath.Join(home, "two", "f")); err != nil {
		t.Fatal(err)
	}
	rep := mustRun(t, []rules.Rule{
		rule("one", "x", rules.Safe, "~/one"), rule("two", "x", rules.Safe, "~/two"),
	}, env(home))
	if !near(rep.Totals[rules.Safe], mib) {
		t.Fatalf("total %d", rep.Totals[rules.Safe])
	}
}

func TestAuditSkipsMissingAndOtherOS(t *testing.T) {
	home := t.TempDir()
	other := "linux"
	if runtime.GOOS == "linux" {
		other = "darwin"
	}
	r := rule("only-other", "x", rules.Safe, "~/nope")
	r.Platforms = []string{other}
	rep := mustRun(t, []rules.Rule{rule("gone", "x", rules.Safe, "~/nope"), r}, env(home))
	if len(rep.Skipped) != 1 || rep.Skipped[0] != (Skip{RuleID: "gone", Category: "x", Reason: "not found"}) {
		t.Fatalf("%+v", rep.Skipped)
	}
}

func TestAuditIgnore(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "keep", "f"), mib)
	write(t, filepath.Join(home, "drop", "f"), mib)
	e := env(home)
	e.Ignore = []string{filepath.Join(home, "drop")}
	rep := mustRun(t, []rules.Rule{
		rule("k", "x", rules.Safe, "~/keep"), rule("d", "x", rules.Safe, "~/drop"),
	}, e)
	if len(rep.Items) != 1 || rep.Items[0].ID != "k" {
		t.Fatalf("%+v", rep.Items)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0] != (Skip{RuleID: "d", Category: "x", Reason: "ignored"}) {
		t.Fatalf("%+v", rep.Skipped)
	}
}

func TestAuditBusyCopied(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "f"), mib)
	r := rule("d", "x", rules.Safe, "~/d")
	r.Busy = rules.BusySpec{Processes: []string{"foo"}}
	r.Clean = rules.CleanSpec{Command: []string{"foo", "prune"}}
	r.Notes = "n"
	plain := rule("p", "x", rules.Safe, "~/d2")
	write(t, filepath.Join(home, "d2", "f"), mib)
	e := env(home)
	e.Busy = stubBusy{}
	rep := mustRun(t, []rules.Rule{r, plain}, e)
	it, _ := byID(rep, "d")
	if !it.Busy || it.BusyReason != "stub busy" || it.Notes != "n" || len(it.Clean) != 2 {
		t.Fatalf("%+v", it)
	}
	if p, _ := byID(rep, "p"); p.Busy {
		t.Fatal("rule without busy spec must not be checked")
	}
	if rep.Totals[rules.Review] != 0 || rep.Totals[rules.Backup] != 0 {
		t.Fatalf("totals %v", rep.Totals)
	}
}

func TestAuditNestedThreeLevels(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "x", "a"), mib)
	write(t, filepath.Join(home, "x", "y", "b"), 2*mib)
	write(t, filepath.Join(home, "x", "y", "z", "c"), 3*mib)
	rep := mustRun(t, []rules.Rule{
		rule("x", "c", rules.Safe, "~/x"), rule("y", "c", rules.Safe, "~/x/y"), rule("z", "c", rules.Safe, "~/x/y/z"),
	}, env(home))
	for id, want := range map[string]int64{"x": mib, "y": 2 * mib, "z": 3 * mib} {
		it, _ := byID(rep, id)
		if !near(it.Bytes, want) {
			t.Fatalf("%s=%d want %d", id, it.Bytes, want)
		}
	}
	if !near(rep.Totals[rules.Safe], 6*mib) {
		t.Fatalf("total %d", rep.Totals[rules.Safe])
	}
}

func TestAuditSiblingPrefix(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "a", "b", "f"), mib)
	write(t, filepath.Join(home, "a", "bc", "f"), 2*mib)
	rep := mustRun(t, []rules.Rule{
		rule("b", "c", rules.Safe, "~/a/b"), rule("bc", "c", rules.Safe, "~/a/bc"),
	}, env(home))
	b, _ := byID(rep, "b")
	bc, _ := byID(rep, "bc")
	if !near(b.Bytes, mib) || !near(bc.Bytes, 2*mib) {
		t.Fatalf("b=%d bc=%d", b.Bytes, bc.Bytes)
	}
}

func TestAuditSamePathTwoRules(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "f"), mib)
	rep := mustRun(t, []rules.Rule{
		rule("first", "c", rules.Safe, "~/d"), rule("second", "c", rules.Safe, "~/d"),
	}, env(home))
	if !near(rep.Totals[rules.Safe], mib) {
		t.Fatalf("total %d", rep.Totals[rules.Safe])
	}
	// Current behaviour: first rule wins, the second measures 0 and is dropped.
	if _, ok := byID(rep, "first"); !ok || len(rep.Items) != 1 {
		t.Fatalf("%+v", rep.Items)
	}
}

func TestAuditEachChildAncestorOfTarget(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, ".cache", "tool", "own"), mib)
	write(t, filepath.Join(home, ".cache", "tool", "inner", "f"), 2*mib)
	ec := rule("cache", "c", rules.Safe, "~/.cache")
	ec.EachChild = true
	rep := mustRun(t, []rules.Rule{ec, rule("inner", "c", rules.Safe, "~/.cache/tool/inner")}, env(home))
	tool, ok := byID(rep, "cache/tool")
	if !ok || !near(tool.Bytes, mib) {
		t.Fatalf("%+v", rep.Items)
	}
	if in, _ := byID(rep, "inner"); !near(in.Bytes, 2*mib) {
		t.Fatalf("inner %d", in.Bytes)
	}
}

func TestAuditMultiPathRule(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "p1", "shared"), mib)
	write(t, filepath.Join(home, "p1", "own"), mib)
	write(t, filepath.Join(home, "p2", "own"), mib)
	if err := os.Link(filepath.Join(home, "p1", "shared"), filepath.Join(home, "p2", "shared")); err != nil {
		t.Fatal(err)
	}
	newest := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(home, "p2", "own"), newest, newest); err != nil {
		t.Fatal(err)
	}
	old := newest.AddDate(0, 0, -10)
	for _, p := range []string{"p1/shared", "p1/own", "p1", "p2"} {
		if err := os.Chtimes(filepath.Join(home, p), old, old); err != nil {
			t.Fatal(err)
		}
	}
	rep := mustRun(t, []rules.Rule{rule("m", "c", rules.Safe, "~/p1", "~/p2")}, env(home))
	if len(rep.Items) != 1 || len(rep.Items[0].Paths) != 2 {
		t.Fatalf("%+v", rep.Items)
	}
	if !near(rep.Items[0].Bytes, 3*mib) {
		t.Fatalf("bytes %d", rep.Items[0].Bytes)
	}
	if !rep.Items[0].NewestMod.Equal(newest) {
		t.Fatalf("newest %v want %v", rep.Items[0].NewestMod, newest)
	}
}

func TestAuditUnreadableKept(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	home := t.TempDir()
	d := filepath.Join(home, "locked")
	write(t, filepath.Join(d, "f"), mib)
	if err := os.Chmod(d, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d, 0o755) })
	rep := mustRun(t, []rules.Rule{rule("locked", "c", rules.Safe, "~/locked")}, env(home))
	it, ok := byID(rep, "locked")
	if !ok || len(it.Unreadable) == 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestAuditEachChildReadDirError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	home := t.TempDir()
	d := filepath.Join(home, "locked")
	write(t, filepath.Join(d, "sub", "f"), mib)
	if err := os.Chmod(d, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d, 0o755) })
	r := rule("locked", "c", rules.Safe, "~/locked")
	r.EachChild = true
	rep := mustRun(t, []rules.Rule{r}, env(home))
	if len(rep.Skipped) != 1 || !strings.HasPrefix(rep.Skipped[0].Reason, "not readable") {
		t.Fatalf("%+v", rep.Skipped)
	}
}

func skipReasons(rep Report, id string) []string {
	var r []string
	for _, sk := range rep.Skipped {
		if sk.RuleID == id {
			r = append(r, sk.Reason)
		}
	}
	return r
}

func TestAuditIgnoreSubpathExcluded(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "uv", "keep", "f"), mib)
	write(t, filepath.Join(home, "uv", "sub", "f"), 3*mib)
	e := env(home)
	e.Ignore = []string{filepath.Join(home, "uv", "sub")}
	rep := mustRun(t, []rules.Rule{rule("uv", "c", rules.Safe, "~/uv")}, e)
	it, ok := byID(rep, "uv")
	if !ok || !near(it.Bytes, mib) {
		t.Fatalf("%+v", rep.Items)
	}
}

func TestAuditSkipEmpty(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "e"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep := mustRun(t, []rules.Rule{rule("e", "c", rules.Safe, "~/e")}, env(home))
	if got := skipReasons(rep, "e"); len(got) != 1 || got[0] != "empty" {
		t.Fatalf("%v", got)
	}
}

func TestAuditSkipNewerThan(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "c", "a", "f"), mib)
	write(t, filepath.Join(home, "c", "b", "f"), mib)
	r := rule("c", "x", rules.Review, "~/c")
	r.EachChild, r.MinAgeDays = true, 30
	rep := mustRun(t, []rules.Rule{r}, env(home))
	if len(rep.Items) != 0 {
		t.Fatalf("%+v", rep.Items)
	}
	if got := skipReasons(rep, "c"); len(got) != 1 || got[0] != "newer than 30 days" {
		t.Fatalf("%v", got)
	}
}

func TestAuditSkipOwnedBy(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "f"), mib)
	rep := mustRun(t, []rules.Rule{
		rule("first", "c", rules.Safe, "~/d"), rule("second", "c", rules.Safe, "~/d"),
	}, env(home))
	if got := skipReasons(rep, "second"); len(got) != 1 || got[0] != "owned by first" {
		t.Fatalf("%v", got)
	}
	if got := skipReasons(rep, "first"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestRuleIDCollidingWithProviderSkipped(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "r", "a.bin"), mib)
	write(t, filepath.Join(home, "d", "a.bin"), mib)
	p := fake(Candidate{Suffix: "d", Name: "D", Risk: rules.Review, Paths: []string{filepath.Join(home, "d")}})
	rep := mustRun(t, []rules.Rule{rule("fake", "x", rules.Safe, "~/r")}, withProviders(env(home), p))
	if got := skipReasons(rep, "fake"); len(got) != 1 || got[0] != "conflicts with provider fake" {
		t.Fatalf("skips %v", got)
	}
	if _, ok := byID(rep, "fake"); ok {
		t.Fatal("colliding rule produced an item")
	}
	if it, ok := byID(rep, "fake/d"); !ok || it.Risk != rules.Review {
		t.Fatalf("provider item affected: %+v", rep.Items)
	}
}

func TestDevToolsAvailable(t *testing.T) {
	ctx := context.Background()
	e := env(t.TempDir())
	e.GOOS = "linux"
	if !DevToolsAvailable(ctx, e) {
		t.Fatal("linux always available")
	}
	e.GOOS = "darwin"
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{"xcode-select -p": []byte("/x\n")}}
	if !DevToolsAvailable(ctx, e) {
		t.Fatal("darwin with tools")
	}
	e.Runner = &execx.FakeRunner{Err: map[string]error{"xcode-select -p": os.ErrNotExist}}
	if DevToolsAvailable(ctx, e) {
		t.Fatal("darwin without tools")
	}
	e.Runner = &execx.FakeRunner{Missing: map[string]bool{"xcode-select": true}}
	if DevToolsAvailable(ctx, e) {
		t.Fatal("darwin without xcode-select")
	}
}

func TestAuditEachChildKeyedIDs(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "A", "16.0", "f"), mib)
	write(t, filepath.Join(home, "B", "16.0", "f"), mib)
	r := rule("r", "x", rules.Review, "~/A", "~/B")
	r.EachChild = true
	r.Paths[0].Key, r.Paths[1].Key = "ios", "watchos"
	rep := mustRun(t, []rules.Rule{r}, env(home))
	for id, name := range map[string]string{"r/ios/16.0": "r: ios 16.0", "r/watchos/16.0": "r: watchos 16.0"} {
		it, ok := byID(rep, id)
		if !ok || it.Name != name {
			t.Fatalf("%s: %+v", id, rep.Items)
		}
	}
}

func TestAuditUnsafeRulePathSkipped(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "f"), mib)
	rep := mustRun(t, []rules.Rule{rule("r", "x", rules.Safe, "~")}, env(home))
	if len(rep.Items) != 0 {
		t.Fatalf("items %+v", rep.Items)
	}
	want := []string{"unsafe path: " + home + " (home folder)"}
	if got := skipReasons(rep, "r"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func ageRule(id, path string) rules.Rule {
	r := rule(id, "x", rules.Review, path)
	r.EachChild, r.MinAgeDays = true, 30
	return r
}

func TestAuditAgeFilterOrderIndependent(t *testing.T) {
	for _, order := range [][]string{{"A", "C"}, {"C", "A"}} {
		home := t.TempDir()
		write(t, filepath.Join(home, "a", "new", "f"), mib)
		if err := os.MkdirAll(filepath.Join(home, "c"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(home, "a", "new", "f"), filepath.Join(home, "c", "f")); err != nil {
			t.Fatal(err)
		}
		byName := map[string]rules.Rule{
			"A": ageRule("A", "~/a"),
			"C": rule("C", "x", rules.Review, "~/c"),
		}
		var rs []rules.Rule
		for _, n := range order {
			rs = append(rs, byName[n])
		}
		rep := mustRun(t, rs, env(home))
		c, ok := byID(rep, "C")
		if !ok || !near(c.Bytes, mib) {
			t.Fatalf("%v: C=%+v ok=%v", order, c, ok)
		}
		if _, ok := byID(rep, "A/new"); ok {
			t.Fatalf("%v: A/new must not be an item", order)
		}
		got := skipReasons(rep, "A")
		if len(got) != 1 || got[0] != "newer than 30 days" {
			t.Fatalf("%v: %v", order, got)
		}
	}
}

func TestAuditAgeDroppedChildCountedByParent(t *testing.T) {
	for _, order := range [][]string{{"A", "P"}, {"P", "A"}} {
		home := t.TempDir()
		write(t, filepath.Join(home, "p", "new", "f"), mib)
		byName := map[string]rules.Rule{
			"A": ageRule("A", "~/p"),
			"P": rule("P", "x", rules.Review, "~/p"),
		}
		var rs []rules.Rule
		for _, n := range order {
			rs = append(rs, byName[n])
		}
		rep := mustRun(t, rs, env(home))
		p, ok := byID(rep, "P")
		if !ok || !near(p.Bytes, mib) {
			t.Fatalf("%v: P=%+v ok=%v", order, p, ok)
		}
	}
}

func TestAuditAgeUnreadableDropped(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	home := t.TempDir()
	child := filepath.Join(home, "c", "x")
	write(t, filepath.Join(child, "f"), mib)
	old := time.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(filepath.Join(child, "f"), old, old); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(child, "locked")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bad, 0o755) })
	r := ageRule("c", "~/c")
	rep := mustRun(t, []rules.Rule{r}, env(home))
	if _, ok := byID(rep, "c/x"); ok {
		t.Fatalf("must be dropped: %+v", rep.Items)
	}
	got := skipReasons(rep, "c")
	if len(got) != 1 || got[0] != "could not check age: "+child {
		t.Fatalf("%v", got)
	}
}

// An each_child base that would hand out a cloud-storage child is refused
// (at the base by Resolve, and per child by Run as a second line of defence).
func TestAuditUnsafeEachChildDropped(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "Library", "CloudStorage", "Drive", "f"), mib)
	write(t, filepath.Join(home, "Library", "Caches", "app", "f"), mib)
	r := rule("kids", "x", rules.Safe, "~/Library")
	r.EachChild = true
	e := env(home)
	e.Getenv = func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	rep := mustRun(t, []rules.Rule{r}, e)
	if len(rep.Items) != 0 {
		t.Fatalf("items %+v", rep.Items)
	}
	got := skipReasons(rep, "kids")
	if len(got) != 1 || !strings.HasPrefix(got[0], "unsafe path: ") || !strings.HasSuffix(got[0], "(contains cloud storage)") {
		t.Fatalf("skips %v", got)
	}
}

func TestItemExcludeLists(t *testing.T) {
	home := t.TempDir()
	a := filepath.Join(home, "a")
	write(t, filepath.Join(a, "f"), mib)
	write(t, filepath.Join(a, "b", "f"), mib)
	write(t, filepath.Join(a, "skip", "f"), mib)
	e := env(home)
	e.Ignore = []string{filepath.Join(a, "skip")}
	rep := mustRun(t, []rules.Rule{rule("a", "x", rules.Safe, "~/a"), rule("b", "y", rules.Safe, "~/a/b")}, e)
	ia, _ := byID(rep, "a")
	ib, _ := byID(rep, "b")
	want := []string{filepath.Join(a, "b"), filepath.Join(a, "skip")}
	if !reflect.DeepEqual(ia.Exclude, want) {
		t.Fatalf("A exclude %v want %v", ia.Exclude, want)
	}
	if ib.Exclude == nil || len(ib.Exclude) != 0 {
		t.Fatalf("B exclude %#v", ib.Exclude)
	}
}

// Cloud folders cannot sit inside a rule path (CheckTarget refuses a path
// that contains one), so the cloud branch is checked on the helper.
func TestExclusionsCloudDirsInside(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a")
	write(t, filepath.Join(a, "Library", "CloudStorage", "x"), 1)
	got := exclusions(a, []string{filepath.Join(a, "skip")}, []string{filepath.Join(a, "b")}, paths.CloudDirs(a))
	want := []string{filepath.Join(a, "skip"), filepath.Join(a, "b"),
		filepath.Join(a, "Library", "CloudStorage"), filepath.Join(a, "Library", "Mobile Documents")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestItemExcludeIgnoreAnyForm(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	write(t, filepath.Join(home, "a", "f"), mib)
	write(t, filepath.Join(home, "a", "skip", "f"), mib)
	if err := os.Symlink(home, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	e := env(home)
	e.Ignore = []string{filepath.Join(root, "link", "a", "skip")}
	rep := mustRun(t, []rules.Rule{rule("a", "x", rules.Safe, "~/a")}, e)
	it, ok := byID(rep, "a")
	if !ok {
		t.Fatalf("%+v", rep)
	}
	if !reflect.DeepEqual(it.Exclude, []string{filepath.Join(home, "a", "skip")}) {
		t.Fatalf("exclude %v", it.Exclude)
	}
	if !near(it.Bytes, mib) {
		t.Fatalf("bytes %d: ignored folder must not count", it.Bytes)
	}
}

func TestItemPathsOnlyOwned(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "shared", "f"), mib)
	write(t, filepath.Join(home, "own", "f"), mib)
	r1 := rule("one", "x", rules.Safe, "~/shared")
	r2 := rule("two", "y", rules.Safe, "~/shared")
	r2.Paths = append(r2.Paths, rules.PathSpec{Path: "~/own"})
	rep := mustRun(t, []rules.Rule{r1, r2}, env(home))
	it, ok := byID(rep, "two")
	if !ok || !reflect.DeepEqual(it.Paths, []string{filepath.Join(home, "own")}) {
		t.Fatalf("%+v", rep.Items)
	}
}

func TestItemJSONHasNewFields(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "d", "f"), mib)
	rep := mustRun(t, []rules.Rule{rule("r", "x", rules.Safe, "~/d")}, env(home))
	b, err := json.Marshal(rep.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"exclude":[]`, `"targets":[]`, `"scope":""`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("missing %s in %s", k, b)
		}
	}
}

func TestAuditNewestSymlinkRoot(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "real", "f"), mib)
	if err := os.MkdirAll(filepath.Join(home, "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "c", "lnk")
	if err := os.Symlink(filepath.Join(home, "real"), link); err != nil {
		t.Fatal(err)
	}
	r := rule("c", "x", rules.Review, "~/c")
	r.EachChild, r.MinAgeDays = true, 30
	rep := mustRun(t, []rules.Rule{r}, env(home))
	if len(rep.Items) != 0 || !reflect.DeepEqual(allReasons(rep), []string{"could not check age: " + link}) {
		t.Fatalf("%+v", rep)
	}
}

func cmdRule(id string, paths ...string) rules.Rule {
	r := rule(id, "x", rules.Safe, paths...)
	r.Clean = rules.CleanSpec{Command: []string{"tool", "purge"}}
	return r
}

func TestAuditCommandRulePartlyIgnoredSkipped(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "a", "f"), mib)
	write(t, filepath.Join(home, "b", "f"), mib)
	e := env(home)
	e.Ignore = []string{filepath.Join(home, "b")}
	rep := mustRun(t, []rules.Rule{cmdRule("r", "~/a", "~/b")}, e)
	if len(rep.Items) != 0 {
		t.Fatalf("items %+v", rep.Items)
	}
	want := "partly excluded: r (" + filepath.Join(home, "b") + ")"
	if got := skipReasons(rep, "r"); !containsStr(got, want) {
		t.Fatalf("skips %q, want %q", got, want)
	}
	// Without a clean command the surviving path is still offered.
	rep = mustRun(t, []rules.Rule{rule("r", "x", rules.Safe, "~/a", "~/b")}, e)
	if len(rep.Items) != 1 {
		t.Fatalf("items %+v", rep.Items)
	}
}

func TestAuditCommandRuleUnsafePathSkipped(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "a", "f"), mib)
	rep := mustRun(t, []rules.Rule{cmdRule("r", "~/a", "~")}, env(home))
	if len(rep.Items) != 0 {
		t.Fatalf("items %+v", rep.Items)
	}
	want := "partly excluded: r (" + home + ")"
	if got := skipReasons(rep, "r"); !containsStr(got, want) {
		t.Fatalf("skips %q, want %q", got, want)
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestItemExcludeThroughInnerSymlink(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "a", "real", "keep", "f"), mib)
	write(t, filepath.Join(home, "a", "real", "other"), mib)
	if err := os.Symlink("real", filepath.Join(home, "a", "link")); err != nil {
		t.Fatal(err)
	}
	e := env(home)
	e.Ignore = []string{filepath.Join(home, "a", "link", "keep")}
	rep := mustRun(t, []rules.Rule{rule("a", "x", rules.Safe, "~/a")}, e)
	it, ok := byID(rep, "a")
	if !ok {
		t.Fatalf("%+v", rep)
	}
	for _, want := range []string{filepath.Join(home, "a", "link", "keep"), filepath.Join(home, "a", "real", "keep")} {
		if !containsStr(it.Exclude, want) {
			t.Errorf("exclude %v lacks %s", it.Exclude, want)
		}
	}
	if !near(it.Bytes, mib) {
		t.Fatalf("bytes %d: ignored data must not count", it.Bytes)
	}
}
