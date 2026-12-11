package trash

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/testfs"
)

func newStore(w *testfs.World) *Store { return NewStore(w.State, w.Home, "v-test") }

func item(paths ...string) audit.Item {
	return audit.Item{ID: "item-1", RuleID: "rule-1", Name: "Thing", Risk: rules.Backup, Paths: paths, Bytes: 1234}
}

func wantErr(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("error = %v, want %q", err, text)
	}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestMoveRenames(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("data/one.bin", 100)
	before, _ := os.Lstat(p)
	id, err := s.Move(context.Background(), item(p), []string{p})
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^\d{8}-\d{6}-\d+$`).MatchString(id) {
		t.Fatalf("id %q", id)
	}
	stored := filepath.Join(w.State, "trash", id, "0-one.bin")
	after, err := os.Lstat(stored)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("inode changed: not a rename")
	}
	if exists(p) {
		t.Error("original still there")
	}
	if got := mode(t, filepath.Join(w.State, "trash")); got != 0o700 {
		t.Errorf("root mode %v", got)
	}
	if got := mode(t, filepath.Dir(stored)); got != 0o700 {
		t.Errorf("entry mode %v", got)
	}
	if got := mode(t, filepath.Join(filepath.Dir(stored), "manifest.json")); got != 0o600 {
		t.Errorf("manifest mode %v", got)
	}
	m, err := s.Manifest(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != id || m.ItemID != "item-1" || m.RuleID != "rule-1" || m.Name != "Thing" || m.Risk != rules.Backup ||
		m.Kind != KindPaths || m.Bytes != 1234 || m.Version != "v-test" || m.Created.IsZero() ||
		len(m.Paths) != 1 || m.Paths[0] != (Moved{Original: p, Stored: "0-one.bin"}) {
		t.Errorf("manifest %+v", m)
	}
}

func TestMoveRollsBackOnPartialFailure(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	a, b := w.WriteFile("a/one", 10), w.WriteFile("b/two", 10)
	calls := 0
	s.rename = func(o, n string) error {
		calls++
		if calls == 2 {
			return errors.New("boom")
		}
		return os.Rename(o, n)
	}
	_, err := s.Move(context.Background(), item(a, b), []string{a, b})
	wantErr(t, err, "boom")
	if !exists(a) || !exists(b) {
		t.Fatal("data lost")
	}
	ents, _ := os.ReadDir(filepath.Join(w.State, "trash"))
	if len(ents) != 0 {
		t.Errorf("entry left behind: %v", ents)
	}
}

func fakeVolume(w *testfs.World, s *Store) string {
	vol := filepath.Join(w.Home, "vol2")
	if err := os.MkdirAll(vol, 0o755); err != nil {
		panic(err)
	}
	s.device = func(p string) (uint64, bool) {
		if p == vol || strings.HasPrefix(p, vol+string(filepath.Separator)) {
			return 2, true
		}
		return 1, true
	}
	s.mountRoot = func(string) string { return vol }
	return vol
}

func TestMoveCrossVolumeUsesMountRootTrash(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	vol := fakeVolume(w, s)
	p := filepath.Join(vol, "x", "data")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Lstat(p)
	id, err := s.Move(context.Background(), item(p), []string{p})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(vol, ".devsweep-trash")
	after, err := os.Lstat(filepath.Join(root, id, "0-data"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("not a rename")
	}
	if got := mode(t, root); got != 0o700 {
		t.Errorf("root mode %v", got)
	}
	if got, err := s.Roots(); err != nil || len(got) != 2 || got[1] != root {
		t.Errorf("roots %v %v", got, err)
	}
	infos, err := s.List(context.Background())
	if err != nil || len(infos) != 1 || infos[0].ID != id {
		t.Fatalf("list %v %v", infos, err)
	}
	if _, err := s.Restore(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !exists(p) || exists(filepath.Join(root, id)) {
		t.Error("restore did not bring it back / remove the entry")
	}
}

func TestMoveCrossVolumeCannotCreateTrash(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	vol := fakeVolume(w, s)
	p := filepath.Join(vol, "data")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(vol, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(vol, 0o755) })
	if os.Geteuid() != 0 {
		_, err := s.Move(context.Background(), item(p), []string{p})
		wantErr(t, err, "cannot trash on this volume")
		if !exists(p) {
			t.Error("moved")
		}
	}
	_ = os.Chmod(vol, 0o755)
	home := w.WriteFile("h/file", 1)
	_, err := s.Move(context.Background(), item(p, home), []string{p, home})
	wantErr(t, err, "paths are on different volumes")
	if !exists(p) || !exists(home) {
		t.Error("moved")
	}
}

func TestMoveRefusesOutsideHome(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	out := filepath.Join(w.Canary, "canary.txt")
	_, err := s.Move(context.Background(), item(out), []string{out})
	wantErr(t, err, "path outside the home folder: "+out)
	if !exists(out) {
		t.Fatal("moved")
	}
	// the home folder itself is not "under" home
	_, err = s.Move(context.Background(), item(w.Home), []string{w.Home})
	wantErr(t, err, "path outside the home folder")

	// Restore: a manifest edited to hold an outside path.
	p := w.WriteFile("d/f", 1)
	id, err := s.Move(context.Background(), item(p), []string{p})
	if err != nil {
		t.Fatal(err)
	}
	editManifest(t, s, id, func(m *Manifest) { m.Paths[0].Original = filepath.Join(w.Canary, "new") })
	_, err = s.Restore(context.Background(), id)
	wantErr(t, err, "path outside the home folder: "+filepath.Join(w.Canary, "new"))
	if exists(filepath.Join(w.Canary, "new")) {
		t.Error("restored outside home")
	}
}

func editManifest(t *testing.T, s *Store, id string, f func(*Manifest)) {
	t.Helper()
	dir := filepath.Join(s.trashRoot(), id)
	m, err := readManifest(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	f(&m)
	if err := os.Remove(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}
}

func TestMountRootWalksUp(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	deep := filepath.Join(w.Root, "a", "b", "c")
	mp := filepath.Join(w.Root, "a")
	s.device = func(p string) (uint64, bool) {
		if p == mp || strings.HasPrefix(p, mp+"/") {
			return 2, true
		}
		return 1, true
	}
	if got := s.defaultMountRoot(deep); got != mp {
		t.Errorf("got %s want %s", got, mp)
	}
	s.device = func(string) (uint64, bool) { return 1, true }
	if got := s.defaultMountRoot(deep); got != "/" {
		t.Errorf("got %s want /", got)
	}
}

func TestRootsListsVolumeRoots(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	if err := os.MkdirAll(filepath.Join(w.State, "trash"), 0o700); err != nil {
		t.Fatal(err)
	}
	v1, v2 := filepath.Join(w.Root, "v1", ".devsweep-trash"), filepath.Join(w.Root, "v2", ".devsweep-trash")
	if err := os.WriteFile(filepath.Join(w.State, "trash", "volumes.json"), []byte(`["`+v1+`","`+v2+`"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.Roots()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(w.State, "trash"), v1, v2}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("roots %v want %v", got, want)
	}
}

func TestMoveRefusesNonRename(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("d/f", 5)
	s.rename = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
	_, err := s.Move(context.Background(), item(p), []string{p})
	if !errors.Is(err, syscall.EXDEV) {
		t.Fatalf("err %v", err)
	}
	if !exists(p) {
		t.Fatal("source touched")
	}
	ents, _ := os.ReadDir(filepath.Join(w.State, "trash"))
	if len(ents) != 0 {
		t.Errorf("leftovers %v", ents)
	}
}

func TestListEntries(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s.now = func() time.Time { return t0 }
	a := w.WriteFile("a/f", 4096)
	ida, err := s.Move(context.Background(), item(a), []string{a})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return t0.Add(time.Hour) }
	b := w.WriteFile("b/g", 8192)
	idb, err := s.Move(context.Background(), item(b), []string{b})
	if err != nil {
		t.Fatal(err)
	}
	infos, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 2 || infos[0].ID != idb || infos[1].ID != ida {
		t.Fatalf("order %+v", infos)
	}
	if infos[0].Name != "Thing" || infos[0].Kind != KindPaths || infos[0].SizeNow < 8192 || !infos[0].Created.Equal(t0.Add(time.Hour)) {
		t.Errorf("info %+v", infos[0])
	}
}

func TestRestoreOK(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("d/f", 5)
	id, _ := s.Move(context.Background(), item(p), []string{p})
	m, err := s.Restore(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !exists(p) || exists(filepath.Join(w.State, "trash", id)) || m.ID != id {
		t.Error("restore result wrong")
	}
}

func TestRestoreConflict(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("d/f", 5)
	id, _ := s.Move(context.Background(), item(p), []string{p})
	if err := os.WriteFile(p, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := s.Restore(context.Background(), id)
	wantErr(t, err, "original path exists: "+p)
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Error("overwritten")
	}
	if !exists(filepath.Join(w.State, "trash", id, "0-f")) {
		t.Error("entry touched")
	}
	// dangling symlink
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	w.Symlink(filepath.Join(w.Root, "nowhere"), p)
	_, err = s.Restore(context.Background(), id)
	wantErr(t, err, "original path exists: "+p)
	if !exists(filepath.Join(w.State, "trash", id, "0-f")) {
		t.Error("entry touched")
	}
}

func TestRestoreRollsBackPartial(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	a, b := w.WriteFile("a/one", 1), w.WriteFile("b/two", 1)
	id, err := s.Move(context.Background(), item(a, b), []string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	s.rename = func(o, nw string) error {
		if n.Add(1) == 2 {
			return errors.New("boom")
		}
		return os.Rename(o, nw)
	}
	_, err = s.Restore(context.Background(), id)
	wantErr(t, err, "boom")
	dir := filepath.Join(w.State, "trash", id)
	if !exists(filepath.Join(dir, "0-one")) || !exists(filepath.Join(dir, "1-two")) || exists(a) || exists(b) {
		t.Error("not rolled back")
	}
}

func TestRestoreRecreatesParents(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("deep/er/f", 5)
	id, _ := s.Move(context.Background(), item(p), []string{p})
	if err := os.RemoveAll(filepath.Join(w.Home, "deep")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !exists(p) {
		t.Error("not restored")
	}
}

func TestRestoreRefusesUnsafeOriginal(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("d/f", 5)
	id, _ := s.Move(context.Background(), item(p), []string{p})
	for _, bad := range []string{w.Home, "/", filepath.Join(w.Home, "Library", "CloudStorage", "Dropbox")} {
		editManifest(t, s, id, func(m *Manifest) { m.Paths[0].Original = bad })
		if _, err := s.Restore(context.Background(), id); err == nil {
			t.Errorf("restore to %s accepted", bad)
		}
		if !exists(filepath.Join(w.State, "trash", id, "0-f")) {
			t.Fatalf("entry touched for %s", bad)
		}
	}
	editManifest(t, s, id, func(m *Manifest) { m.Paths[0].Original = p; m.Paths[0].Stored = "../x" })
	if _, err := s.Restore(context.Background(), id); err == nil {
		t.Error("bad stored name accepted")
	}
	for _, bad := range []string{"20990101-000000-9", "../trash", "a/b", ".."} {
		_, err := s.Restore(context.Background(), bad)
		wantErr(t, err, "no such trash entry: "+bad)
	}
}

func TestRootsRejectsBadVolumes(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	if err := os.MkdirAll(filepath.Join(w.State, "trash"), 0o700); err != nil {
		t.Fatal(err)
	}
	vf := filepath.Join(w.State, "trash", "volumes.json")
	for _, body := range []string{"not json", `["relative"]`, `["/etc"]`} {
		if err := os.WriteFile(vf, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Roots(); err == nil {
			t.Errorf("Roots accepted %s", body)
		}
		if _, err := s.List(context.Background()); err == nil {
			t.Errorf("List accepted %s", body)
		}
		if _, err := s.Restore(context.Background(), "20260101-000000-1"); err == nil || strings.Contains(err.Error(), "no such trash entry") {
			t.Errorf("Restore err %v", err)
		}
		if _, _, err := s.Purge(context.Background(), []string{"20260101-000000-1"}); err == nil || strings.Contains(err.Error(), "no such trash entry") {
			t.Errorf("Purge err %v", err)
		}
		if _, _, err := s.PurgeOlderThan(context.Background(), 30); err == nil {
			t.Errorf("PurgeOlderThan accepted %s", body)
		}
	}
	if err := os.Remove(vf); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Roots(); err != nil || len(r) != 1 {
		t.Errorf("missing file: %v %v", r, err)
	}
}

// crashStore makes Move stop after the renames, before the final manifest rewrite.
func crashStore(s *Store) { s.beforeComplete = func() error { return errors.New("crash") } }

func TestMoveCrashAfterRenamesIsRecoverable(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	crashStore(s)
	a, b := w.WriteFile("a/one", 10), w.WriteFile("b/two", 10)
	id, err := s.Move(context.Background(), item(a, b), []string{a, b})
	wantErr(t, err, "crash")
	if exists(a) || exists(b) {
		t.Fatal("not moved")
	}
	infos, err := s.List(context.Background())
	if err != nil || len(infos) != 1 || infos[0].ID != id || !infos[0].Pending {
		t.Fatalf("list %+v %v", infos, err)
	}
	if _, err := s.Restore(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !exists(a) || !exists(b) || exists(filepath.Join(w.State, "trash", id)) {
		t.Error("not restored")
	}
}

func TestRestorePendingReportsMissing(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	crashStore(s)
	a, b := w.WriteFile("a/one", 10), w.WriteFile("b/two", 10)
	id, _ := s.Move(context.Background(), item(a, b), []string{a, b})
	if err := os.Remove(filepath.Join(w.State, "trash", id, "1-two")); err != nil {
		t.Fatal(err)
	}
	_, err := s.Restore(context.Background(), id)
	wantErr(t, err, "restored 1 of 2; missing: 1-two")
	if !exists(a) {
		t.Error("existing item not restored")
	}
}

func TestPurgePendingEntry(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	crashStore(s)
	a := w.WriteFile("a/one", 10)
	id, _ := s.Move(context.Background(), item(a), []string{a})
	n, _, err := s.Purge(context.Background(), []string{id})
	if err != nil || n != 1 || exists(filepath.Join(w.State, "trash", id)) {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestMoveManifestWriteFailureMovesNothing(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	s.writeManifest = func(string, Manifest) error { return errors.New("disk full") }
	a := w.WriteFile("a/one", 10)
	_, err := s.Move(context.Background(), item(a), []string{a})
	wantErr(t, err, "disk full")
	if !exists(a) {
		t.Fatal("moved")
	}
	ents, _ := os.ReadDir(filepath.Join(w.State, "trash"))
	if len(ents) != 0 {
		t.Errorf("leftover %v", ents)
	}
}

func TestMoveFinalManifestFailureRollsBack(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	n := 0
	s.writeManifest = func(dir string, m Manifest) error {
		n++
		if n == 2 {
			return errors.New("disk full")
		}
		return writeManifest(dir, m)
	}
	a := w.WriteFile("a/one", 10)
	_, err := s.Move(context.Background(), item(a), []string{a})
	wantErr(t, err, "disk full")
	ents, _ := os.ReadDir(filepath.Join(w.State, "trash"))
	if !exists(a) || len(ents) != 0 {
		t.Errorf("not rolled back: %v", ents)
	}
}

func TestRestoreNoClobberRace(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("d/f", 5)
	id, _ := s.Move(context.Background(), item(p), []string{p})
	s.afterCheck = func() { _ = os.WriteFile(p, []byte("late"), 0o644) }
	_, err := s.Restore(context.Background(), id)
	wantErr(t, err, "original path exists: "+p)
	if b, _ := os.ReadFile(p); string(b) != "late" {
		t.Errorf("target clobbered: %q", b)
	}
	if !exists(filepath.Join(w.State, "trash", id, "0-f")) {
		t.Error("entry item gone")
	}
}

func TestPurgeOlderThanRejectsBadDays(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("a/f", 10)
	id, _ := s.Move(context.Background(), item(p), []string{p})
	for _, d := range []int{0, -1} {
		_, _, err := s.PurgeOlderThan(context.Background(), d)
		wantErr(t, err, "older-than must be at least 1 day")
		_, _, err = s.PurgeExpired(context.Background(), d)
		wantErr(t, err, "older-than must be at least 1 day")
	}
	for _, d := range []int{1, 36500, math.MaxInt} {
		purged, _, err := s.PurgeOlderThan(context.Background(), d)
		if err != nil || len(purged) != 0 {
			t.Errorf("days %d: %v %v", d, purged, err)
		}
	}
	if !exists(filepath.Join(w.State, "trash", id)) {
		t.Error("entry purged")
	}
}

func TestMoveRefusesDevsweepState(t *testing.T) {
	w := testfs.NewWorld(t)
	state := filepath.Join(w.Home, "a", "st")
	s := NewStore(state, w.Home, "v")
	if err := os.MkdirAll(filepath.Join(state, "trash"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(w.Home, "a"), state, filepath.Join(state, "trash"), filepath.Join(state, "trash", "x")} {
		_, err := s.Move(context.Background(), item(p), []string{p})
		wantErr(t, err, "unsafe path: "+p+" (devsweep state)")
	}
	if !exists(filepath.Join(state, "trash")) {
		t.Error("state touched")
	}
}

func TestMoveRefusesUnsafeTrashRoot(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("d/f", 5)
	root := filepath.Join(w.State, "trash")
	w.Symlink(w.Canary, root)
	want := "cannot trash on this volume: " + root + " (unsafe trash directory)"
	_, err := s.Move(context.Background(), item(p), []string{p})
	wantErr(t, err, want)
	if _, err := s.List(context.Background()); err == nil || !strings.Contains(err.Error(), "unsafe trash directory") {
		t.Errorf("List err %v", err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = s.Move(context.Background(), item(p), []string{p})
	wantErr(t, err, want)
	if !exists(p) {
		t.Fatal("moved")
	}
}

func TestMoveRefusesSymlinkVolumeTrash(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	vol := fakeVolume(w, s)
	p := filepath.Join(vol, "data")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(vol, ".devsweep-trash")
	w.Symlink(w.Canary, root)
	_, err := s.Move(context.Background(), item(p), []string{p})
	wantErr(t, err, "cannot trash on this volume: "+root+" (unsafe trash directory)")
	if !exists(p) {
		t.Fatal("moved")
	}
}

func TestMoveSameSecondDistinctIDs(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s.now = func() time.Time { return fixed }
	seen := map[string]bool{}
	for i, rel := range []string{"a/f", "b/f", "c/f"} {
		p := w.WriteFile(rel, 1)
		id, err := s.Move(context.Background(), item(p), []string{p})
		if err != nil || seen[id] {
			t.Fatalf("%d: id %q err %v", i, id, err)
		}
		seen[id] = true
	}
}
