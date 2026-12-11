package clean

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/testfs"
)

func mk(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func wantErr(t *testing.T, err error, prefix string) {
	t.Helper()
	if err == nil || !strings.HasPrefix(err.Error(), prefix) {
		t.Fatalf("err = %v, want prefix %q", err, prefix)
	}
}

func TestCheckPathsOK(t *testing.T) {
	w := testfs.NewWorld(t)
	p := mk(t, filepath.Join(w.Home, "cache"))
	got, err := CheckPaths(audit.Item{Paths: []string{p}}, w.Home, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	want, _ := filepath.EvalSymlinks(p)
	if got[0].Resolved != want || got[0].Gone {
		t.Fatalf("got %+v, want resolved %s", got[0], want)
	}
	// unresolved spelling of home (macOS /var vs /private/var)
	got, err = CheckPaths(audit.Item{Paths: []string{p}}, w.Root+"/../"+filepath.Base(w.Root)+"/home", nil)
	if err != nil || got[0].Resolved != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestCheckPathsFinalSymlink(t *testing.T) {
	w := testfs.NewWorld(t)
	w.Symlink(w.Canary, filepath.Join(w.Home, "cache"))
	_, err := CheckPaths(audit.Item{Paths: []string{filepath.Join(w.Home, "cache")}}, w.Home, nil)
	wantErr(t, err, "is a symlink:")
}

func TestCheckPathsIntermediateSymlink(t *testing.T) {
	w := testfs.NewWorld(t)
	mk(t, filepath.Join(w.Home, "avd"))
	w.Symlink(w.Canary, filepath.Join(w.Home, "avd", "x"))
	it := audit.Item{Paths: []string{filepath.Join(w.Home, "avd", "x", "data")}, Scope: filepath.Join(w.Home, "avd")}
	_, err := CheckPaths(it, w.Home, nil)
	wantErr(t, err, "path goes through a symlink:")
}

func TestCheckPathsStaleSwappedMiddleDir(t *testing.T) {
	w := testfs.NewWorld(t)
	scope := mk(t, filepath.Join(w.Home, "Projects"))
	w.Symlink(w.Canary, filepath.Join(scope, "a"))
	it := audit.Item{Paths: []string{filepath.Join(scope, "a", "node_modules")}, Scope: scope}
	_, err := CheckPaths(it, w.Home, nil)
	wantErr(t, err, "path goes through a symlink:")
}

func TestCheckPathsRefusesDevsweepState(t *testing.T) {
	w := testfs.NewWorld(t)
	state := mk(t, filepath.Join(w.Home, ".local", "state", "devsweep"))
	trash := mk(t, filepath.Join(state, "trash"))
	prot := []string{state, trash}
	for _, p := range []string{
		state,
		filepath.Join(state, "log.jsonl"),
		trash,
		filepath.Join(w.Home, ".local", "state"),
		filepath.Join(w.Home, ".local"),
	} {
		_, err := CheckPaths(audit.Item{Paths: []string{p}}, w.Home, prot)
		wantErr(t, err, "unsafe path: ")
		if !strings.HasSuffix(err.Error(), "(devsweep state)") {
			t.Errorf("%s: err = %v", p, err)
		}
	}
}

func TestCheckPathsNowUnsafe(t *testing.T) {
	w := testfs.NewWorld(t)
	cloud := mk(t, filepath.Join(w.Home, "Library", "CloudStorage", "Drive"))
	for _, p := range []string{w.Home, filepath.Dir(w.Home), cloud} {
		_, err := CheckPaths(audit.Item{Paths: []string{p}}, w.Home, nil)
		wantErr(t, err, "unsafe path: ")
	}
}

func TestCheckPathsGone(t *testing.T) {
	w := testfs.NewWorld(t)
	got, err := CheckPaths(audit.Item{Paths: []string{filepath.Join(w.Home, "nope")}}, w.Home, nil)
	if err != nil || len(got) != 1 || !got[0].Gone {
		t.Fatalf("got %+v, %v", got, err)
	}
	// outside its scope: only the final component is checked
	other := mk(t, filepath.Join(w.Home, "other", "deep"))
	scope := mk(t, filepath.Join(w.Home, "scope"))
	got, err = CheckPaths(audit.Item{Paths: []string{other}, Scope: scope}, w.Home, nil)
	if err != nil || got[0].Gone {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestCheckPathsRebasesExclude(t *testing.T) {
	w := testfs.NewWorld(t)
	real := mk(t, filepath.Join(w.Root, "realhome"))
	link := filepath.Join(w.Root, "linkhome")
	w.Symlink(real, link)
	mk(t, filepath.Join(real, "cache", "keep"))
	it := audit.Item{
		Paths:   []string{filepath.Join(link, "cache")},
		Exclude: []string{filepath.Join(link, "cache", "keep")},
	}
	got, err := CheckPaths(it, link, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	res, _ := filepath.EvalSymlinks(filepath.Join(real, "cache"))
	if got[0].Resolved != res || !slices.Equal(got[0].Exclude, []string{filepath.Join(res, "keep")}) {
		t.Fatalf("got %+v", got[0])
	}
}

func TestCheckPathsMultiPathExclusion(t *testing.T) {
	w := testfs.NewWorld(t)
	a := mk(t, filepath.Join(w.Home, "a"))
	b := mk(t, filepath.Join(w.Home, "b"))
	mk(t, filepath.Join(b, "keep"))
	it := audit.Item{Paths: []string{a, b}, Exclude: []string{filepath.Join(b, "keep")}}
	got, err := CheckPaths(it, w.Home, nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	rb, _ := filepath.EvalSymlinks(b)
	if len(got[0].Exclude) != 0 || !slices.Equal(got[1].Exclude, []string{filepath.Join(rb, "keep")}) {
		t.Fatalf("got %+v", got)
	}
}

// An exclusion spelled through a symlink inside the item must also protect the
// real spelling: item ~/a, ~/a/link -> real, ignore ~/a/link/keep.
func TestCheckPathsExclusionThroughInnerSymlink(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("a/real/keep/f", 10)
	w.WriteFile("a/real/other", 10)
	w.Symlink("real", filepath.Join(w.Home, "a", "link"))
	a := filepath.Join(w.Home, "a")
	it := audit.Item{Paths: []string{a}, Exclude: []string{filepath.Join(a, "link", "keep")}}
	got, err := CheckPaths(it, w.Home, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := resolved(t, a)
	want := filepath.Join(r, "real", "keep")
	if !slices.Contains(got[0].Exclude, want) {
		t.Fatalf("exclude %v lacks %s", got[0].Exclude, want)
	}
	res := Remove(got[0], RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if !exists(filepath.Join(r, "real", "keep", "f")) {
		t.Fatalf("excluded data deleted: %+v", res)
	}
	if exists(filepath.Join(r, "real", "other")) {
		t.Fatalf("other data kept: %+v", res)
	}
}

// Backstop: even when only the symlink spelling reaches the walker, the entry
// with the same identity is kept.
func TestRemoveKeepsExclusionByIdentity(t *testing.T) {
	w := testfs.NewWorld(t)
	w.WriteFile("a/real/keep/f", 10)
	w.WriteFile("a/real/other", 10)
	w.Symlink("real", filepath.Join(w.Home, "a", "link"))
	r := resolved(t, filepath.Join(w.Home, "a"))
	c := Checked{Path: r, Resolved: r, Exclude: []string{filepath.Join(r, "link", "keep")}}
	res := Remove(c, RemoveOptions{Allow: []string{resolved(t, w.Home)}})
	if !exists(filepath.Join(r, "real", "keep", "f")) {
		t.Fatalf("excluded data deleted: %+v", res)
	}
	if exists(filepath.Join(r, "real", "other")) {
		t.Fatalf("other data kept: %+v", res)
	}
}
