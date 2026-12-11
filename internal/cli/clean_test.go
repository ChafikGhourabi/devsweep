package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/clean"
	"github.com/ChafikGhourabi/devsweep/internal/config"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/format"
	"github.com/ChafikGhourabi/devsweep/internal/lock"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/runlog"
	"github.com/ChafikGhourabi/devsweep/internal/size"
	"github.com/ChafikGhourabi/devsweep/internal/testfs"
	"github.com/ChafikGhourabi/devsweep/internal/trash"
)

func rule(id string, risk rules.Risk, rel string) rules.Rule {
	return rules.Rule{ID: id, Name: "Item " + id, Category: "test", Risk: risk, Paths: []rules.PathSpec{{Path: "~/" + rel}}}
}

// itemBytes measures rel under home the way the audit does, so expected
// sizes hold on any filesystem (ext4 counts a directory's own block, APFS
// does not).
func itemBytes(t *testing.T, w *testfs.World, rel string) int64 {
	t.Helper()
	r, err := size.Measure(context.Background(), filepath.Join(w.Home, rel), size.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return r.Bytes
}

// cleanWorld builds a World whose home holds 1 MiB under each rule's path.
func cleanWorld(t *testing.T, rs ...rules.Rule) (*testfs.World, Deps) {
	t.Helper()
	w := testfs.NewWorld(t)
	for _, r := range rs {
		w.WriteFile(strings.TrimPrefix(r.Paths[0].Path, "~/")+"/f.bin", 1<<20)
	}
	env := &audit.Env{Home: w.Home, GOOS: runtime.GOOS, Getenv: func(string) string { return "" },
		Runner: &execx.FakeRunner{Missing: map[string]bool{}}, Now: time.Now()}
	dirs := &paths.Dirs{Home: w.Home, Config: filepath.Join(w.Root, "cfg"), State: w.State}
	return w, Deps{Env: env, Dirs: dirs, Rules: rs}
}

func threeRules() []rules.Rule {
	return []rules.Rule{rule("aa", rules.Safe, "c/aa"), rule("bb", rules.Safe, "c/bb"), rule("cc", rules.Safe, "c/cc")}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

type result struct {
	out, errs string
	code      int
}

func runCtx(t *testing.T, ctx context.Context, deps Deps, stdin string, term bool, args ...string) result {
	t.Helper()
	deps.Stdin = strings.NewReader(stdin)
	deps.StdinIsTerminal = &term
	var out, errb bytes.Buffer
	cmd := NewRootCmdWith(&out, deps)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	r := result{out: out.String(), errs: errb.String(), code: exitCode(err)}
	if err != nil && err.Error() != "" {
		r.errs += err.Error()
	}
	return r
}

func runC(t *testing.T, deps Deps, stdin string, term bool, args ...string) result {
	t.Helper()
	return runCtx(t, context.Background(), deps, stdin, term, args...)
}

// plantExpired writes a complete trash entry created long ago.
func plantExpired(t *testing.T, state string) string {
	t.Helper()
	id := "20200101-000000-1"
	dir := filepath.Join(state, "trash", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m := trash.Manifest{ID: id, Name: "old", Risk: rules.Backup, Kind: trash.KindPaths, Created: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), State: "complete"}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCleanFlagConflicts(t *testing.T) {
	_, deps := cleanWorld(t, threeRules()...)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--yes", "-i"}, "--yes and --interactive cannot be used together"},
		{[]string{"--json"}, "--json needs --dry-run or --yes"},
		{[]string{"--json", "-i"}, "--json needs --dry-run or --yes"},
		{[]string{"--level", "x", "--yes"}, `invalid level "x" (use safe or review)`},
	} {
		r := runC(t, deps, "", true, append([]string{"clean"}, tc.args...)...)
		if r.code != 1 || !strings.Contains(r.errs, tc.want) {
			t.Errorf("%v: code=%d errs=%q", tc.args, r.code, r.errs)
		}
	}
}

func TestCleanUnknownIDExit1(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	old := plantExpired(t, w.State)
	r := runC(t, deps, "", true, "clean", "--yes", "nope")
	if r.code != 1 || !strings.Contains(r.errs, "unknown id: nope") {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	if !exists(old) || !exists(filepath.Join(w.Home, "c/aa/f.bin")) {
		t.Error("something was touched or purged")
	}
}

func TestCleanNoTerminalExit1(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	r := runC(t, deps, "y\n", false, "clean")
	if r.code != 1 || !strings.Contains(r.errs, "clean needs a terminal to confirm; use --yes or --dry-run") {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	if !exists(filepath.Join(w.Home, "c/aa/f.bin")) {
		t.Error("touched")
	}
}

func TestCleanDryRunPrintsPlanAndChangesNothing(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	before := w.Tree(w.Home)
	total := itemBytes(t, w, "c/aa") + itemBytes(t, w, "c/bb") + itemBytes(t, w, "c/cc")
	r := runC(t, deps, "", false, "clean", "--dry-run")
	if r.code != 0 || !strings.Contains(r.out, "Item aa") || !strings.Contains(r.out, "frees "+format.Bytes(total)+" now · ~0 B to trash") {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	if got := w.Tree(w.Home); strings.Join(got, ",") != strings.Join(before, ",") {
		t.Errorf("home changed: %v", got)
	}
	if got := w.Tree(w.State); len(got) != 0 {
		t.Errorf("state created: %v", got)
	}
}

func TestCleanDryRunJSON(t *testing.T) {
	_, deps := cleanWorld(t, append(threeRules(), rule("bk", rules.Backup, "c/bk"))...)
	r := runC(t, deps, "", false, "clean", "--dry-run", "--json")
	if r.code != 0 {
		t.Fatalf("%d %s", r.code, r.errs)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r.out), &m); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	want := "backup_not_named dry_run excluded frees_now items missing to_trash"
	if got := sortedJoin(keys); got != want {
		t.Fatalf("keys %s", got)
	}
	var items []map[string]any
	if err := json.Unmarshal(m["items"], &items); err != nil || len(items) != 3 {
		t.Fatalf("%v %v", err, items)
	}
	if got := sortedJoinKeys(items[0]); got != "action bytes how id name risk" {
		t.Errorf("item keys %s", got)
	}
	if string(m["backup_not_named"]) != "1" {
		t.Errorf("backup_not_named %s", m["backup_not_named"])
	}
	var ex []map[string]any
	if err := json.Unmarshal(m["excluded"], &ex); err != nil || len(ex) != 1 || sortedJoinKeys(ex[0]) != "id name reason" {
		t.Errorf("excluded %v %v", err, ex)
	}
}

func sortedJoin(s []string) string {
	c := append([]string(nil), s...)
	for i := range c {
		for j := i + 1; j < len(c); j++ {
			if c[j] < c[i] {
				c[i], c[j] = c[j], c[i]
			}
		}
	}
	return strings.Join(c, " ")
}

func sortedJoinKeys(m map[string]any) string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	return sortedJoin(k)
}

func TestCleanConfirmYes(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	one := itemBytes(t, w, "c/aa")
	total := one + itemBytes(t, w, "c/bb") + itemBytes(t, w, "c/cc")
	r := runC(t, deps, "y\n", true, "clean")
	if r.code != 0 {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	if !strings.Contains(r.out, "Clean 3 items, "+format.Bytes(total)+"? [y/N]") {
		t.Errorf("prompt: %q", r.out)
	}
	for _, n := range []string{"aa", "bb", "cc"} {
		if exists(filepath.Join(w.Home, "c", n)) {
			t.Errorf("%s still there", n)
		}
		if !strings.Contains(r.out, "done Item "+n+"  frees "+format.Bytes(one)) {
			t.Errorf("no done line for %s: %s", n, r.out)
		}
	}
	if !strings.Contains(r.out, "done 3 · partial 0 · skipped 0 · failed 0") || !strings.Contains(r.out, "estimated "+format.Bytes(total)+" · actually freed ") {
		t.Errorf("summary: %s", r.out)
	}
}

func TestCleanConfirmNo(t *testing.T) {
	for _, in := range []string{"n\n", ""} {
		w, deps := cleanWorld(t, threeRules()...)
		r := runC(t, deps, in, true, "clean")
		if r.code != 0 || !strings.Contains(r.out, "nothing cleaned") || strings.Contains(r.out, "done 3") {
			t.Errorf("%q: code=%d out=%q", in, r.code, r.out)
		}
		if !exists(filepath.Join(w.Home, "c/aa/f.bin")) {
			t.Errorf("%q: deleted", in)
		}
	}
}

func planOrder(t *testing.T, deps Deps) []string {
	t.Helper()
	r := runC(t, deps, "", false, "clean", "--dry-run", "--json")
	var m struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(r.out), &m); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range m.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestCleanInteractive(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	order := planOrder(t, deps)
	one := format.Bytes(itemBytes(t, w, "c/aa"))
	r := runC(t, deps, "y\nn\nq\n", true, "clean", "-i")
	if r.code != 0 {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	dir := func(id string) string { return filepath.Join(w.Home, "c", id) }
	if exists(dir(order[0])) || !exists(dir(order[1])) || !exists(dir(order[2])) {
		t.Errorf("wrong files left for order %v", order)
	}
	if !strings.Contains(r.out, "Item "+order[0]+" ("+one+", delete)? [y/N/q]") || !strings.Contains(r.out, "Item "+order[2]+" ("+one+", delete)? [y/N/q]") {
		t.Errorf("prompts: %s", r.out)
	}
	if strings.Contains(r.out, "Clean 3 items") {
		t.Error("confirmation shown in -i")
	}
	if !strings.Contains(r.out, "done 1 · partial 0 · skipped 0 · failed 0 · declined 1") {
		t.Errorf("summary: %s", r.out)
	}

	// A failing first item, then q: exit 2.
	w, deps = cleanWorld(t, threeRules()...)
	deps.AfterPlan = func() { swapForSymlink(t, w, filepath.Join(w.Home, "c", order[0])) }
	r = runC(t, deps, "y\nq\n", true, "clean", "-i")
	if r.code != 2 || !strings.Contains(r.out, "skipped Item "+order[0]) {
		t.Errorf("code=%d out=%s", r.code, r.out)
	}
}

func swapForSymlink(t *testing.T, w *testfs.World, p string) {
	t.Helper()
	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	w.Symlink(w.Canary, p)
}

func TestCleanYesSkipsQuestion(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	r := runC(t, deps, "", false, "clean", "--yes")
	if r.code != 0 || strings.Contains(r.out, "[y/N]") || exists(filepath.Join(w.Home, "c/aa")) {
		t.Fatalf("code=%d out=%q", r.code, r.out)
	}
}

func TestCleanYesWithNamedBackupRefuses(t *testing.T) {
	for _, term := range []bool{true, false} {
		w, deps := cleanWorld(t, append(threeRules(), rule("bk", rules.Backup, "c/bk"))...)
		old := plantExpired(t, w.State)
		r := runC(t, deps, "", term, "clean", "--yes", "bk")
		if r.code != 1 || !strings.Contains(r.errs, "refusing to move Item bk to the trash without a prompt; run without --yes") {
			t.Fatalf("term=%v code=%d errs=%q", term, r.code, r.errs)
		}
		if !exists(filepath.Join(w.Home, "c/bk/f.bin")) || !exists(old) {
			t.Errorf("term=%v: touched or purged", term)
		}
	}
}

func TestCleanNoTerminalNamedBackupRefuses(t *testing.T) {
	w, deps := cleanWorld(t, rule("bk", rules.Backup, "c/bk"))
	old := plantExpired(t, w.State)
	r := runC(t, deps, "y\n", false, "clean", "bk")
	if r.code != 1 || !strings.Contains(r.errs, "clean needs a terminal to confirm; use --yes or --dry-run") {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	r = runC(t, deps, "", false, "clean", "--yes", "bk")
	if r.code != 1 || !strings.Contains(r.errs, "refusing to move Item bk to the trash without a prompt; run without --yes") {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	if !exists(filepath.Join(w.Home, "c/bk/f.bin")) || !exists(old) {
		t.Error("touched or purged")
	}
}

func TestCleanNamedBackupGoesToTrash(t *testing.T) {
	w, deps := cleanWorld(t, rule("bk", rules.Backup, "c/bk"))
	bk := format.Bytes(itemBytes(t, w, "c/bk"))
	r := runC(t, deps, "y\n", true, "clean", "bk")
	if r.code != 0 {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	if exists(filepath.Join(w.Home, "c/bk")) {
		t.Error("original still there")
	}
	ents, _ := filepath.Glob(filepath.Join(w.State, "trash", "*", "manifest.json"))
	if len(ents) != 1 {
		t.Fatalf("manifests: %v", ents)
	}
	if !strings.Contains(r.out, "trashed Item bk  entry ") || !strings.Contains(r.out, "moved to trash "+bk) || !strings.Contains(r.out, "estimated ~0 B") {
		t.Errorf("summary: %s", r.out)
	}
}

func TestCleanExitCodes(t *testing.T) {
	t.Run("all done", func(t *testing.T) {
		_, deps := cleanWorld(t, threeRules()...)
		if r := runC(t, deps, "", false, "clean", "--yes"); r.code != 0 {
			t.Errorf("code=%d", r.code)
		}
	})
	t.Run("swapped for symlink", func(t *testing.T) {
		w, deps := cleanWorld(t, threeRules()...)
		deps.AfterPlan = func() { swapForSymlink(t, w, filepath.Join(w.Home, "c/aa")) }
		r := runC(t, deps, "", false, "clean", "--yes")
		if r.code != 2 || !strings.Contains(r.out, "skipped Item aa: ") || !strings.Contains(r.out, "done 2 · partial 0 · skipped 1") {
			t.Errorf("code=%d out=%s", r.code, r.out)
		}
	})
	t.Run("partial", func(t *testing.T) {
		skipIfRoot(t)
		rs := []rules.Rule{rule("pp", rules.Safe, "proj/cache")}
		w, deps := cleanWorld(t, rs...)
		w.WriteFile("proj/cache/g.bin", 10)
		parent := filepath.Join(w.Home, "proj")
		deps.AfterPlan = func() {
			if err := os.Chmod(parent, 0o555); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
		r := runC(t, deps, "", false, "clean", "--yes")
		if r.code != 2 || !strings.Contains(r.out, "partial Item pp") || !strings.Contains(r.out, "partial 1") {
			t.Errorf("code=%d out=%s", r.code, r.out)
		}
	})
	t.Run("all skipped", func(t *testing.T) {
		w, deps := cleanWorld(t, threeRules()...)
		deps.AfterPlan = func() {
			for _, n := range []string{"aa", "bb", "cc"} {
				swapForSymlink(t, w, filepath.Join(w.Home, "c", n))
			}
		}
		if r := runC(t, deps, "", false, "clean", "--yes"); r.code != 2 || !strings.Contains(r.out, "done 0 · partial 0 · skipped 3") {
			t.Errorf("code=%d out=%s", r.code, r.out)
		}
	})
	t.Run("named busy", func(t *testing.T) {
		rs := threeRules()
		rs[0].Busy = rules.BusySpec{Processes: []string{"x"}}
		_, deps := cleanWorld(t, rs...)
		deps.Env.Busy = stubBusy{}
		r := runC(t, deps, "", false, "clean", "--yes", "aa")
		if r.code != 2 || !strings.Contains(r.out, "skipped Item aa: in use: stub busy") {
			t.Errorf("code=%d out=%s", r.code, r.out)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		_, deps := cleanWorld(t, threeRules()...)
		ctx, cancel := context.WithCancel(context.Background())
		deps.AfterPlan = cancel
		r := runCtx(t, ctx, deps, "", false, "clean", "--yes")
		if r.code != 130 || !strings.Contains(r.out, "done 0 · partial 0 · skipped 0 · failed 0") {
			t.Errorf("code=%d out=%s", r.code, r.out)
		}
	})
}

func TestCleanLockHeld(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	lk, err := lock.Acquire(filepath.Join(w.State, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	r := runC(t, deps, "", false, "clean", "--yes")
	_ = lk.Release()
	if r.code != 1 || !strings.Contains(r.errs, "another devsweep clean, restore or purge is running") || !exists(filepath.Join(w.Home, "c/aa/f.bin")) {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	// A stale lock file (nobody holds it) does not block.
	if r := runC(t, deps, "", false, "clean", "--yes"); r.code != 0 {
		t.Errorf("stale lock blocked: code=%d errs=%q", r.code, r.errs)
	}
}

func TestCleanAutoPurge(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	old := plantExpired(t, w.State)
	r := runC(t, deps, "", false, "clean", "--dry-run")
	if r.code != 0 || !exists(old) {
		t.Fatalf("dry-run purged: code=%d", r.code)
	}
	r = runC(t, deps, "", false, "clean", "--yes")
	if r.code != 0 || exists(old) {
		t.Fatalf("code=%d purged=%v out=%s", r.code, !exists(old), r.out)
	}
	pi, ci := strings.Index(r.out, "purged 1 expired trash entries (freed ~"), strings.Index(r.out, "frees ")
	if pi < 0 || ci < pi {
		t.Errorf("purge line missing or after the plan: %s", r.out)
	}
	logb, _ := os.ReadFile(filepath.Join(w.State, "log.jsonl"))
	if si, oi := strings.Index(string(logb), `"result":"started"`), strings.Index(string(logb), `"result":"ok"`); si < 0 || oi < si {
		t.Errorf("started must precede ok: %s", logb)
	}
	if n := strings.Count(string(logb), `"action":"purge"`); n != 2 || !strings.Contains(string(logb), `"entry":"20200101-000000-1"`) ||
		!strings.Contains(string(logb), `"result":"started"`) {
		t.Errorf("log: %s", logb)
	}

	// auto_purge: false keeps it.
	w2, deps2 := cleanWorld(t, threeRules()...)
	old2 := plantExpired(t, w2.State)
	if err := os.MkdirAll(deps2.Dirs.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deps2.Dirs.Config, "config.yaml"), []byte("auto_purge: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runC(t, deps2, "", false, "clean", "--yes"); r.code != 0 || !exists(old2) {
		t.Errorf("auto_purge false: code=%d kept=%v", r.code, exists(old2))
	}
}

func TestCleanIgnoresOwnState(t *testing.T) {
	w := testfs.NewWorld(t)
	state := filepath.Join(w.Home, ".local/state/devsweep")
	w.WriteFile(".local/state/devsweep/log.jsonl", 100)
	w.WriteFile(".local/state/devsweep/trash/x", 100)
	w.WriteFile(".local/state/devsweep/lock", 1)
	rs := []rules.Rule{rule("st", rules.Safe, ".local/state"), rule("aa", rules.Safe, "c/aa")}
	w.WriteFile("c/aa/f.bin", 1<<20)
	env := &audit.Env{Home: w.Home, GOOS: runtime.GOOS, Getenv: func(string) string { return "" },
		Runner: &execx.FakeRunner{Missing: map[string]bool{}}, Now: time.Now()}
	dirs := &paths.Dirs{Home: w.Home, Config: filepath.Join(w.Root, "cfg"), State: state}
	deps := Deps{Env: env, Dirs: dirs, Rules: rs}
	if err := os.MkdirAll(dirs.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirs.Config, "config.yaml"), []byte("project_roots: [\"~/.local\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runC(t, deps, "", false, "clean", "--dry-run")
	if r.code != 0 || strings.Contains(r.out, "Item st") || strings.Contains(r.out, "devsweep") {
		t.Fatalf("state offered: code=%d out=%s", r.code, r.out)
	}
	a := runC(t, deps, "", false, "audit")
	if strings.Contains(a.out, "Item st") {
		t.Errorf("audit offered state: %s", a.out)
	}

	// A path swapped to contain the state dir is skipped.
	deps2 := deps
	deps2.AfterPlan = func() {
		if err := os.RemoveAll(filepath.Join(w.Home, "c/aa")); err != nil {
			t.Fatal(err)
		}
		w.Symlink(filepath.Join(w.Home, ".local"), filepath.Join(w.Home, "c/aa"))
	}
	r = runC(t, deps2, "", false, "clean", "--yes")
	if r.code != 2 || !strings.Contains(r.out, "skipped Item aa") {
		t.Fatalf("code=%d out=%s", r.code, r.out)
	}
	if !exists(filepath.Join(state, "log.jsonl")) || !exists(filepath.Join(state, "trash/x")) {
		t.Error("state touched")
	}
}

func TestCleanSummaryAndJSONCounts(t *testing.T) {
	skipIfRoot(t)
	// done, partial, skipped, failed
	rs := []rules.Rule{rule("dn", rules.Safe, "c/dn"), rule("pp", rules.Safe, "proj/cache"), rule("sk", rules.Safe, "c/sk"), rule("fl", rules.Safe, "c/fl")}
	rs[3].Paths = []rules.PathSpec{{Path: "~/c/fl"}}
	rs[3].Clean = rules.CleanSpec{Command: []string{"flaky"}}
	w, deps := cleanWorld(t, rs...)
	runner := deps.Env.Runner.(*execx.FakeRunner)
	runner.Err = map[string]error{"flaky": errors.New("boom")}
	parent := filepath.Join(w.Home, "proj")
	deps.AfterPlan = func() {
		swapForSymlink(t, w, filepath.Join(w.Home, "c/sk"))
		if err := os.Chmod(parent, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	r := runC(t, deps, "", false, "clean", "--yes", "--json")
	if r.code != 2 {
		t.Fatalf("code=%d out=%s errs=%s", r.code, r.out, r.errs)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(r.out), &m); err != nil {
		t.Fatalf("%v\n%s", err, r.out)
	}
	for k, want := range map[string]float64{"done": 1, "partial": 1, "skipped": 1, "failed": 1, "declined": 0} {
		if m[k] != want {
			t.Errorf("%s = %v want %v (%s)", k, m[k], want, r.out)
		}
	}
	for _, k := range []string{"run_id", "items", "estimated", "freed", "to_trash", "interrupted"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
	// text summary line
	w2, deps2 := cleanWorld(t, rs...)
	deps2.Env.Runner.(*execx.FakeRunner).Err = map[string]error{"flaky": errors.New("boom")}
	parent2 := filepath.Join(w2.Home, "proj")
	deps2.AfterPlan = func() {
		swapForSymlink(t, w2, filepath.Join(w2.Home, "c/sk"))
		_ = os.Chmod(parent2, 0o555)
	}
	t.Cleanup(func() { _ = os.Chmod(parent2, 0o755) })
	r = runC(t, deps2, "", false, "clean", "--yes")
	if !strings.Contains(r.out, "done 1 · partial 1 · skipped 1 · failed 1\n") || !strings.Contains(r.out, "failed Item fl: ") {
		t.Errorf("summary: %s", r.out)
	}

	// declined
	_, deps3 := cleanWorld(t, threeRules()...)
	r = runC(t, deps3, "n\ny\ny\n", true, "clean", "-i")
	if !strings.Contains(r.out, "done 2 · partial 0 · skipped 0 · failed 0 · declined 1") {
		t.Errorf("declined summary: %s", r.out)
	}
	_, deps4 := cleanWorld(t, threeRules()...)
	r = runC(t, deps4, "", false, "clean", "--yes", "--json")
	if err := json.Unmarshal([]byte(r.out), &m); err != nil || m["declined"] != float64(0) || m["partial"] != float64(0) {
		t.Errorf("json: %v %s", err, r.out)
	}
}

func TestCleanWritesLog(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	want := itemBytes(t, w, "c/aa")
	if r := runC(t, deps, "", false, "clean", "--yes"); r.code != 0 {
		t.Fatalf("code=%d", r.code)
	}
	p := filepath.Join(w.State, "log.jsonl")
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("log: %v %v", err, fi)
	}
	b, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 6 {
		t.Fatalf("lines: %d\n%s", len(lines), b)
	}
	var started, ok int
	for _, l := range lines {
		var e struct {
			Run, Result string
			Paths       []string
			Bytes       int64
		}
		if err := json.Unmarshal([]byte(l), &e); err != nil || e.Run == "" || len(e.Paths) == 0 || e.Bytes != want {
			t.Fatalf("bad line %q: %v", l, err)
		}
		switch e.Result {
		case "started":
			started++
		case "ok":
			ok++
		}
	}
	if started != 3 || ok != 3 {
		t.Errorf("started=%d ok=%d", started, ok)
	}
}

func TestCleanRootsErrorFailsClosed(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	if err := os.MkdirAll(filepath.Join(w.State, "trash"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.State, "trash", "volumes.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := plantExpired(t, w.State)
	r := runC(t, deps, "", false, "clean", "--yes")
	if r.code != 1 || !exists(old) || !exists(filepath.Join(w.Home, "c/aa/f.bin")) {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
}

func TestCleanPrintsConfigWarnings(t *testing.T) {
	_, deps := cleanWorld(t, threeRules()...)
	cfg := "project_roots: [\"$DEVSWEEP_UNSET_TEST_VAR/x\"]\n"
	if err := os.MkdirAll(deps.Dirs.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deps.Dirs.Config, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runC(t, deps, "", false, "clean", "--dry-run")
	if !strings.Contains(r.errs, "warning: project_roots entry") {
		t.Errorf("errs: %q", r.errs)
	}
}

func TestCleanHowMatchesAudit(t *testing.T) {
	it := audit.Item{Clean: []string{"uv", "cache", "prune"}, Targets: []string{"a", "b"}, Risk: rules.Safe}
	if got := cleanHow(it); got != "uv cache prune (2)" {
		t.Errorf("%q", got)
	}
	if got := cleanHow(audit.Item{Risk: rules.Backup, Paths: []string{"/x"}}); got != "move to trash" {
		t.Errorf("%q", got)
	}
}

func TestCleanRunnerCarriesCleanTimeout(t *testing.T) {
	d := 7 * time.Minute
	st := state{
		Cfg:     config.Config{CleanTimeout: d},
		Trash:   trash.NewStore(t.TempDir(), t.TempDir(), "test"),
		RealEnv: true,
		Env:     audit.Env{Runner: execx.OSRunner{Timeout: 10 * time.Second}},
	}
	eng := newCleanEngine(st, nil, "run")
	want := execx.OSRunner{Timeout: d}
	if eng.CleanTimeout != d {
		t.Errorf("engine CleanTimeout = %v", eng.CleanTimeout)
	}
	if got, ok := eng.Runner.(execx.OSRunner); !ok || got != want {
		t.Errorf("engine runner = %#v", eng.Runner)
	}
	if got, ok := st.Trash.Runner.(execx.OSRunner); !ok || got != want {
		t.Errorf("trash runner = %#v", st.Trash.Runner)
	}
}

func skipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("chmod-based failures do not apply to root")
	}
}

func emptyDeps(t *testing.T) (*testfs.World, Deps) {
	t.Helper()
	w, deps := cleanWorld(t)
	deps.Rules = []rules.Rule{rule("zz", rules.Safe, "nothing/here")}
	return w, deps
}

func TestCleanEmptyPlan(t *testing.T) {
	_, deps := emptyDeps(t)
	for _, tc := range []struct {
		args []string
		term bool
	}{{[]string{"--yes"}, false}, {nil, true}} {
		r := runC(t, deps, "", tc.term, append([]string{"clean"}, tc.args...)...)
		if r.code != 0 || r.out != "nothing to clean\n" {
			t.Errorf("%v: code=%d out=%q", tc.args, r.code, r.out)
		}
	}
	if r := runC(t, deps, "", false, "clean", "--dry-run"); r.code != 0 || r.out != "nothing to clean\n" {
		t.Errorf("dry-run: code=%d out=%q", r.code, r.out)
	}
	r := runC(t, deps, "", false, "clean", "--yes", "--json")
	var m map[string]any
	if err := json.Unmarshal([]byte(r.out), &m); err != nil || r.code != 0 {
		t.Fatalf("%v %d %s", err, r.code, r.out)
	}
	if items, ok := m["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("items: %v", m["items"])
	}
	for _, k := range []string{"run_id", "done", "partial", "skipped", "failed", "declined", "estimated", "freed", "freed_error", "to_trash", "interrupted", "excluded"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
}

type blockingReader struct{ ch chan struct{} }

func (b blockingReader) Read([]byte) (int, error) { <-b.ch; return 0, io.EOF }

func TestCleanInterruptAtPrompts(t *testing.T) {
	for _, args := range [][]string{{"clean"}, {"clean", "-i"}} {
		w, deps := cleanWorld(t, threeRules()...)
		br := blockingReader{ch: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		deps.AfterPlan = func() { go func() { time.Sleep(50 * time.Millisecond); cancel() }() }
		term := true
		deps.Stdin, deps.StdinIsTerminal = br, &term
		var out bytes.Buffer
		cmd := NewRootCmdWith(&out, deps)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		done := make(chan error, 1)
		go func() { done <- cmd.ExecuteContext(ctx) }()
		select {
		case err := <-done:
			if exitCode(err) != 130 || strings.Contains(out.String(), "nothing cleaned") {
				t.Errorf("%v: code=%d out=%q", args, exitCode(err), out.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%v: blocked past cancel", args)
		}
		close(br.ch)
		if !exists(filepath.Join(w.Home, "c/aa/f.bin")) {
			t.Errorf("%v: touched", args)
		}
	}
}

func TestCleanNamedExcludedExit2EvenWhenPlanEmpty(t *testing.T) {
	rs := threeRules()
	rs[0].Busy = rules.BusySpec{Processes: []string{"x"}}
	_, deps := cleanWorld(t, rs...)
	deps.Env.Busy = stubBusy{}
	r := runC(t, deps, "", false, "clean", "--yes", "--json", "aa")
	if r.code != 2 {
		t.Fatalf("code=%d out=%s", r.code, r.out)
	}
	var m struct {
		Excluded []struct {
			ID, Name, Reason string
			Named            bool
		}
	}
	if err := json.Unmarshal([]byte(r.out), &m); err != nil || len(m.Excluded) != 1 || !m.Excluded[0].Named || m.Excluded[0].Reason != "in use: stub busy" {
		t.Errorf("%v %+v\n%s", err, m, r.out)
	}
}

func TestCleanJSONFreedError(t *testing.T) {
	m := runJSON(clean.Plan{}, clean.Result{FreedErr: errors.New("statfs gone")})
	if m["freed_error"] != "statfs gone" {
		t.Errorf("%v", m["freed_error"])
	}
	if m := runJSON(clean.Plan{}, clean.Result{}); m["freed_error"] != nil {
		t.Errorf("%v", m["freed_error"])
	}
	var b bytes.Buffer
	printResult(&b, clean.Result{FreedErr: errors.New("x")})
	if !strings.Contains(b.String(), "actually freed could not measure") {
		t.Errorf("%s", b.String())
	}
}

func TestCleanDryRunWhileLockHeld(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	lk, err := lock.Acquire(filepath.Join(w.State, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lk.Release() }()
	if r := runC(t, deps, "", false, "clean", "--dry-run"); r.code != 0 || !strings.Contains(r.out, "Item aa") {
		t.Errorf("code=%d errs=%q", r.code, r.errs)
	}
}

func TestCleanJSONPurgeNoticeOnStderr(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	plantExpired(t, w.State)
	r := runC(t, deps, "", false, "clean", "--yes", "--json")
	var m map[string]any
	if err := json.Unmarshal([]byte(r.out), &m); err != nil || !strings.Contains(r.errs, "purged 1 expired trash entries (freed ~") {
		t.Errorf("%v out=%q errs=%q", err, r.out, r.errs)
	}
}

func TestCleanInteractiveNamedBackup(t *testing.T) {
	w, deps := cleanWorld(t, rule("bk", rules.Backup, "c/bk"))
	bk := format.Bytes(itemBytes(t, w, "c/bk"))
	r := runC(t, deps, "y\n", true, "clean", "-i", "bk")
	if r.code != 0 || !strings.Contains(r.out, "Clean Item bk ("+bk+", move to trash)? [y/N/q]") || exists(filepath.Join(w.Home, "c/bk")) {
		t.Fatalf("code=%d out=%q", r.code, r.out)
	}
	if m, _ := filepath.Glob(filepath.Join(w.State, "trash", "*", "manifest.json")); len(m) != 1 {
		t.Errorf("manifests %v", m)
	}
}

type failLog struct{ n int }

func (f *failLog) Append(runlog.Entry) error { f.n++; return errors.New("disk full") }

func TestCleanAutoPurgeWriteAhead(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	old := plantExpired(t, w.State)
	st, err := deps.resolve()
	if err != nil {
		t.Fatal(err)
	}
	lg := &failLog{}
	err = autoPurge(context.Background(), st, lg, "run", io.Discard, io.Discard)
	if err == nil || !exists(old) || lg.n != 1 {
		t.Errorf("err=%v kept=%v appends=%d", err, exists(old), lg.n)
	}
}

func TestCleanCommandRuleWithIgnoredSubfolderNotRun(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("cache/other.bin", 1<<20)
	w.WriteFile("cache/keep/f.bin", 1<<20)
	run := &execx.FakeRunner{Missing: map[string]bool{}}
	env := &audit.Env{Home: w.Home, GOOS: runtime.GOOS, Getenv: func(string) string { return "" }, Runner: run, Now: time.Now()}
	dirs := &paths.Dirs{Home: w.Home, Config: filepath.Join(w.Root, "cfg"), State: w.State}
	r := rule("tl", rules.Safe, "cache")
	r.Clean = rules.CleanSpec{Command: []string{"tool", "purge"}}
	deps := Deps{Env: env, Dirs: dirs, Rules: []rules.Rule{r}}
	if err := os.MkdirAll(dirs.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "ignore: [\"" + filepath.Join(w.Home, "cache", "keep") + "\"]\n"
	if err := os.WriteFile(filepath.Join(dirs.Config, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	res := runC(t, deps, "", false, "clean", "--yes", "tl")
	if len(run.Calls) != 0 {
		t.Fatalf("command ran: %v", run.Calls)
	}
	if !strings.Contains(res.out, "contains excluded paths") {
		t.Errorf("reason not shown: out=%q errs=%q", res.out, res.errs)
	}
	if res.code != 2 {
		t.Errorf("code = %d, out=%q errs=%q", res.code, res.out, res.errs)
	}
	if !exists(filepath.Join(w.Home, "cache", "keep", "f.bin")) || !exists(filepath.Join(w.Home, "cache", "other.bin")) {
		t.Error("files touched")
	}
	dry := runC(t, deps, "", false, "clean", "--dry-run", "--json")
	if !strings.Contains(dry.out, `"reason": "contains excluded paths"`) {
		t.Errorf("dry-run json: %s", dry.out)
	}
}

// hookLog records entries and calls fn on each.
type hookLog struct {
	entries []runlog.Entry
	fn      func(runlog.Entry) error
}

func (h *hookLog) Append(e runlog.Entry) error {
	h.entries = append(h.entries, e)
	if h.fn != nil {
		return h.fn(e)
	}
	return nil
}

func TestAutoPurgeInterruptedBetweenIDs(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	first := plantExpiredID(t, w.State, "20200101-000000-1")
	second := plantExpiredID(t, w.State, "20200101-000000-2")
	st, err := deps.resolve()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lg := &hookLog{fn: func(e runlog.Entry) error {
		if e.Result == runlog.ResultOK {
			cancel() // Ctrl-C right after the first purge
		}
		return nil
	}}
	err = autoPurge(ctx, st, lg, "run", io.Discard, io.Discard)
	if exitCode(err) != 130 {
		t.Fatalf("err = %v, code %d", err, exitCode(err))
	}
	// The order is the store's; whichever went first is purged, the other is
	// left and logged as interrupted.
	gone1, gone2 := !exists(first), !exists(second)
	if gone1 == gone2 {
		t.Fatalf("exactly one entry must be purged: first gone=%v second gone=%v", gone1, gone2)
	}
	left := "20200101-000000-1"
	if gone1 {
		left = "20200101-000000-2"
	}
	last := lg.entries[len(lg.entries)-1]
	if last.Entry != left || last.Result != runlog.ResultError || last.Error != "interrupted" {
		t.Errorf("last log line %+v, want %s interrupted", last, left)
	}
}

func TestAutoPurgeLogFailureAfterPurgeExits2(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	old := plantExpired(t, w.State)
	st, err := deps.resolve()
	if err != nil {
		t.Fatal(err)
	}
	lg := &hookLog{fn: func(e runlog.Entry) error {
		if e.Result == runlog.ResultOK {
			return errors.New("disk full")
		}
		return nil
	}}
	err = autoPurge(context.Background(), st, lg, "run", io.Discard, io.Discard)
	if exitCode(err) != 2 || exists(old) {
		t.Errorf("err=%v code=%d kept=%v", err, exitCode(err), exists(old))
	}
}

func TestMarkInterruptedFromPromptCancel(t *testing.T) {
	res := markInterrupted(clean.Result{}, context.Canceled)
	if !res.Interrupted || res.ExitCode() != 130 || runJSON(clean.Plan{}, res)["interrupted"] != true {
		t.Errorf("%+v", res)
	}
	if markInterrupted(clean.Result{}, nil).Interrupted {
		t.Error("no cancel, but interrupted")
	}
}

func TestLongRunnerZeroTimeoutDefaults(t *testing.T) {
	_, deps := cleanWorld(t, threeRules()...)
	st, err := deps.resolve()
	if err != nil {
		t.Fatal(err)
	}
	st.RealEnv = true
	st.Cfg.CleanTimeout = 0
	r, ok := longRunner(st).(execx.OSRunner)
	if !ok || r.Timeout != 30*time.Minute {
		t.Errorf("runner = %#v", longRunner(st))
	}
}

func TestAuditWarnsWhenTrashRootsUnreadable(t *testing.T) {
	w, deps := cleanWorld(t, threeRules()...)
	if err := os.MkdirAll(filepath.Join(w.State, "trash"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.State, "trash", "volumes.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runC(t, deps, "", false, "audit")
	if r.code != 0 || !strings.Contains(r.errs, "warning: trash roots could not be read") {
		t.Errorf("code=%d errs=%q", r.code, r.errs)
	}
}
