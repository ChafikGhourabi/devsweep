package paths

import "testing"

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

func TestExpand(t *testing.T) {
	e := env(map[string]string{"FOO": "z"})
	if got := Expand("~/a b/$FOO", "/h", e); got != "/h/a b/z" {
		t.Fatal(got)
	}
	if got := Expand("${FOO}/q", "/h", e); got != "z/q" {
		t.Fatal(got)
	}
	if got := Expand("/abs", "/h", e); got != "/abs" {
		t.Fatal(got)
	}
}
