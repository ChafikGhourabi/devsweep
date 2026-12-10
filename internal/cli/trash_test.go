package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/lock"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/testfs"
	"github.com/ChafikGhourabi/devsweep/internal/trash"
)

func backupRules() []rules.Rule {
	return []rules.Rule{rule("b1", rules.Backup, "c/b1"), rule("b2", rules.Backup, "c/b2"), rule("b3", rules.Backup, "c/b3")}
}

// trashed cleans the named backup items into the world's trash and returns
// the entry ids, oldest first.
func trashed(t *testing.T, deps Deps, w *testfs.World, names ...string) []string {
	t.Helper()
	r := runC(t, deps, "y\n", true, append([]string{"clean"}, names...)...)
	if r.code != 0 {
		t.Fatalf("clean: code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	ms, _ := filepath.Glob(filepath.Join(w.State, "trash", "*", "manifest.json"))
	var ids []string
	for _, m := range ms {
		ids = append(ids, filepath.Base(filepath.Dir(m)))
	}
	if len(ids) != len(names) {
		t.Fatalf("ids %v for %v", ids, names)
	}
	return ids
}

func logLines(t *testing.T, w *testfs.World) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.State, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func countLog(t *testing.T, w *testfs.World, action, result, entry string) int {
	n := 0
	for _, m := range logLines(t, w) {
		if m["action"] == action && m["result"] == result && (entry == "" || m["entry"] == entry) {
			n++
		}
	}
	return n
}

func TestTrashListEmptyAndEntries(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	r := runC(t, deps, "", false, "trash", "list")
	if r.code != 0 || !strings.Contains(r.out, "trash is empty") {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	ids := trashed(t, deps, w, "b1")
	r = runC(t, deps, "", false, "trash", "list")
	for _, want := range []string{"ID", "NAME", "KIND", "SIZE", "AGE", "EXPIRES", ids[0], "Item b1", "paths", "~1.1 MB", "today", "d"} {
		if r.code != 0 || !strings.Contains(r.out, want) {
			t.Fatalf("missing %q: code=%d out=%q", want, r.code, r.out)
		}
	}
	if !regexp.MustCompile(`in (29|30)d`).MatchString(r.out) {
		t.Errorf("expires: %q", r.out)
	}
	r = runC(t, deps, "", false, "trash", "list", "--json")
	var es []map[string]any
	if err := json.Unmarshal([]byte(r.out), &es); err != nil || len(es) != 1 {
		t.Fatalf("%v %s", err, r.out)
	}
	if sortedJoinKeys(es[0]) != "bytes created expires id kind name paths" || es[0]["id"] != ids[0] {
		t.Errorf("keys: %v", es[0])
	}
	// Empty JSON is [] not null.
	w2, deps2 := cleanWorld(t, backupRules()...)
	_ = w2
	if r := runC(t, deps2, "", false, "trash", "list", "--json"); strings.TrimSpace(r.out) != "[]" {
		t.Errorf("empty json: %q", r.out)
	}
}

func TestTrashListNoStateCreated(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	if err := os.RemoveAll(w.State); err != nil {
		t.Fatal(err)
	}
	if r := runC(t, deps, "", false, "trash", "list"); r.code != 0 {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	if exists(w.State) {
		t.Errorf("state dir created: %v", w.Tree(w.State))
	}
}

func TestTrashRestoreRoundTrip(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	orig := filepath.Join(w.Home, "c/b1/f.bin")
	if exists(orig) {
		t.Fatal("not moved")
	}
	r := runC(t, deps, "", false, "trash", "restore", ids[0])
	if r.code != 0 || !strings.Contains(r.out, "restored Item b1 (1 paths)") {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	fi, err := os.Stat(orig)
	if err != nil || fi.Size() != 1<<20 {
		t.Fatalf("restored file: %v %v", fi, err)
	}
	if exists(filepath.Join(w.State, "trash", ids[0])) {
		t.Error("entry still there")
	}
	if countLog(t, w, "restore", "started", ids[0]) != 1 || countLog(t, w, "restore", "ok", ids[0]) != 1 {
		t.Errorf("log: %v", logLines(t, w))
	}
}

func TestTrashRestoreConflict(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	orig := filepath.Join(w.Home, "c/b1")
	if err := os.MkdirAll(orig, 0o755); err != nil {
		t.Fatal(err)
	}
	r := runC(t, deps, "", false, "trash", "restore", ids[0])
	if r.code != 1 || !strings.Contains(r.errs, "original path exists: ") {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	if !exists(filepath.Join(w.State, "trash", ids[0], "manifest.json")) {
		t.Error("entry damaged")
	}
	if l := runC(t, deps, "", false, "trash", "list"); !strings.Contains(l.out, ids[0]) {
		t.Errorf("entry not listed: %s", l.out)
	}
	if countLog(t, w, "restore", "error", ids[0]) != 1 {
		t.Errorf("log: %v", logLines(t, w))
	}
}

func TestTrashRestoreUnknownID(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	if err := os.RemoveAll(w.State); err != nil {
		t.Fatal(err)
	}
	r := runC(t, deps, "", false, "trash", "restore", "20200101-000000-9")
	if r.code != 1 || !strings.Contains(r.errs, "no such trash entry: 20200101-000000-9") {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	if exists(w.State) {
		t.Errorf("state created: %v", w.Tree(w.State))
	}
}

func TestTrashPurgeAll(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1", "b2")
	r := runC(t, deps, "y\n", true, "trash", "purge")
	if r.code != 0 || !strings.Contains(r.out, "Purge 2 entries, ~2.1 MB? [y/N]") || !strings.Contains(r.out, "purged 2 entries (freed ") {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	for _, id := range ids {
		if exists(filepath.Join(w.State, "trash", id)) {
			t.Errorf("%s remains", id)
		}
		if countLog(t, w, "purge", "started", id) != 1 || countLog(t, w, "purge", "ok", id) != 1 {
			t.Errorf("log for %s: %v", id, logLines(t, w))
		}
	}
	ids = trashed(t, deps, w, "b3")
	r = runC(t, deps, "", false, "trash", "purge", "--yes")
	if r.code != 0 || strings.Contains(r.out, "[y/N]") || exists(filepath.Join(w.State, "trash", ids[0])) {
		t.Fatalf("--yes: code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	if r := runC(t, deps, "", false, "trash", "purge", "--yes"); r.code != 0 || !strings.Contains(r.out, "trash is empty") {
		t.Errorf("empty: %d %q", r.code, r.out)
	}
}

func TestTrashPurgeDeclined(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	r := runC(t, deps, "n\n", true, "trash", "purge")
	if r.code != 0 || !exists(filepath.Join(w.State, "trash", ids[0])) || !strings.Contains(r.out, "nothing purged") {
		t.Fatalf("code=%d out=%q", r.code, r.out)
	}
}

func TestTrashPurgeOlderThan(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	fresh := trashed(t, deps, w, "b1")
	old := plantExpired(t, w.State)
	r := runC(t, deps, "", false, "trash", "purge", "--older-than", "30d")
	if r.code != 0 || strings.Contains(r.out, "[y/N]") || !strings.Contains(r.out, "purged 1 entries (freed ") {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	if exists(old) || !exists(filepath.Join(w.State, "trash", fresh[0])) {
		t.Error("wrong entries purged")
	}
	id := filepath.Base(old)
	if countLog(t, w, "purge", "started", id) != 1 || countLog(t, w, "purge", "ok", id) != 1 {
		t.Errorf("log: %v", logLines(t, w))
	}
}

func TestTrashPurgeBadDuration(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	for _, v := range []string{"30", "abc", "-5d", "3.5d", "d", "30h"} {
		r := runC(t, deps, "", false, "trash", "purge", "--older-than", v)
		if r.code != 1 || !strings.Contains(r.errs, `invalid --older-than "`+v+`" (use <N>d, for example 30d)`) {
			t.Errorf("%q: code=%d errs=%q", v, r.code, r.errs)
		}
	}
	r := runC(t, deps, "", false, "trash", "purge", "--older-than", "0d")
	if r.code != 1 || !strings.Contains(r.errs, "older-than must be at least 1 day") {
		t.Errorf("0d: code=%d errs=%q", r.code, r.errs)
	}
	if !exists(filepath.Join(w.State, "trash", ids[0])) {
		t.Error("purged")
	}
}

func TestTrashPurgeNoTerminal(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	r := runC(t, deps, "y\n", false, "trash", "purge")
	if r.code != 1 || !strings.Contains(r.errs, "purge needs a terminal to confirm; use --yes") || !exists(filepath.Join(w.State, "trash", ids[0])) {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
}

func TestTrashLockHeld(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	lk, err := lock.Acquire(filepath.Join(w.State, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lk.Release() }()
	for _, args := range [][]string{{"trash", "restore", ids[0]}, {"trash", "purge", "--yes"}, {"trash", "purge", "--older-than", "1d"}} {
		r := runC(t, deps, "", false, args...)
		if r.code != 1 || !strings.Contains(r.errs, "another devsweep clean, restore or purge is running") {
			t.Errorf("%v: code=%d errs=%q", args, r.code, r.errs)
		}
	}
	if !exists(filepath.Join(w.State, "trash", ids[0], "manifest.json")) {
		t.Error("entry touched")
	}
	// list takes no lock.
	if r := runC(t, deps, "", false, "trash", "list"); r.code != 0 {
		t.Errorf("list: %d", r.code)
	}
}

func TestTrashPurgeInterrupted(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1", "b2", "b3")
	ctx, cancel := context.WithCancel(context.Background())
	var first string
	deps.AfterPurgeEntry = func(id string) {
		if first == "" {
			first = id
			cancel()
		}
	}
	r := runCtx(t, ctx, deps, "", false, "trash", "purge", "--yes")
	if r.code != 130 {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	left := 0
	for _, id := range ids {
		if exists(filepath.Join(w.State, "trash", id)) {
			left++
		} else if id != first {
			t.Errorf("%s gone but not first", id)
		}
	}
	if left != 2 || first == "" {
		t.Errorf("left=%d first=%q", left, first)
	}
	if countLog(t, w, "purge", "started", first) != 1 || countLog(t, w, "purge", "ok", first) != 1 || countLog(t, w, "purge", "started", "") != 1 {
		t.Errorf("log: %v", logLines(t, w))
	}
}

func TestTrashRootsErrorExit1(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	if err := os.MkdirAll(filepath.Join(w.State, "trash"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.State, "trash", "volumes.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := plantExpired(t, w.State)
	for _, args := range [][]string{{"trash", "list"}, {"trash", "restore", "x"}, {"trash", "purge", "--yes"}} {
		if r := runC(t, deps, "", false, args...); r.code != 1 || !strings.Contains(r.errs, "trash:") {
			t.Errorf("%v: code=%d errs=%q", args, r.code, r.errs)
		}
	}
	if !exists(old) || exists(filepath.Join(w.State, "log.jsonl")) {
		t.Error("changed something")
	}
}

func TestTrashRestorePendingPartialExit2(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	// Make the entry pending and drop its stored data.
	mp := filepath.Join(w.State, "trash", ids[0], "manifest.json")
	b, _ := os.ReadFile(mp)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["state"] = "pending"
	b, _ = json.Marshal(m)
	if err := os.WriteFile(mp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Join(w.State, "trash", ids[0]))
	for _, e := range ents {
		if e.Name() != "manifest.json" {
			_ = os.RemoveAll(filepath.Join(w.State, "trash", ids[0], e.Name()))
		}
	}
	r := runC(t, deps, "", false, "trash", "restore", ids[0])
	if r.code != 2 || !strings.Contains(r.errs, "restored 0 of 1; missing:") {
		t.Fatalf("code=%d errs=%q", r.code, r.errs)
	}
	if countLog(t, w, "restore", "partial", ids[0]) != 1 {
		t.Errorf("log: %v", logLines(t, w))
	}
}

func plantCorrupt(t *testing.T, state string) string {
	t.Helper()
	dir := filepath.Join(state, "trash", "20210101-000000-7")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestTrashUnreadableEntriesReported(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	ids := trashed(t, deps, w, "b1")
	bad := plantCorrupt(t, w.State)
	note := "1 unreadable trash entries skipped"
	r := runC(t, deps, "", false, "trash", "list")
	if r.code != 0 || !strings.Contains(r.errs, note) || strings.Contains(r.out, "unreadable") || !strings.Contains(r.out, ids[0]) {
		t.Fatalf("list: code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	r = runC(t, deps, "", false, "trash", "list", "--json")
	var es []map[string]any
	if err := json.Unmarshal([]byte(r.out), &es); err != nil || len(es) != 1 || !strings.Contains(r.errs, note) {
		t.Fatalf("json: %v out=%q errs=%q", err, r.out, r.errs)
	}
	r = runC(t, deps, "", false, "trash", "purge", "--yes")
	if r.code != 0 || !strings.Contains(r.errs, note) || !exists(bad) || exists(filepath.Join(w.State, "trash", ids[0])) {
		t.Fatalf("purge: code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
}

type fnRunner struct {
	fn    func(key string) ([]byte, error)
	calls []string
}

func (f *fnRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	k := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, k)
	return f.fn(k)
}
func (f *fnRunner) LookPath(string) (string, error) { return "/fake", nil }

func plantDocker(t *testing.T, state string) string {
	t.Helper()
	id := "20260101-000000-3"
	dir := filepath.Join(state, "trash", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "volume.tar"), []byte("tar"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := trash.Manifest{ID: id, Name: "Docker volume vol1", Risk: rules.Backup, Kind: trash.KindDocker,
		Docker: &trash.DockerInfo{Name: "vol1", Driver: "local"}, Created: time.Now(), State: "complete"}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestTrashDockerEntries(t *testing.T) {
	cases := []struct {
		name    string
		fn      func(id string) func(string) ([]byte, error)
		code    int
		out     string
		errs    string
		removed bool
	}{
		{"ok", func(id string) func(string) ([]byte, error) {
			return func(k string) ([]byte, error) {
				switch {
				case k == "docker volume inspect vol1":
					return nil, errors.New("no such volume")
				case strings.HasPrefix(k, "docker volume inspect --format"):
					return []byte(`{"Labels":{"devsweep.restore":"` + id + `"}}`), nil
				}
				return nil, nil
			}
		}, 0, "restored docker volume vol1", "", true},
		{"exists", func(string) func(string) ([]byte, error) {
			return func(string) ([]byte, error) { return nil, nil }
		}, 1, "", "docker volume exists: vol1", false},
		{"adopted", func(string) func(string) ([]byte, error) {
			return func(k string) ([]byte, error) {
				switch {
				case k == "docker volume inspect vol1":
					return nil, errors.New("no such volume")
				case strings.HasPrefix(k, "docker volume inspect --format"):
					return []byte(`{"Labels":{}}`), nil
				}
				return nil, nil
			}
		}, 1, "", "volume already exists: vol1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, deps := cleanWorld(t, backupRules()...)
			id := plantDocker(t, w.State)
			deps.Env.Runner = &fnRunner{fn: tc.fn(id)}
			l := runC(t, deps, "", false, "trash", "list")
			if !strings.Contains(l.out, id) || !strings.Contains(l.out, "docker-volume") || !strings.Contains(l.out, "Docker volume vol1") {
				t.Fatalf("list: %q", l.out)
			}
			r := runC(t, deps, "", false, "trash", "restore", id)
			if r.code != tc.code || !strings.Contains(r.out, tc.out) || !strings.Contains(r.errs, tc.errs) {
				t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
			}
			if got := !exists(filepath.Join(w.State, "trash", id)); got != tc.removed {
				t.Errorf("entry removed=%v", got)
			}
			if !tc.removed && !exists(filepath.Join(w.State, "trash", id, "volume.tar")) {
				t.Error("tar gone")
			}
		})
	}
}

func plantExpiredID(t *testing.T, state, id string) string {
	t.Helper()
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

func TestTrashPurgeOlderThanPerEntryInterrupt(t *testing.T) {
	w, deps := cleanWorld(t, backupRules()...)
	var dirs []string
	for _, id := range []string{"20200101-000000-1", "20200101-000000-2", "20200101-000000-3"} {
		dirs = append(dirs, plantExpiredID(t, w.State, id))
	}
	ctx, cancel := context.WithCancel(context.Background())
	var first string
	deps.AfterPurgeEntry = func(id string) {
		if first == "" {
			first = id
			cancel()
		}
	}
	r := runCtx(t, ctx, deps, "", false, "trash", "purge", "--older-than", "30d")
	if r.code != 130 || first == "" {
		t.Fatalf("code=%d out=%q errs=%q", r.code, r.out, r.errs)
	}
	left := 0
	for _, d := range dirs {
		if exists(d) {
			left++
		}
	}
	if left != 2 || countLog(t, w, "purge", "started", "") != 1 || countLog(t, w, "purge", "ok", first) != 1 {
		t.Errorf("left=%d log=%v", left, logLines(t, w))
	}
}
