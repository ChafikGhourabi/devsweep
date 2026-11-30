package rules

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"gopkg.in/yaml.v3"
)

func valid() Rule {
	return Rule{ID: "uv-cache", Name: "uv", Category: "python", Risk: Safe, Paths: []PathSpec{{Path: "~/.cache/uv"}}}
}

func TestPathSpecYAML(t *testing.T) {
	var ps []PathSpec
	src := "- ~/.cache/uv\n- {path: /a, command: [uv, cache, dir], os: [darwin]}\n"
	if err := yaml.Unmarshal([]byte(src), &ps); err != nil {
		t.Fatal(err)
	}
	want := []PathSpec{{Path: "~/.cache/uv"}, {Path: "/a", Command: []string{"uv", "cache", "dir"}, OS: []string{"darwin"}}}
	if !reflect.DeepEqual(ps, want) {
		t.Fatalf("got %+v", ps)
	}
}

func TestValidate(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Rule){
		"bad id":       func(r *Rule) { r.ID = "UV cache" },
		"bad risk":     func(r *Rule) { r.Risk = "maybe" },
		"bad platform": func(r *Rule) { r.Platforms = []string{"windows"} },
		"no paths":     func(r *Rule) { r.Paths = nil },
		"empty spec":   func(r *Rule) { r.Paths = []PathSpec{{}} },
	}
	for name, mut := range cases {
		r := valid()
		mut(&r)
		if r.Validate() == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestAppliesTo(t *testing.T) {
	r := valid()
	if !r.AppliesTo("linux") {
		t.Error("empty platforms = all")
	}
	r.Platforms = []string{"darwin"}
	if r.AppliesTo("linux") || !r.AppliesTo("darwin") {
		t.Error("platform filter wrong")
	}
}

func TestMergeOverrides(t *testing.T) {
	b := valid()
	b.Source = "builtin"
	u := valid()
	u.Name = "mine"
	u.Source = "/x/uv.yaml"
	other := Rule{ID: "a", Category: "a"}
	got := Merge([]Rule{b, other}, []Rule{u})
	if len(got) != 2 || got[0].ID != "a" || got[1].Name != "mine" || got[1].Source != "/x/uv.yaml" {
		t.Fatalf("got %+v", got)
	}
}

func TestLoadDirWarnings(t *testing.T) {
	if rs, w, err := LoadDir(filepath.Join(t.TempDir(), "nope")); rs != nil || w != nil || err != nil {
		t.Fatal("missing dir should be nil,nil,nil")
	}
	dir := t.TempDir()
	good := "id: a-b\nname: A\ncategory: c\nrisk: safe\npaths: [/tmp/x]\n"
	bad := "- id: bad\n  name: B\n  category: c\n  risk: maybe\n  paths: [/tmp/y]\n"
	if err := os.WriteFile(filepath.Join(dir, "good.yaml"), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.yml"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skip.txt"), []byte("junk: ["), 0o644); err != nil {
		t.Fatal(err)
	}
	rs, ws, err := LoadDir(dir)
	if err != nil || len(rs) != 1 || len(ws) != 1 {
		t.Fatalf("got %v %v %v", rs, ws, err)
	}
	if ws[0].File != filepath.Join(dir, "bad.yml") || rs[0].Source != filepath.Join(dir, "good.yaml") {
		t.Fatalf("got %+v %+v", ws, rs)
	}
}

func env(string) string { return "" }

func TestResolveCommandPath(t *testing.T) {
	d := t.TempDir()
	f := &execx.FakeRunner{Out: map[string][]byte{"uv cache dir": []byte(d + "\n")}}
	r := Rule{Paths: []PathSpec{{Command: []string{"uv", "cache", "dir"}, Path: "~/nope"}}}
	got := Resolve(context.Background(), r, f, "darwin", t.TempDir(), env)
	if !reflect.DeepEqual(got, []string{d}) {
		t.Fatalf("got %v", got)
	}
}

func TestResolveCommandFailureFallsBack(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".cache/uv"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := Rule{Paths: []PathSpec{{Command: []string{"uv", "cache", "dir"}, Path: "~/.cache/uv"}}}
	want := []string{filepath.Join(home, ".cache/uv")}
	for name, f := range map[string]*execx.FakeRunner{
		"error":   {Err: map[string]error{"uv cache dir": errors.New("boom")}},
		"garbage": {Out: map[string][]byte{"uv cache dir": []byte("Writing error result bundle to /var/x\n")}},
		"missing": {Missing: map[string]bool{"uv": true}},
	} {
		if got := Resolve(context.Background(), r, f, "darwin", home, env); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestResolveSpacesAndMissing(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "Library/Application Support/X"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude/projects/-a-observer-sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := Rule{Paths: []PathSpec{
		{Path: "~/Library/Application Support/X"},
		{Path: "~/Library/Application Support/X"},
		{Path: "~/missing"},
		{Path: "~/.claude/projects/*observer-sessions"},
	}}
	got := Resolve(context.Background(), r, &execx.FakeRunner{}, "darwin", home, env)
	want := []string{filepath.Join(home, "Library/Application Support/X"), filepath.Join(home, ".claude/projects/-a-observer-sessions")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestResolveOSFilter(t *testing.T) {
	home := t.TempDir()
	r := Rule{Paths: []PathSpec{{Path: home, OS: []string{"linux"}}}}
	if got := Resolve(context.Background(), r, &execx.FakeRunner{}, "darwin", home, env); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got := Resolve(context.Background(), r, &execx.FakeRunner{}, "linux", home, env); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}
