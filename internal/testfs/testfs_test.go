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
	// Mutate a scratch tree, never the world's own canary (its cleanup would fail the test).
	// Created before the world so it already exists in the parent snapshot.
	scratch := t.TempDir()
	w := NewWorld(t)
	parent := filepath.Dir(w.Root)
	_ = os.MkdirAll(filepath.Join(scratch, "dir", "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(scratch, "canary.txt"), []byte("canary"), 0o644)
	_ = os.WriteFile(filepath.Join(scratch, "dir", "nested", "canary.txt"), []byte("n"), 0o644)
	canary := snapshotTree(scratch)
	par := snapshotDir(parent, w.Root)

	clean := func() []string {
		return append(compare("p", par, snapshotDir(parent, w.Root)), compare("c", canary, snapshotTree(scratch))...)
	}
	// changes under Root are not reported
	w.WriteFile("x", 3)
	if d := clean(); len(d) != 0 {
		t.Fatalf("inside change reported: %v", d)
	}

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
		{"parent add", func() { _ = os.Mkdir(filepath.Join(parent, "testfs-stray"), 0o755) }, func() { _ = os.Remove(filepath.Join(parent, "testfs-stray")) }},
	}
	for _, s := range steps {
		s.do()
		if d := clean(); len(d) == 0 {
			t.Errorf("%s not detected", s.name)
		}
		if s.undo != nil {
			s.undo()
		}
		// re-baseline for the next step
		canary, par = snapshotTree(scratch), snapshotDir(parent, w.Root)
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
	if d := compare("p", before, snapshotDir(parent, w.Root)); len(d) != 1 {
		t.Fatalf("removal diff = %v", d)
	}
}
