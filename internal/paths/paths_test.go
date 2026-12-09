package paths

import (
	"os"
	"path/filepath"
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
