package audit

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

const mib = 1 << 20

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
	rep := Run(context.Background(), []rules.Rule{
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
	rep := Run(context.Background(), []rules.Rule{ec, rule("uv", "y", rules.Safe, "~/.cache/uv")}, env(home))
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
	rep := Run(context.Background(), []rules.Rule{r}, env(home))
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
	rep := Run(context.Background(), []rules.Rule{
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
	rep := Run(context.Background(), []rules.Rule{rule("gone", "x", rules.Safe, "~/nope"), r}, env(home))
	if len(rep.Skipped) != 1 || rep.Skipped[0] != (Skip{RuleID: "gone", Reason: "not found"}) {
		t.Fatalf("%+v", rep.Skipped)
	}
}

func TestAuditIgnore(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "keep", "f"), mib)
	write(t, filepath.Join(home, "drop", "f"), mib)
	e := env(home)
	e.Ignore = []string{filepath.Join(home, "drop")}
	rep := Run(context.Background(), []rules.Rule{
		rule("k", "x", rules.Safe, "~/keep"), rule("d", "x", rules.Safe, "~/drop"),
	}, e)
	if len(rep.Items) != 1 || rep.Items[0].ID != "k" {
		t.Fatalf("%+v", rep.Items)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0] != (Skip{RuleID: "d", Reason: "ignored"}) {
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
	rep := Run(context.Background(), []rules.Rule{r, plain}, e)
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
