package trash

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/testfs"
)

func TestPurgeDeletesEntry(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	p := w.WriteFile("d/big", 1<<20)
	// a read-only directory inside the entry must still go
	ro := filepath.Join(w.Home, "d", "ro")
	if err := os.MkdirAll(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ro, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(w.Home, "d")
	id, err := s.Move(context.Background(), item(d), []string{d})
	if err != nil {
		t.Fatal(err)
	}
	_ = p
	root := s.trashRoot()
	free := uint64(1000)
	s.freeSpace = func(string) (uint64, error) {
		if !exists(filepath.Join(root, id)) {
			return free + 1<<20, nil
		}
		return free, nil
	}
	n, freed, err := s.Purge(context.Background(), []string{id})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || freed != 1<<20 || exists(filepath.Join(root, id)) {
		t.Errorf("n=%d freed=%d", n, freed)
	}
}

func TestPurgeIdentity(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	root := s.trashRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "20260101-000000-1")
	w.Symlink(w.Canary, link)
	n, _, err := s.Purge(context.Background(), []string{"20260101-000000-1"})
	if err == nil || n != 0 {
		t.Errorf("symlink: n=%d err=%v", n, err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Error("link removed")
	}
	bare := filepath.Join(root, "20260101-000000-2")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bare, "keep"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, _, err = s.Purge(context.Background(), []string{"20260101-000000-2"})
	if err == nil || n != 0 || !exists(filepath.Join(bare, "keep")) {
		t.Errorf("no manifest: n=%d err=%v", n, err)
	}
	for _, bad := range []string{"", ".", "..", "../trash", "trash"} {
		if n, _, err := s.Purge(context.Background(), []string{bad}); err == nil || n != 0 {
			t.Errorf("id %q accepted", bad)
		}
	}
	if !exists(root) {
		t.Error("root gone")
	}
}

func TestPurgeOlderThan(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	mk := func(rel string, age int) string {
		p := w.WriteFile(rel, 10)
		s.now = func() time.Time { return now.AddDate(0, 0, -age) }
		id, err := s.Move(context.Background(), item(p), []string{p})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old, recent := mk("a/f", 31), mk("b/f", 29)
	s.now = func() time.Time { return now }
	purged, _, err := s.PurgeOlderThan(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(purged) != 1 || purged[0] != old {
		t.Fatalf("purged %v want [%s]", purged, old)
	}
	if exists(filepath.Join(s.trashRoot(), old)) || !exists(filepath.Join(s.trashRoot(), recent)) {
		t.Error("wrong entry removed")
	}
	purged, _, err = s.PurgeExpired(context.Background(), 30)
	if err != nil || len(purged) != 0 {
		t.Errorf("second pass %v %v", purged, err)
	}
}

func TestPurgeNeverTouchesOutside(t *testing.T) {
	w := testfs.NewWorld(t) // its cleanup fails the test if the canary tree changed
	s := newStore(w)
	p := w.WriteFile("d/f", 5)
	w.Symlink(w.Canary, filepath.Join(w.Home, "d", "link"))
	id, err := s.Move(context.Background(), item(filepath.Dir(p)), []string{filepath.Dir(p)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Purge(context.Background(), []string{id}); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(s.trashRoot(), id)) {
		t.Error("entry remains")
	}
}

func TestExpiredListsWithoutPurging(t *testing.T) {
	w := testfs.NewWorld(t)
	s := newStore(w)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	p := w.WriteFile("a/f", 10)
	s.now = func() time.Time { return now.AddDate(0, 0, -31) }
	id, err := s.Move(context.Background(), item(p), []string{p})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	ids, err := s.Expired(30)
	if err != nil || len(ids) != 1 || ids[0] != id || !exists(filepath.Join(s.trashRoot(), id)) {
		t.Errorf("%v %v", ids, err)
	}
	if ids, _ := s.Expired(60); len(ids) != 0 {
		t.Errorf("%v", ids)
	}
}
