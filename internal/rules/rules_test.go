package rules

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func resolvedPaths(rs []Resolved, _ []string) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Path)
	}
	return out
}

func TestResolveCommandPath(t *testing.T) {
	d := t.TempDir()
	f := &execx.FakeRunner{Out: map[string][]byte{"uv cache dir": []byte(d + "\n")}}
	r := Rule{Paths: []PathSpec{{Command: []string{"uv", "cache", "dir"}, Path: "~/nope"}}}
	got, _ := Resolve(context.Background(), r, f, "darwin", t.TempDir(), env)
	if !reflect.DeepEqual(resolvedPaths(got, nil), []string{d}) {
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
		if got, _ := Resolve(context.Background(), r, f, "darwin", home, env); !reflect.DeepEqual(resolvedPaths(got, nil), want) {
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
	got, _ := Resolve(context.Background(), r, &execx.FakeRunner{}, "darwin", home, env)
	want := []string{filepath.Join(home, "Library/Application Support/X"), filepath.Join(home, ".claude/projects/-a-observer-sessions")}
	if !reflect.DeepEqual(resolvedPaths(got, nil), want) {
		t.Fatalf("got %v", got)
	}
}

func TestResolveOSFilter(t *testing.T) {
	home := t.TempDir()
	sub := filepath.Join(home, "x")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	r := Rule{Paths: []PathSpec{{Path: sub, OS: []string{"linux"}}}}
	if got, _ := Resolve(context.Background(), r, &execx.FakeRunner{}, "darwin", home, env); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got, _ := Resolve(context.Background(), r, &execx.FakeRunner{}, "linux", home, env); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestResolveRejectsUnsafe(t *testing.T) {
	home := t.TempDir()
	f := &execx.FakeRunner{Out: map[string][]byte{"tool dir": []byte("/\n")}}
	r := Rule{Paths: []PathSpec{{Path: "~"}, {Command: []string{"tool", "dir"}}}}
	got, reasons := Resolve(context.Background(), r, f, "darwin", home, env)
	if len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	want := []string{"unsafe path: " + home + " (home folder)", "unsafe path: / (filesystem root)"}
	if !reflect.DeepEqual(reasons, want) {
		t.Fatalf("reasons %q", reasons)
	}
}

func TestResolveUnsetVariable(t *testing.T) {
	r := Rule{Paths: []PathSpec{{Path: "$NOPE/cache"}}}
	got, reasons := Resolve(context.Background(), r, &execx.FakeRunner{}, "darwin", t.TempDir(), env)
	if len(got) != 0 || !reflect.DeepEqual(reasons, []string{"unset variable $NOPE"}) {
		t.Fatalf("got %v %q", got, reasons)
	}
}

func TestResolveKeys(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := Rule{Paths: []PathSpec{{Path: "~/a", Key: "one"}, {Path: "~/b", Key: "two"}}}
	got, _ := Resolve(context.Background(), r, &execx.FakeRunner{}, "darwin", home, env)
	want := []Resolved{{Path: filepath.Join(home, "a"), Key: "one"}, {Path: filepath.Join(home, "b"), Key: "two"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestValidateEachChild(t *testing.T) {
	const need = "each_child rule with several paths needs a unique key on every path"
	mk := func(specs ...PathSpec) Rule {
		r := valid()
		r.EachChild, r.Paths = true, specs
		return r
	}
	cases := []struct {
		name string
		r    Rule
		want string // empty = valid
	}{
		{"no keys", mk(PathSpec{Path: "~/a"}, PathSpec{Path: "~/b"}), need},
		{"keys", mk(PathSpec{Path: "~/a", Key: "ios"}, PathSpec{Path: "~/b", Key: "watchos"}), ""},
		{"duplicate", mk(PathSpec{Path: "~/a", Key: "a"}, PathSpec{Path: "~/b", Key: "a"}), need},
		{"bad key", mk(PathSpec{Path: "~/a", Key: "Bad Key"}, PathSpec{Path: "~/b", Key: "b"}), need},
		{"wildcard", mk(PathSpec{Path: "~/x/*"}), "each_child paths cannot use wildcards"},
		{"single path no key", mk(PathSpec{Path: "~/a"}), ""},
		{"os split no keys", mk(PathSpec{Path: "~/a", OS: []string{"darwin"}}, PathSpec{Path: "~/b", OS: []string{"linux"}}), need},
	}
	for _, c := range cases {
		err := c.r.Validate()
		if c.want == "" && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: got %v want %q", c.name, err, c.want)
		}
	}
}

func TestParseUnknownFields(t *testing.T) {
	data := []byte(`- id: a
  name: A
  category: c
  risk: safe
  each_childs: true
  paths: [/tmp/x]
- id: b
  name: B
  category: c
  risk: safe
  paths: ["/tmp/y", {path: /tmp/z, os_typo: [linux]}]
- id: c
  name: C
  category: c
  risk: safe
  paths: [/tmp/w]
  clean: {commnd: [x]}
  busy: {process: [x]}
- id: d
  name: D
  category: c
  risk: safe
  paths: [/tmp/v]
`)
	rs, bad, err := parse(data)
	if err != nil || len(rs) != 1 || rs[0].ID != "d" {
		t.Fatalf("rs=%v err=%v", rs, err)
	}
	want := []string{
		`rule "a": unknown field "each_childs" (line 5)`,
		`rule "b": unknown field "os_typo" (line 11)`,
		`rule "c": unknown field "commnd" (line 17)`,
	}
	if len(bad) != 3 {
		t.Fatalf("bad=%v", bad)
	}
	for i, w := range want {
		if bad[i].Error() != w {
			t.Errorf("bad[%d] = %q, want %q", i, bad[i], w)
		}
	}
}

func TestParseSingleMappingUnknownField(t *testing.T) {
	rs, bad, err := parse([]byte("id: a\nname: A\ntypo: 1\n"))
	if err != nil || len(rs) != 0 || len(bad) != 1 {
		t.Fatalf("rs=%v bad=%v err=%v", rs, bad, err)
	}
}

func TestParseRuleWithoutID(t *testing.T) {
	data := []byte("- id: a\n  name: A\n  category: c\n  risk: safe\n  paths: [/tmp/x]\n- name: B\n  typo: 1\n")
	rs, bad, err := parse(data)
	if err != nil || len(rs) != 1 || len(bad) != 1 {
		t.Fatalf("rs=%v bad=%v err=%v", rs, bad, err)
	}
	if !strings.HasPrefix(bad[0].Error(), "rule #2: unknown field") {
		t.Errorf("bad[0] = %q", bad[0])
	}
}

func TestParseFileLevelErrors(t *testing.T) {
	if _, _, err := parse([]byte("junk: [")); err == nil {
		t.Error("syntax error should be file-level")
	}
	if _, _, err := parse([]byte("just a string")); err == nil {
		t.Error("scalar top level should be file-level")
	}
}

func TestLoadDirDuplicateIDs(t *testing.T) {
	dir := t.TempDir()
	r := "id: dup\nname: D\ncategory: c\nrisk: safe\npaths: [/tmp/x]\n"
	for _, n := range []string{"a.yaml", "b.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(r), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rs, ws, err := LoadDir(dir)
	if err != nil || len(rs) != 1 || len(ws) != 1 {
		t.Fatalf("rs=%v ws=%v err=%v", rs, ws, err)
	}
	if filepath.Base(rs[0].Source) != "b.yaml" || filepath.Base(ws[0].File) != "a.yaml" {
		t.Fatalf("rs=%+v ws=%+v", rs, ws)
	}
	if want := `rule "dup": replaced by duplicate in ` + filepath.Join(dir, "b.yaml"); ws[0].Err != want {
		t.Errorf("Err = %q, want %q", ws[0].Err, want)
	}
}

func TestLoadDirDuplicateIDsSameFile(t *testing.T) {
	dir := t.TempDir()
	r := "- id: dup\n  name: First\n  category: c\n  risk: safe\n  paths: [/tmp/x]\n- id: dup\n  name: Second\n  category: c\n  risk: safe\n  paths: [/tmp/y]\n"
	if err := os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(r), 0o644); err != nil {
		t.Fatal(err)
	}
	rs, ws, err := LoadDir(dir)
	if err != nil || len(rs) != 1 || len(ws) != 1 {
		t.Fatalf("rs=%v ws=%v err=%v", rs, ws, err)
	}
	if rs[0].Name != "Second" || filepath.Base(ws[0].File) != "a.yaml" {
		t.Fatalf("rs=%+v ws=%+v", rs, ws)
	}
}

func TestParseAliasUnknownField(t *testing.T) {
	data := []byte(`- id: a
  name: A
  category: c
  risk: safe
  paths: [/tmp/x]
  clean: &c {command: [true], bogus: 1}
- id: b
  name: B
  category: c
  risk: safe
  paths: [/tmp/y]
  clean: *c
- id: d
  name: D
  category: c
  risk: safe
  paths: &p [{path: /tmp/z, bogus2: 1}]
- id: e
  name: E
  category: c
  risk: safe
  paths: *p
`)
	rs, bad, err := parse(data)
	if err != nil || len(rs) != 0 {
		t.Fatalf("rs=%v err=%v", rs, err)
	}
	want := []string{
		`rule "a": unknown field "bogus" (line 6)`,
		`rule "b": unknown field "bogus" (line 6)`,
		`rule "d": unknown field "bogus2" (line 17)`,
		`rule "e": unknown field "bogus2" (line 17)`,
	}
	if len(bad) != len(want) {
		t.Fatalf("bad=%v", bad)
	}
	for i, w := range want {
		if bad[i].Error() != w {
			t.Errorf("bad[%d] = %q, want %q", i, bad[i], w)
		}
	}
}

func TestLoadDirKeepsValidSiblings(t *testing.T) {
	dir := t.TempDir()
	data := "- id: ok\n  name: OK\n  category: c\n  risk: safe\n  paths: [/tmp/x]\n- id: typo\n  name: T\n  category: c\n  risk: safe\n  paths: [/tmp/y]\n  each_childs: true\n"
	if err := os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	rs, ws, err := LoadDir(dir)
	if err != nil || len(rs) != 1 || rs[0].ID != "ok" || len(ws) != 1 {
		t.Fatalf("rs=%v ws=%v err=%v", rs, ws, err)
	}
}

func TestValidateAgeAndPathErrors(t *testing.T) {
	cases := map[string]struct {
		mut  func(*Rule)
		want string
	}{
		"negative age":      {func(r *Rule) { r.EachChild, r.MinAgeDays = true, -1 }, "min_age_days must not be negative"},
		"age without child": {func(r *Rule) { r.MinAgeDays = 30 }, "min_age_days needs each_child"},
		"relative path":     {func(r *Rule) { r.Paths = []PathSpec{{Path: "cache/x"}} }, "path must be absolute or start with ~: cache/x"},
		"tilde user":        {func(r *Rule) { r.Paths = []PathSpec{{Path: "~bob/x"}} }, "path must be absolute or start with ~: ~bob/x"},
	}
	for name, tc := range cases {
		r := valid()
		tc.mut(&r)
		if err := r.Validate(); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	for _, p := range []string{"~", "~/a", "/abs", "$HOME/x", "${XDG_CACHE_HOME}/x"} {
		r := valid()
		r.Paths = []PathSpec{{Path: p}}
		if err := r.Validate(); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	r := valid()
	r.EachChild, r.MinAgeDays = true, 30
	if err := r.Validate(); err != nil {
		t.Errorf("valid each_child age: %v", err)
	}
}

func TestValidateBackupWithCleanRejected(t *testing.T) {
	r := valid()
	r.Risk = Backup
	r.Clean = CleanSpec{Command: []string{"x"}}
	if err := r.Validate(); err == nil || err.Error() != "backup rules cannot have a clean command" {
		t.Fatalf("got %v", err)
	}
	r.Clean = CleanSpec{}
	if err := r.Validate(); err != nil {
		t.Fatalf("backup without command: %v", err)
	}
	r = valid()
	r.Clean = CleanSpec{Command: []string{"x"}}
	if err := r.Validate(); err != nil {
		t.Fatalf("safe with command: %v", err)
	}
}

func TestRuleFileSecondDocumentRejected(t *testing.T) {
	rule := func(id string) string {
		return "id: " + id + "\nname: N\ncategory: c\nrisk: safe\npaths: [/tmp/x]\n"
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(rule("one")+"---\n"+rule("two")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.yaml"), []byte(rule("three")+"---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rs, ws, err := LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || filepath.Base(ws[0].File) != "a.yaml" || ws[0].Err != "only one YAML document is allowed" {
		t.Fatalf("ws=%+v", ws)
	}
	if len(rs) != 1 || rs[0].ID != "three" {
		t.Fatalf("rs=%+v", rs)
	}
}

func TestResolveDedupesByIdentity(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "real", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "real"), filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	r := Rule{ID: "dup", Name: "d", Category: "c", Risk: Safe, Paths: []PathSpec{{Path: "~/real/x"}, {Path: "~/link/x"}}}
	env := func(string) string { return "" }
	got, _ := Resolve(context.Background(), r, &execx.FakeRunner{}, "darwin", home, env)
	if len(got) != 1 || filepath.Base(got[0].Path) != "x" {
		t.Fatalf("got %+v", got)
	}
}
