package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

func fixture(t *testing.T) (Deps, string) {
	t.Helper()
	home := t.TempDir()
	for _, f := range []string{".cache/uv/a.bin", ".gradle/caches/b.bin"} {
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
	out, _, err := run(t, deps, "audit", "--category", "package-caches", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rep audit.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Items) == 0 {
		t.Fatalf("%v\n%s", err, out)
	}
	var sum int64
	for _, it := range rep.Items {
		if it.Category != "package-caches" {
			t.Errorf("unexpected %s", it.Category)
		}
		sum += it.Bytes
	}
	var tot int64
	for _, v := range rep.Totals {
		tot += v
	}
	if sum != tot {
		t.Errorf("totals %d != shown %d", tot, sum)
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
	if !strings.Contains(out, "skipped") || !strings.Contains(out, "bad.yaml") || !strings.Contains(out, "Full Disk Access: not required") {
		t.Errorf("%s", out)
	}
	_, errOut, err := run(t, deps, "audit")
	if err != nil || !strings.Contains(errOut, "warning: skipped invalid rule file") {
		t.Errorf("%v %q", err, errOut)
	}
}
