package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaultDirsXDG(t *testing.T) {
	d, err := DefaultDirs(env(map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "/x/c"}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Config != "/x/c/devsweep" || d.State != "/h/.local/state/devsweep" || d.Home != "/h" {
		t.Fatalf("%+v", d)
	}
}

func TestDefaultDirsFallbackAndStateXDG(t *testing.T) {
	d, err := DefaultDirs(env(map[string]string{"HOME": "/h", "XDG_STATE_HOME": "/s"}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Config != "/h/.config/devsweep" || d.State != "/s/devsweep" {
		t.Fatalf("%+v", d)
	}
}

func TestDefaultDirsNoHome(t *testing.T) {
	if _, err := DefaultDirs(env(nil)); err == nil {
		t.Fatal("expected error")
	}
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestExpand(t *testing.T) {
	e := env(map[string]string{"FOO": "z"})
	for in, want := range map[string]string{"~/a b/$FOO": "/h/a b/z", "${FOO}/q": "z/q", "/abs": "/abs", "~": "/h"} {
		if got, err := Expand(in, "/h", e); err != nil || got != want {
			t.Fatal(in, got, err)
		}
	}
}

func TestCheckTarget(t *testing.T) {
	home := t.TempDir() // unresolved on macOS: /var/... -> /private/var/...
	real, _ := filepath.EvalSymlinks(home)
	cloud := filepath.Join(home, "Library", "CloudStorage", "Dropbox")
	mustMkdir(t, cloud)
	mustMkdir(t, filepath.Join(home, ".cache", "x"))
	mustSymlink(t, cloud, filepath.Join(home, "to-cloud"))
	mustSymlink(t, filepath.Dir(real), filepath.Join(home, "up"))
	cases := map[string]string{
		"":                 "empty path",
		"rel/x":            "relative path",
		"/":                "filesystem root",
		home:               "home folder",
		real:               "home folder",
		filepath.Dir(home): "contains the home folder",
		filepath.Dir(real): "contains the home folder",
		filepath.Join(home, "Library", "CloudStorage"): "in cloud storage",
		cloud: "in cloud storage",
		filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs"): "in cloud storage",
		filepath.Join(home, "to-cloud"):                                           "in cloud storage",
		filepath.Join(home, "up"):                                                 "contains the home folder",
		filepath.Join(home, ".cache", "x"):                                        "",
		filepath.Join(home, "Library", "CloudStorageX"):                           "",
	}
	for p, want := range cases {
		err := CheckTarget(p, home)
		if (want == "") != (err == nil) || (err != nil && err.Error() != want) {
			t.Errorf("CheckTarget(%q) = %v, want %q", p, err, want)
		}
	}
}

func TestCheckTargetSymlinkedHome(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "var", "home", "u")
	mustMkdir(t, real)
	mustMkdir(t, filepath.Join(real, "Library", "CloudStorage", "x"))
	link := filepath.Join(base, "home")
	mustSymlink(t, filepath.Join(base, "var", "home"), link)
	home := filepath.Join(link, "u") // $HOME as a symlinked path
	for p, want := range map[string]string{
		real:               "home folder",
		filepath.Dir(real): "contains the home folder",
		link:               "contains the home folder",
		filepath.Join(real, "Library", "CloudStorage", "x"): "in cloud storage",
	} {
		if err := CheckTarget(p, home); err == nil || err.Error() != want {
			t.Errorf("CheckTarget(%q) = %v, want %q", p, err, want)
		}
	}
}

func TestExpandStrict(t *testing.T) {
	get := env(map[string]string{"A": "/a", "x": "BAD"})
	if got, err := Expand("$A/c", "/h", get); err != nil || got != "/a/c" {
		t.Fatal(got, err)
	}
	for _, p := range []string{"$NOPE/foo", "${NOPE}/foo"} {
		if _, err := Expand(p, "/h", get); err == nil || err.Error() != "unset variable $NOPE" {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if got, err := Expand("~/a", "/h$x", get); err != nil || got != "/h$x/a" {
		t.Fatalf("home must not be re-expanded: %q %v", got, err)
	}
}

func TestCheckTargetPartialResolution(t *testing.T) {
	home := t.TempDir()
	mustMkdir(t, filepath.Join(home, "Library", "CloudStorage", "X"))
	mustSymlink(t, filepath.Join(home, "Library", "CloudStorage", "X"), filepath.Join(home, "to-cloud"))
	for p, want := range map[string]string{
		filepath.Join(home, "to-cloud", "missing", "leaf"): "in cloud storage",
	} {
		if err := CheckTarget(p, home); err == nil || err.Error() != want {
			t.Errorf("CheckTarget(%q) = %v, want %q", p, err, want)
		}
	}
}

func TestCheckTargetInvalidHome(t *testing.T) {
	for _, home := range []string{"", "rel/home"} {
		if err := CheckTarget("/tmp/x", home); err == nil || err.Error() != "invalid home" {
			t.Errorf("home %q: %v", home, err)
		}
	}
}

func TestExpandMalformed(t *testing.T) {
	get := env(map[string]string{"HOME": "/h"})
	for _, p := range []string{"${}/tmp", "${HOME/tmp", "$/x", "/x$"} {
		if got, err := Expand(p, "/h", get); err == nil {
			t.Errorf("%q: want error, got %q", p, got)
		}
	}
}

func TestExpandEmptyValue(t *testing.T) {
	get := env(map[string]string{"E": ""})
	if _, err := Expand("$E/x", "/h", get); err == nil || err.Error() != "unset variable $E" {
		t.Fatal(err)
	}
}

func wantReason(t *testing.T, p, home, want string) {
	t.Helper()
	if err := CheckTarget(p, home); err == nil || err.Error() != want {
		t.Errorf("CheckTarget(%q) = %v, want %q", p, err, want)
	}
}

func TestCheckTargetDotDotHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "uhome")
	mustMkdir(t, home)
	wantReason(t, filepath.Join(home, "..", filepath.Base(home)), home, "home folder")
	wantReason(t, filepath.Join(home, "sub", "..", ".."), home, "contains the home folder")
}

func TestCheckTargetCaseInsensitive(t *testing.T) {
	home := t.TempDir()
	mustMkdir(t, filepath.Join(home, "Library", "CloudStorage", "x"))
	if _, err := os.Stat(filepath.Join(home, "library", "cloudstorage")); err != nil {
		t.Skip("filesystem is case-sensitive")
	}
	wantReason(t, filepath.Join(home, "library", "cloudstorage"), home, "in cloud storage")
	wantReason(t, filepath.Join(home, "library", "cloudstorage", "x"), home, "in cloud storage")
	wantReason(t, strings.ToUpper(home), home, "home folder")
}

func TestCheckTargetContainsCloud(t *testing.T) {
	home := t.TempDir()
	mustMkdir(t, filepath.Join(home, "Library", "CloudStorage", "x"))
	mustMkdir(t, filepath.Join(home, "Library", "Caches"))
	wantReason(t, filepath.Join(home, "Library"), home, "contains cloud storage")
	if err := CheckTarget(filepath.Join(home, "Library", "Caches"), home); err != nil {
		t.Errorf("Caches: %v", err)
	}
	// no cloud folder on disk: Library is fine.
	home2 := t.TempDir()
	mustMkdir(t, filepath.Join(home2, "Library"))
	if err := CheckTarget(filepath.Join(home2, "Library"), home2); err != nil {
		t.Errorf("Library without cloud: %v", err)
	}
}

func TestCheckTargetFirmlinkHome(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, filepath.Join(home, "Library", "CloudStorage", "x"))
	alt := "/System/Volumes/Data" + home
	a, err1 := os.Stat(alt)
	b, err2 := os.Stat(home)
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		t.Skip("firmlink path unavailable")
	}
	wantReason(t, alt, home, "home folder")
	wantReason(t, alt+"/Library", home, "contains cloud storage")
	wantReason(t, alt+"/Library/CloudStorage/x", home, "in cloud storage")
}

func TestCheckTargetFirmlinkParents(t *testing.T) {
	old := firmlinkRoot
	t.Cleanup(func() { firmlinkRoot = old })
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	firmlinkRoot = d
	home := filepath.Join(t.TempDir(), "users", "u")
	mustMkdir(t, d+home)
	mustMkdir(t, d+"/other")
	wantReason(t, d, home, "contains the home folder")
	wantReason(t, d+filepath.Dir(home), home, "contains the home folder")
	wantReason(t, d+home, home, "home folder")
	if err := CheckTarget(d+"/other", home); err != nil {
		t.Errorf("other: %v", err)
	}
}

func TestCheckTargetDanglingSymlink(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "h")
	mustMkdir(t, filepath.Join(home, "Library", "CloudStorage"))
	mustSymlink(t, filepath.Join(home, "Library", "CloudStorage", "missing"), filepath.Join(home, "gone-cloud"))
	wantReason(t, filepath.Join(home, "gone-cloud"), home, "in cloud storage")
	mustSymlink(t, filepath.Join(home, "Library", "CloudStorage", "x"), filepath.Join(home, "b"))
	mustSymlink(t, filepath.Join(home, "b"), filepath.Join(home, "a"))
	wantReason(t, filepath.Join(home, "a"), home, "in cloud storage")
	mustSymlink(t, filepath.Join(base, "missing"), filepath.Join(home, "outside"))
	if err := CheckTarget(filepath.Join(home, "outside"), home); err != nil {
		t.Errorf("outside: %v", err)
	}
	for i := 0; i < 50; i++ {
		mustSymlink(t, filepath.Join(home, "loop"+strconv.Itoa(i+1)), filepath.Join(home, "loop"+strconv.Itoa(i)))
	}
	mustSymlink(t, filepath.Join(home, "loop0"), filepath.Join(home, "loop50"))
	// Termination is all this checks: a symlink loop must not hang or panic.
	_ = CheckTarget(filepath.Join(home, "loop0"), home)
}

func TestUnder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	mustMkdir(t, filepath.Join(home, "a", "b"))
	mustMkdir(t, filepath.Join(home, "ab"))
	link := filepath.Join(base, "link")
	mustSymlink(t, home, link)
	cases := []struct {
		p, dir, rel string
		ok          bool
	}{
		{filepath.Join(home, "a", "b"), filepath.Join(home, "a"), "b", true},
		{filepath.Join(home, "a"), filepath.Join(home, "a"), ".", true},
		{filepath.Join(home, "ab"), filepath.Join(home, "a"), "", false},
		{filepath.Join(link, "a", "b"), filepath.Join(home, "a"), "b", true},
		{filepath.Join(home, "a", "new", "c"), filepath.Join(home, "a"), "new/c", true},
	}
	for _, c := range cases {
		rel, ok := Under(c.p, c.dir)
		if rel != c.rel || ok != c.ok {
			t.Errorf("Under(%q,%q) = %q,%v want %q,%v", c.p, c.dir, rel, ok, c.rel, c.ok)
		}
	}
}

func TestIgnored(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	mustMkdir(t, filepath.Join(home, ".cache", "x", "y"))
	mustMkdir(t, filepath.Join(home, ".cache", "xy"))
	link := filepath.Join(base, "link")
	mustSymlink(t, home, link)
	ign := []string{filepath.Join(home, ".cache", "x")}
	for _, p := range []string{
		filepath.Join(home, ".cache", "x"),
		filepath.Join(home, ".cache", "x", "y"),
		filepath.Join(link, ".cache", "x", "y"),
		filepath.Join(home, ".cache", "x", "new", "z"),
	} {
		if !Ignored(p, ign) {
			t.Errorf("Ignored(%q) = false", p)
		}
	}
	for _, p := range []string{filepath.Join(home, ".cache", "xy"), filepath.Join(home, ".cache")} {
		if Ignored(p, ign) {
			t.Errorf("Ignored(%q) = true", p)
		}
	}
}

func TestCheckTargetDanglingThroughSymlinkedParent(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "h")
	mustMkdir(t, filepath.Join(home, "Library", "CloudStorage"))
	mustMkdir(t, filepath.Join(home, "a", "b"))
	mustSymlink(t, filepath.Join(home, "a", "b"), filepath.Join(home, "link"))
	mustSymlink(t, "../../Library/CloudStorage/x", filepath.Join(home, "a", "b", "gone"))
	wantReason(t, filepath.Join(home, "link", "gone"), home, "in cloud storage")
}

func TestCheckTargetDanglingMidPath(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "h")
	mustMkdir(t, filepath.Join(home, "Library", "CloudStorage"))
	mustSymlink(t, filepath.Join(home, "Library", "CloudStorage", "y"), filepath.Join(home, "gone-dir"))
	wantReason(t, filepath.Join(home, "gone-dir", "child"), home, "in cloud storage")
}
