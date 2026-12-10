// Package testfs provides a temp-directory world for tests that delete or move
// files. It fails the test when anything outside its root changed.
//
// The guarantee is exactly this: the entries directly inside the temp root's
// parent directory (non-recursive) and a recursive canary tree outside the
// root are snapshotted and re-checked at cleanup. It does not watch the real
// $HOME; the engine's own code refuses paths outside home and trash roots.
package testfs

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// World is a fake home and state directory inside a temp root.
type World struct {
	Root, Home, State, Canary string
}

// NewWorld builds the world, points HOME and XDG_* at it and registers the
// outside-change check as a cleanup.
func NewWorld(t *testing.T) *World {
	t.Helper()
	root := t.TempDir()
	w := &World{
		Root:   root,
		Home:   filepath.Join(root, "home"),
		State:  filepath.Join(root, "state"),
		Canary: t.TempDir(),
	}
	for _, d := range []string{w.Home, w.State} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []struct{ rel, body string }{
		{"canary.txt", "canary"},
		{"dir/nested/canary.txt", "nested canary"},
	} {
		p := filepath.Join(w.Canary, f.rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", w.Home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(w.Root, "xdg-state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(w.Root, "xdg-config"))

	parent := filepath.Dir(root)
	beforeParent := snapshotDir(parent, root)
	beforeCanary := snapshotTree(w.Canary)
	t.Cleanup(func() {
		diff := compare("parent directory", beforeParent, snapshotDir(parent, root))
		diff = append(diff, compare("canary tree", beforeCanary, snapshotTree(w.Canary))...)
		if len(diff) > 0 {
			t.Errorf("testfs: changes outside the world root:\n  %s", strings.Join(diff, "\n  "))
		}
	})
	return w
}

// WriteFile writes size bytes under Home at rel and returns the path.
func (w *World) WriteFile(rel string, size int) string {
	p := filepath.Join(w.Home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		panic(err)
	}
	return p
}

// Symlink creates link pointing at target, creating link's parent.
func (w *World) Symlink(target, link string) {
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		panic(err)
	}
	if err := os.Symlink(target, link); err != nil {
		panic(err)
	}
}

// Tree returns the sorted relative listing of path, symlinks not followed.
func (w *World) Tree(path string) []string {
	var out []string
	_ = filepath.WalkDir(path, func(p string, _ fs.DirEntry, err error) error {
		if err != nil || p == path {
			return nil
		}
		rel, _ := filepath.Rel(path, p)
		out = append(out, rel)
		return nil
	})
	sort.Strings(out)
	return out
}

// snapshotDir records the names and modes of dir's direct entries, skipping skip.
func snapshotDir(dir, skip string) map[string]string {
	m := map[string]string{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		m["<error>"] = err.Error()
		return m
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if p == skip {
			continue
		}
		if fi, err := e.Info(); err == nil {
			m[e.Name()] = fi.Mode().String()
		} else {
			m[e.Name()] = "gone"
		}
	}
	return m
}

// snapshotTree records path, mode, size, mtime, link target and content hash.
func snapshotTree(root string) map[string]string {
	m := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, p)
		if err != nil {
			m[rel] = "error: " + err.Error()
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			m[rel] = "error: " + err.Error()
			return nil
		}
		desc := fmt.Sprintf("%v size=%d mtime=%d", fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			tgt, _ := os.Readlink(p)
			desc += " -> " + tgt
		case fi.Mode().IsRegular():
			if b, err := os.ReadFile(p); err == nil {
				sum := sha256.Sum256(b)
				desc += " sha=" + hex.EncodeToString(sum[:])
			} else {
				desc += " unreadable"
			}
		}
		m[rel] = desc
		return nil
	})
	return m
}

// compare reports every difference between two snapshots.
func compare(what string, before, after map[string]string) []string {
	var out []string
	for k, v := range before {
		av, ok := after[k]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s: removed %s", what, k))
		case av != v:
			out = append(out, fmt.Sprintf("%s: changed %s (%s -> %s)", what, k, v, av))
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			out = append(out, fmt.Sprintf("%s: added %s", what, k))
		}
	}
	sort.Strings(out)
	return out
}
