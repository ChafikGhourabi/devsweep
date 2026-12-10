package clean

import (
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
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
	if u, err := user.Current(); err == nil && u.Uid == "0" {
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
