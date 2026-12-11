package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

func fixture(t *testing.T) (Deps, string) {
	t.Helper()
	home := t.TempDir()
	for _, f := range []string{".cache/uv/a.bin", ".gradle/caches/b.bin", ".claude-mem/c.bin"} {
		p := filepath.Join(home, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, 1<<20), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := &audit.Env{Home: home, GOOS: runtime.GOOS, Getenv: func(string) string { return "" },
		Runner: &execx.FakeRunner{Missing: map[string]bool{}}, Now: time.Now()}
	dirs := &paths.Dirs{Home: home, Config: filepath.Join(home, "cfg"), State: filepath.Join(home, "state")}
	return Deps{Env: env, Dirs: dirs}, home
}

func run(t *testing.T, deps Deps, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := NewRootCmdWith(&out, deps)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errb.String(), err
}

func TestAuditText(t *testing.T) {
	deps, _ := fixture(t)
	out, _, err := run(t, deps, "audit")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"package-caches", "uv cache", "uv cache prune", "safe ~"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestAuditJSON(t *testing.T) {
	deps, _ := fixture(t)
	out, _, err := run(t, deps, "audit", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rep audit.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Items) < 1 {
		t.Fatalf("%v %d\n%s", err, len(rep.Items), out)
	}
}

func TestAuditCategoryFilter(t *testing.T) {
	deps, _ := fixture(t)
	all, _, _ := run(t, deps, "audit", "--json")
	var full audit.Report
	if err := json.Unmarshal([]byte(all), &full); err != nil {
		t.Fatal(err)
	}
	cats := map[string]bool{}
	for _, it := range full.Items {
		cats[it.Category] = true
	}
	if len(cats) < 2 {
		t.Fatalf("fixture needs 2 categories: %v", cats)
	}
	out, _, err := run(t, deps, "audit", "--category", "package-caches", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rep audit.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Items) == 0 || len(rep.Items) >= len(full.Items) {
		t.Fatalf("%v %d/%d", err, len(rep.Items), len(full.Items))
	}
	var sum, tot int64
	for _, it := range rep.Items {
		if it.Category != "package-caches" {
			t.Errorf("unexpected %s", it.Category)
		}
		sum += it.Bytes
	}
	for _, v := range rep.Totals {
		tot += v
	}
	if sum != tot {
		t.Errorf("totals %d != shown %d", tot, sum)
	}
	for _, sk := range rep.Skipped {
		if sk.Category != "package-caches" {
			t.Errorf("skip not filtered: %+v", sk)
		}
	}
	txt, _, _ := run(t, deps, "audit", "--category", "nope")
	if !strings.Contains(txt, "safe ~0 B · review ~0 B · backup ~0 B") || strings.Contains(txt, "uv cache") {
		t.Errorf("%s", txt)
	}
	js, _, _ := run(t, deps, "audit", "--category", "nope", "--json")
	var none audit.Report
	if err := json.Unmarshal([]byte(js), &none); err != nil || len(none.Items) != 0 {
		t.Errorf("%v %+v", err, none.Items)
	}
}

func TestAuditFooterFull(t *testing.T) {
	deps, _ := fixture(t)
	out, _, _ := run(t, deps, "audit")
	re := regexp.MustCompile(`safe ~[^ ]+ [kMG]?B · review ~[^ ]+ [kMG]?B · backup ~[^ ]+ [kMG]?B \(backup items move to trash; they free space only when purged\)`)
	if !re.MatchString(out) {
		t.Errorf("%s", out)
	}
}

type stubBusy struct{}

func (stubBusy) Check(context.Context, rules.BusySpec) (bool, string) { return true, "stub busy" }

func TestAuditBusyHow(t *testing.T) {
	deps, _ := fixture(t)
	deps.Env.Busy = stubBusy{}
	out, _, _ := run(t, deps, "audit")
	if !strings.Contains(out, "in use: stub busy") {
		t.Errorf("%s", out)
	}
}

func TestRulesListAll(t *testing.T) {
	deps, _ := fixture(t)
	other := "linux"
	if runtime.GOOS == "linux" {
		other = "darwin"
	}
	deps.Rules = []rules.Rule{
		{ID: "here", Name: "here", Category: "c", Risk: rules.Safe},
		{ID: "elsewhere", Name: "e", Category: "c", Risk: rules.Safe, Platforms: []string{other}},
	}
	def, _, _ := run(t, deps, "rules", "list")
	all, _, _ := run(t, deps, "rules", "list", "--all")
	if strings.Contains(def, "elsewhere") || !strings.Contains(def, "here") || !strings.Contains(all, "elsewhere") {
		t.Errorf("default:\n%s\nall:\n%s", def, all)
	}
}

func TestInspectCategory(t *testing.T) {
	deps, _ := fixture(t)
	out, _, err := run(t, deps, "inspect", "package-caches")
	if err != nil || !strings.Contains(out, "uv cache") || strings.Contains(out, "claude-mem") {
		t.Errorf("%v\n%s", err, out)
	}
}

func skipFixture(t *testing.T) Deps {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	deps, home := fixture(t)
	locked := filepath.Join(home, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if err := os.MkdirAll(filepath.Join(home, "ign"), 0o755); err != nil {
		t.Fatal(err)
	}
	deps.Env.Ignore = []string{filepath.Join(home, "ign")}
	deps.Rules = []rules.Rule{
		{ID: "locked-rule", Name: "Locked", Category: "c", Risk: rules.Review, Notes: "why locked",
			EachChild: true, Paths: []rules.PathSpec{{Path: "~/locked"}}},
		{ID: "ign-rule", Name: "Ign", Category: "c", Risk: rules.Safe, Paths: []rules.PathSpec{{Path: "~/ign"}}},
		{ID: "gone-a", Name: "A", Category: "c", Risk: rules.Safe, Paths: []rules.PathSpec{{Path: "~/nope-a"}}},
		{ID: "gone-b", Name: "B", Category: "c", Risk: rules.Safe, Paths: []rules.PathSpec{{Path: "~/nope-b"}}},
	}
	return deps
}

func TestAuditSkippedLines(t *testing.T) {
	deps := skipFixture(t)
	out, _, err := run(t, deps, "audit")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"not readable: locked-rule ", "ignored: ign-rule", "2 rules not applicable here (tool or folder not found)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Index(out, "backup items move") > strings.Index(out, "not readable:") {
		t.Errorf("skips must follow footer:\n%s", out)
	}
}

func TestInspectSkippedRule(t *testing.T) {
	deps := skipFixture(t)
	out, _, err := run(t, deps, "inspect", "locked-rule")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"locked-rule: not readable", "Locked", "review", "why locked"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestInspectByID(t *testing.T) {
	deps, home := fixture(t)
	out, _, err := run(t, deps, "inspect", "uv-cache")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, filepath.Join(home, ".cache", "uv")) || !strings.Contains(out, "builtin") {
		t.Errorf("%s", out)
	}
}

func TestInspectUnknownExit1(t *testing.T) {
	deps, _ := fixture(t)
	_, _, err := run(t, deps, "inspect", "nope")
	if err == nil || err.Error() != `no rule, item or category "nope"; see devsweep rules list` {
		t.Fatalf("%v", err)
	}
}

func TestRulesList(t *testing.T) {
	deps, _ := fixture(t)
	out, _, err := run(t, deps, "rules", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "uv-cache") || !strings.Contains(out, "builtin") {
		t.Errorf("%s", out)
	}
}

func TestDoctorInvalidUserRule(t *testing.T) {
	deps, _ := fixture(t)
	rd := filepath.Join(deps.Dirs.Config, "rules")
	if err := os.MkdirAll(rd, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := "id: x\nname: X\ncategory: c\nrisk: maybe\npaths: [\"~/x\"]\n"
	if err := os.WriteFile(filepath.Join(rd, "bad.yaml"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, deps, "doctor")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "warning: ") || !strings.Contains(out, "bad.yaml") || !strings.Contains(out, "Full Disk Access: not required") {
		t.Errorf("%s", out)
	}
	_, errOut, err := run(t, deps, "audit")
	if err != nil || !strings.Contains(errOut, "warning: ") {
		t.Errorf("%v %q", err, errOut)
	}
}

func TestInspectEmptyRule(t *testing.T) {
	deps, home := fixture(t)
	if err := os.RemoveAll(filepath.Join(home, ".gradle", "caches", "b.bin")); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, deps, "inspect", "gradle-caches")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gradle-caches", "risk:", "paths:", ".gradle/caches", "gradle-caches: empty"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	aud, _, err := run(t, deps, "audit")
	if err != nil || !strings.Contains(aud, "empty: gradle-caches") {
		t.Errorf("%v\n%s", err, aud)
	}
	if strings.Contains(aud, "rules not applicable here") && strings.Contains(aud, "empty: gradle-caches") {
		// empty must not be counted as not applicable
		if regexp.MustCompile(`\b1 rules not applicable`).MatchString(aud) {
			t.Errorf("empty counted as not found:\n%s", aud)
		}
	}
}

func TestJSONContractSnakeCase(t *testing.T) {
	deps, _ := fixture(t)
	deps.Rules = []rules.Rule{{ID: "e", Name: "E", Category: "c", Risk: rules.Safe, Paths: []rules.PathSpec{{Path: "~/.cache/uv"}}}}
	out, _, err := run(t, deps, "audit", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Items) != 1 {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, k := range []string{"paths", "clean", "unreadable", "exclude", "targets"} {
		v, ok := rep.Items[0][k].([]any)
		if !ok || (k != "paths" && len(v) != 0) {
			t.Errorf("%s should be an array, got %#v", k, rep.Items[0][k])
		}
	}
	if sc, ok := rep.Items[0]["scope"].(string); !ok || sc != "" {
		t.Errorf("scope should be an empty string, got %#v", rep.Items[0]["scope"])
	}
}

type fakeProvider struct {
	info  audit.ProviderInfo
	cands []audit.Candidate
	err   error
}

func (f fakeProvider) Info() audit.ProviderInfo { return f.info }
func (f fakeProvider) Collect(context.Context, audit.Env) ([]audit.Candidate, error) {
	return f.cands, f.err
}

func TestRulesListShowsProviders(t *testing.T) {
	deps, _ := fixture(t)
	deps.Providers = []audit.Provider{fakeProvider{info: audit.ProviderInfo{ID: "fake-prov", Name: "Fake", Category: "apple"}}}
	out, _, err := run(t, deps, "rules", "list")
	if err != nil {
		t.Fatal(err)
	}
	var row string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "fake-prov") {
			row = l
		}
	}
	if row == "" || !strings.Contains(row, "provider") || !strings.Contains(row, "mixed") {
		t.Errorf("missing provider row in:\n%s", out)
	}
}

func TestInspectProviderSkipped(t *testing.T) {
	deps, _ := fixture(t)
	deps.Providers = []audit.Provider{fakeProvider{
		info: audit.ProviderInfo{ID: "fake-prov", Name: "Fake", Category: "docker", Notes: "Some notes"},
		err:  audit.ErrNotRunning,
	}}
	out, _, err := run(t, deps, "inspect", "fake-prov")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Fake (fake-prov)", "category: docker", "source:   provider", "notes:    Some notes", "fake-prov: not running"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestDoctorListsProviders(t *testing.T) {
	deps, _ := fixture(t)
	deps.Env.Runner = &execx.FakeRunner{Missing: map[string]bool{"zzgit": true}}
	deps.Providers = []audit.Provider{
		fakeProvider{info: audit.ProviderInfo{ID: "fake-a", Name: "A", Category: "x", Tools: []string{"zzxcrun", "zzgit"}}},
		fakeProvider{info: audit.ProviderInfo{ID: "fake-b", Name: "B", Category: "x"}},
	}
	out, _, err := run(t, deps, "doctor")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"providers:", "  fake-a  tools: zzxcrun ✓, zzgit ✗", "  fake-b  tools: none", "zzxcrun"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestIgnoreUnsetVariableIsError(t *testing.T) {
	deps, _ := fixture(t)
	if err := os.MkdirAll(deps.Dirs.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "ignore:\n  - \"$NOPE/x\"\n"
	if err := os.WriteFile(filepath.Join(deps.Dirs.Config, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(t, deps, "audit")
	want := `config: ignore entry "$NOPE/x": unset variable $NOPE`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestCLINilProviderIgnored(t *testing.T) {
	deps, _ := fixture(t)
	deps.Providers = []audit.Provider{nil, fakeProvider{
		info: audit.ProviderInfo{ID: "fake-prov", Name: "Fake", Category: "x"},
		err:  audit.ErrNotRunning,
	}}
	for _, args := range [][]string{{"rules", "list"}, {"inspect", "fake-prov"}, {"doctor"}} {
		if _, _, err := run(t, deps, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestCleanHow(t *testing.T) {
	cases := []struct {
		name string
		it   audit.Item
		want string
	}{
		{"command", audit.Item{Risk: rules.Safe, Clean: []string{"uv", "cache", "prune"}}, "uv cache prune"},
		{"backup with paths", audit.Item{Risk: rules.Backup, Paths: []string{"/x"}}, "move to trash"},
		{"backup without paths", audit.Item{Risk: rules.Backup}, "export to trash"},
		{"review with paths", audit.Item{Risk: rules.Review, Paths: []string{"/x"}}, "delete"},
	}
	for _, c := range cases {
		if got := cleanHow(c.it); got != c.want {
			t.Errorf("%s: cleanHow = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestInspectShowsSkipsWithItems(t *testing.T) {
	deps, home := fixture(t)
	for _, f := range []string{"kids/old/a.bin", "kids/new/b.bin"} {
		p := filepath.Join(home, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, 1<<20), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().AddDate(0, 0, -100)
	if err := os.Chtimes(filepath.Join(home, "kids/old/a.bin"), past, past); err != nil {
		t.Fatal(err)
	}
	deps.Rules = []rules.Rule{{ID: "kids", Name: "Kids", Category: "c", Risk: rules.Safe,
		EachChild: true, MinAgeDays: 30, Paths: []rules.PathSpec{{Path: "~/kids"}}}}
	for _, arg := range []string{"kids", "c", "kids/old"} {
		out, _, err := run(t, deps, "inspect", arg)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "kids/old") || !strings.Contains(out, "kids: newer than 30 days") {
			t.Errorf("inspect %s: want the kept item and the skip reason:\n%s", arg, out)
		}
	}
}

func TestIgnoreExpandedMustBeAbsolute(t *testing.T) {
	deps, _ := fixture(t)
	deps.Env.Getenv = func(k string) string {
		if k == "X" {
			return "rel"
		}
		return ""
	}
	if err := os.MkdirAll(deps.Dirs.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "ignore:\n  - \"$X/p\"\n"
	if err := os.WriteFile(filepath.Join(deps.Dirs.Config, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(t, deps, "audit")
	want := `config: ignore entry "$X/p": must be an absolute path`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestAuditPrintsConfigWarnings(t *testing.T) {
	deps, _ := fixture(t)
	if err := os.MkdirAll(deps.Dirs.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "project_roots: [\"$DEVSWEEP_UNSET_TEST_VAR/x\"]\n"
	if err := os.WriteFile(filepath.Join(deps.Dirs.Config, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errs, err := run(t, deps, "audit")
	if err != nil || !strings.Contains(errs, "warning: project_roots entry") {
		t.Errorf("%v %q", err, errs)
	}
}
