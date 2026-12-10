package trash

import (
	"context"
	"errors"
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
	if got := s.Roots(); len(got) != 2 || got[1] != root {
		t.Errorf("roots %v", got)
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
	if err := os.WriteFile(filepath.Join(w.State, "trash", "volumes.json"), []byte(`["`+v1+`","`+v2+`","relative","/etc"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := s.Roots()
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
