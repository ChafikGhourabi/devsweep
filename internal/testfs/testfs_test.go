package testfs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorldLayout(t *testing.T) {
	w := NewWorld(t)
	if os.Getenv("HOME") != w.Home {
		t.Errorf("HOME = %s", os.Getenv("HOME"))
	}
	p := w.WriteFile("a/b.txt", 10)
	w.Symlink(p, filepath.Join(w.Home, "link"))
	got := w.Tree(w.Home)
	want := []string{"a", filepath.Join("a", "b.txt"), "link"}
	if len(got) != len(want) {
		t.Fatalf("tree = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("tree = %v", got)
		}
	}
}

func TestWorldDetectsOutsideChange(t *testing.T) {
	// Mutate scratch trees, never the world's own canary (its cleanup would fail the test).
	// Created before the world so they already exist in the parent snapshot.
	scratch := t.TempDir()
	stray := t.TempDir()
	_ = os.MkdirAll(filepath.Join(scratch, "dir", "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(scratch, "canary.txt"), []byte("canary"), 0o644)
	_ = os.WriteFile(filepath.Join(scratch, "dir", "nested", "canary.txt"), []byte("n"), 0o644)
	strayMode := mustMode(t, stray)
	w := NewWorld(t)
	parent := filepath.Dir(w.Root)
	canary := snapshotTree(scratch)
	par := snapshotDir(parent, w.Root)

	detected := func() []string {
		return append(compare("p", par, snapshotDir(parent, w.Root), true), compare("c", canary, snapshotTree(scratch), false)...)
	}
	// changes under Root and added siblings are not reported
	w.WriteFile("x", 3)
	later := t.TempDir()
	if d := detected(); len(d) != 0 {
		t.Fatalf("tolerated change reported: %v", d)
	}
	_ = later

	f := filepath.Join(scratch, "canary.txt")
	steps := []struct {
		name string
		do   func()
		undo func()
	}{
		{"modify", func() { _ = os.WriteFile(f, []byte("CANARY"), 0o644) }, func() { _ = os.WriteFile(f, []byte("canary"), 0o644) }},
		{"mtime only", func() { _ = os.Chtimes(f, time.Now(), time.Unix(1, 0)) }, nil},
		{"delete", func() { _ = os.Remove(filepath.Join(scratch, "dir", "nested", "canary.txt")) }, nil},
		{"add", func() { _ = os.WriteFile(filepath.Join(scratch, "dir", "new"), nil, 0o644) }, nil},
		{"sibling chmod", func() { _ = os.Chmod(stray, 0o500) }, func() { _ = os.Chmod(stray, strayMode) }},
		{"sibling removed", func() { _ = os.Remove(stray) }, func() { _ = os.Mkdir(stray, strayMode) }},
	}
	for _, s := range steps {
		s.do()
		if d := detected(); len(d) == 0 {
			t.Errorf("%s not detected", s.name)
		}
		if s.undo != nil {
			s.undo()
		}
		// re-baseline for the next step
		canary, par = snapshotTree(scratch), snapshotDir(parent, w.Root)
	}
}

func TestWorldToleratesLaterTempDir(t *testing.T) {
	w := NewWorld(t)
	extra := t.TempDir()
	if err := os.WriteFile(filepath.Join(extra, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := w.check(); len(d) != 0 {
		t.Fatalf("later TempDir reported: %v", d)
	}
}

func TestSnapshotDirRemoval(t *testing.T) {
	w := NewWorld(t)
	parent := filepath.Dir(w.Root)
	stray := filepath.Join(parent, "testfs-stray2")
	if err := os.Mkdir(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	before := snapshotDir(parent, w.Root)
	_ = os.Remove(stray)
	if d := compare("p", before, snapshotDir(parent, w.Root), true); len(d) != 1 {
		t.Fatalf("removal diff = %v", d)
	}
}

func mustMode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}
