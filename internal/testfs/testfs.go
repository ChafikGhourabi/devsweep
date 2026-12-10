// Package testfs provides a temp-directory world for tests that delete or move
// files.
//
// What World guards: at cleanup it fails the test if the recursive canary tree
// (a sibling temp tree outside the root) changed in any way, or if an entry
// that already existed directly inside the temp root's parent directory at
// NewWorld time was removed or modified (mode; for non-directories also size,
// mtime and link target). Entries added later (for example another
// t.TempDir()) are tolerated, as are changes under Root.
//
// What it does not guard: the real /tmp, the real $HOME or anything else
// outside those snapshots. The real guard is the engine's own refusal of paths
// outside Env.Home and the trash roots.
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

	t            testing.TB
	parent       string
	beforeParent map[string]string
	beforeCanary map[string]string
}

// check re-snapshots and returns every difference found outside the root.
func (w *World) check() []string {
	diff := compare("parent directory", w.beforeParent, snapshotDir(w.parent, w.Root), true)
	return append(diff, compare("canary tree", w.beforeCanary, snapshotTree(w.Canary), false)...)
}

// NewWorld builds the world, points HOME and XDG_* at it and registers the
// outside-change check as a cleanup. See the package doc for what it guards.
func NewWorld(t *testing.T) *World {
	t.Helper()
	root := t.TempDir()
	w := &World{
		Root:   root,
		Home:   filepath.Join(root, "home"),
		State:  filepath.Join(root, "state"),
		Canary: t.TempDir(),
		t:      t,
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

	w.parent = filepath.Dir(root)
	w.beforeParent = snapshotDir(w.parent, root)
	w.beforeCanary = snapshotTree(w.Canary)
	t.Cleanup(func() {
		if diff := w.check(); len(diff) > 0 {
			t.Errorf("testfs: changes outside the world root:\n  %s", strings.Join(diff, "\n  "))
		}
	})
	return w
}

// WriteFile writes size bytes under Home at rel and returns the path.
func (w *World) WriteFile(rel string, size int) string {
	p := filepath.Join(w.Home, rel)
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		w.t.Fatal(err)
	}
	return p
}

// Symlink creates link pointing at target, creating link's parent.
func (w *World) Symlink(target, link string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		w.t.Fatal(err)
	}
}

// Tree returns the sorted relative listing of path, symlinks not followed.
func (w *World) Tree(path string) []string {
	w.t.Helper()
	var out []string
	err := filepath.WalkDir(path, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == path {
			return nil
		}
		rel, _ := filepath.Rel(path, p)
		out = append(out, rel)
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// snapshotDir records dir's direct entries (mode; size, mtime and link target for
// non-directories), skipping skip.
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
		if fi, err := os.Lstat(p); err == nil {
			desc := fi.Mode().String()
			// Directory size and mtime change whenever a test writes inside it.
			if !fi.IsDir() {
				desc += fmt.Sprintf(" size=%d mtime=%d", fi.Size(), fi.ModTime().UnixNano())
			}
			if fi.Mode()&fs.ModeSymlink != 0 {
				tgt, _ := os.Readlink(p)
				desc += " -> " + tgt
			}
			m[e.Name()] = desc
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
func compare(what string, before, after map[string]string, ignoreAdded bool) []string {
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
		if _, ok := before[k]; !ok && !ignoreAdded {
			out = append(out, fmt.Sprintf("%s: added %s", what, k))
		}
	}
	sort.Strings(out)
	return out
}
