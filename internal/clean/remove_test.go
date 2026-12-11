package clean

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/size"
	"github.com/ChafikGhourabi/devsweep/internal/testfs"
)

func resolved(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestRemoveRefusesOutsideAllowed(t *testing.T) {
	w := testfs.NewWorld(t)
	victim := filepath.Join(w.Canary, "dir")
	for _, allow := range [][]string{{w.Home}, nil} {
		r := Remove(Checked{Path: victim, Resolved: victim}, RemoveOptions{Allow: allow})
		if r.Err == nil || r.Removed != 0 {
			t.Fatalf("allow %v: %+v", allow, r)
		}
	}
	// the allowed root itself is refused too
	if r := Remove(Checked{Resolved: w.Home}, RemoveOptions{Allow: []string{w.Home}}); r.Err == nil {
		t.Fatal("removed the allow root")
	}
}

func TestRemoveWholeTree(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("c/a/f1", 10)
	w.WriteFile("c/f2", 10)
	sib := w.WriteFile("sib/f", 10)
	p := resolved(t, filepath.Join(w.Home, "c"))
	r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if r.Err != nil || r.Removed != 4 || r.Kept != 0 {
		t.Fatalf("%+v", r)
	}
	if exists(p) || !exists(sib) {
		t.Fatal("wrong tree state")
	}
}

func TestRemoveKeepsExcludedAndAncestors(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("c/a/b/keep/f", 10)
	w.WriteFile("c/a/b/gone", 10)
	w.WriteFile("c/a/other", 10)
	w.WriteFile("c/top", 10)
	p := resolved(t, filepath.Join(w.Home, "c"))
	c := Checked{Path: p, Resolved: p, Exclude: []string{filepath.Join(p, "a", "b", "keep")}}
	r := Remove(c, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if r.Err != nil || r.Kept < 1 {
		t.Fatalf("%+v", r)
	}
	got := w.Tree(p)
	want := []string{"a", "a/b", "a/b/keep", "a/b/keep/f"}
	if !slices.Equal(got, want) {
		t.Fatalf("tree = %v, want %v", got, want)
	}
}

func TestRemoveDoesNotFollowSymlinks(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("c/f", 1)
	w.Symlink(w.Canary, filepath.Join(w.Home, "c", "lnk"))
	p := resolved(t, filepath.Join(w.Home, "c"))
	r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if r.Err != nil || exists(p) {
		t.Fatalf("%+v", r)
	}
	if !exists(filepath.Join(w.Canary, "canary.txt")) {
		t.Fatal("canary lost")
	}
}

func TestRemoveStopsAtMountPoint(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("c/m/f", 1)
	w.WriteFile("c/n/f", 1)
	p := resolved(t, filepath.Join(w.Home, "c"))
	dev := func(fi fs.FileInfo) (uint64, bool) {
		d, ok := size.Device(fi)
		if ok && fi.Name() == "m" {
			d++
		}
		return d, ok
	}
	r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Device: dev, Allow: []string{resolved(t, w.Home)}})
	if r.Err != nil || r.Kept < 1 {
		t.Fatalf("%+v", r)
	}
	if got := w.Tree(p); !slices.Equal(got, []string{"m", "m/f"}) {
		t.Fatalf("tree = %v", got)
	}
}

func TestRemoveReadOnlyDirs(t *testing.T) {
	w := testfs.NewWorld(t)
	f := w.WriteFile("c/mod/sub/f", 5)
	for _, d := range []string{filepath.Join(w.Home, "c", "mod", "sub"), filepath.Join(w.Home, "c", "mod")} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, d := range []string{filepath.Join(w.Home, "c", "mod"), filepath.Dir(f)} {
			_ = os.Chmod(d, 0o700)
		}
	})
	p := resolved(t, filepath.Join(w.Home, "c"))
	r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if r.Err != nil || exists(p) {
		t.Fatalf("%+v", r)
	}
}

func TestRemovePartialError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	w := testfs.NewWorld(t)
	w.WriteFile("c/a", 1)
	w.WriteFile("c/b/f", 1)
	p := resolved(t, filepath.Join(w.Home, "c"))
	home := resolved(t, w.Home)
	// The tree root cannot be unlinked from a read-only parent (never chmodded).
	if err := os.Chmod(home, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
	r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Allow: []string{home}})
	if r.Err == nil || r.Kept != 1 || r.Removed != 3 {
		t.Fatalf("%+v", r)
	}
	if got := w.Tree(p); len(got) != 0 {
		t.Fatalf("tree = %v", got)
	}
}

func rootless(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
}

func TestRemoveSwapMidWalk(t *testing.T) {
	for _, name := range []string{"symlink", "otherdir"} {
		t.Run(name, func(t *testing.T) {
			w := testfs.NewWorld(t)
			w.WriteFile("c/sub/f", 1)
			w.WriteFile("c/z", 1)
			p := resolved(t, filepath.Join(w.Home, "c"))
			sub := filepath.Join(p, "sub")
			beforeDescend = func(path string) {
				if path != sub {
					return
				}
				if err := os.Rename(sub, sub+"-aside"); err != nil {
					t.Error(err)
				}
				if name == "symlink" {
					w.Symlink(filepath.Join(w.Canary, "dir"), sub)
				} else {
					w.WriteFile("c/sub/new", 1)
				}
			}
			t.Cleanup(func() { beforeDescend = nil })
			r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
			if r.Err == nil || !strings.Contains(r.Err.Error(), "changed during removal") || r.Kept < 1 {
				t.Fatalf("%+v", r)
			}
			if !exists(filepath.Join(w.Canary, "dir", "nested", "canary.txt")) {
				t.Fatal("canary lost")
			}
			if name == "otherdir" && !exists(filepath.Join(sub, "new")) {
				t.Fatal("descended into swapped dir")
			}
		})
	}
}

func TestRemoveRestoresKeptReadOnlyDir(t *testing.T) {
	rootless(t)
	w := testfs.NewWorld(t)
	w.WriteFile("c/ro/keep", 1)
	w.WriteFile("c/ro/drop", 1)
	ro := filepath.Join(w.Home, "c", "ro")
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	p := resolved(t, filepath.Join(w.Home, "c"))
	c := Checked{Path: p, Resolved: p, Exclude: []string{filepath.Join(p, "ro", "keep")}}
	r := Remove(c, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if r.Err != nil {
		t.Fatalf("%+v", r)
	}
	fi, err := os.Stat(ro)
	if err != nil || fi.Mode().Perm() != 0o555 {
		t.Fatalf("mode = %v, %v", fi, err)
	}
	if !exists(filepath.Join(ro, "keep")) || exists(filepath.Join(ro, "drop")) {
		t.Fatalf("tree = %v", w.Tree(p))
	}
}

func TestRemoveMidTreeError(t *testing.T) {
	rootless(t)
	w := testfs.NewWorld(t)
	w.WriteFile("c/a", 1)
	w.WriteFile("c/mid/f", 1)
	w.WriteFile("c/z/f", 1)
	p := resolved(t, filepath.Join(w.Home, "c"))
	mid := filepath.Join(p, "mid")
	// mid is swapped for a different directory just before it is opened
	beforeDescend = func(path string) {
		if path == mid {
			_ = os.Rename(mid, mid+"-aside")
			_ = os.Mkdir(mid, 0o755)
		}
	}
	t.Cleanup(func() { beforeDescend = nil })
	r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if r.Err == nil || r.Kept < 1 {
		t.Fatalf("%+v", r)
	}
	if exists(filepath.Join(p, "a")) || exists(filepath.Join(p, "z")) {
		t.Fatalf("siblings kept: %v", w.Tree(p))
	}
}

func TestRemoveDeviceFailsClosed(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("c/f", 1)
	p := resolved(t, filepath.Join(w.Home, "c"))
	allow := []string{resolved(t, w.Home)}
	unreadable := func(fs.FileInfo) (uint64, bool) { return 0, false }
	r := Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Device: unreadable, Allow: allow})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "could not check device: "+p) || r.Kept != 1 || !exists(p) {
		t.Fatalf("%+v", r)
	}
	mount := func(fi fs.FileInfo) (uint64, bool) {
		d, ok := size.Device(fi)
		if fi.Name() == "c" {
			d++
		}
		return d, ok
	}
	r = Remove(Checked{Path: p, Resolved: p}, RemoveOptions{Device: mount, Allow: allow})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "is a mount point: "+p) || r.Kept != 1 || !exists(filepath.Join(p, "f")) {
		t.Fatalf("%+v", r)
	}
}
