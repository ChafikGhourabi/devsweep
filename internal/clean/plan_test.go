package clean

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

type fakeProv struct {
	id    string
	cands []audit.Candidate
}

func (f fakeProv) Info() audit.ProviderInfo { return audit.ProviderInfo{ID: f.id, Name: f.id} }
func (f fakeProv) Collect(context.Context, audit.Env) ([]audit.Candidate, error) {
	return f.cands, nil
}

func engine(t *testing.T, provs ...audit.Provider) (*Engine, *execx.FakeRunner) {
	t.Helper()
	home := t.TempDir()
	run := &execx.FakeRunner{}
	return &Engine{
		Env:    audit.Env{Home: home, GOOS: "linux", Runner: run, Getenv: func(string) string { return "" }, Providers: provs},
		Runner: run,
	}, run
}

func reported(suffix string, risk rules.Risk, bytes int64, clean ...string) audit.Candidate {
	return audit.Candidate{Suffix: suffix, Name: suffix, Risk: risk, Bytes: bytes, Clean: clean}
}

func ids(p Plan) []string {
	var out []string
	for _, pl := range p.Items {
		out = append(out, pl.Item.ID)
	}
	return out
}

func TestPlanDefaultLevelSafeOnly(t *testing.T) {
	prov := fakeProv{id: "p", cands: []audit.Candidate{
		reported("safe", rules.Safe, 10, "a"),
		reported("rev", rules.Review, 20, "b"),
		reported("bak", rules.Backup, 30),
	}}
	for _, lvl := range []rules.Risk{"", rules.Safe, rules.Review} {
		e, _ := engine(t, prov)
		p, err := e.Plan(context.Background(), Options{Level: lvl})
		if err != nil {
			t.Fatal(err)
		}
		if lvl != rules.Review && (len(p.Items) != 1 || p.Items[0].Item.ID != "p/safe") {
			t.Fatalf("level %q items = %v", lvl, ids(p))
		}
		if len(p.Excluded) != 1 || p.Excluded[0].Item.ID != "p/bak" || p.Excluded[0].Reason != "not named" || p.Excluded[0].Named {
			t.Fatalf("level %q excluded = %+v", lvl, p.Excluded)
		}
		if p.BackupNotNamed != 1 {
			t.Fatalf("BackupNotNamed = %d", p.BackupNotNamed)
		}
	}
}

func TestPlanLevelReview(t *testing.T) {
	e, _ := engine(t, fakeProv{id: "p", cands: []audit.Candidate{
		reported("safe", rules.Safe, 10, "a"), reported("rev", rules.Review, 20, "b"),
	}})
	p, err := e.Plan(context.Background(), Options{Level: rules.Review})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(p); len(got) != 2 {
		t.Fatalf("items = %v", got)
	}
}

func TestPlanNamedIgnoresLevelAndNamedBackupSelected(t *testing.T) {
	e, _ := engine(t)
	dir := filepath.Join(e.Env.Home, "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	e.Env.Providers = []audit.Provider{
		fakeProv{id: "p", cands: []audit.Candidate{
			reported("review-id", rules.Review, 20, "b"),
			{Suffix: "bak", Name: "bak", Risk: rules.Backup, Paths: []string{dir}},
		}},
		fakeProv{id: "docker", cands: []audit.Candidate{
			{Suffix: "vol", Name: "vol", Risk: rules.Backup, Bytes: 50, Targets: []string{"v1"}},
		}},
	}
	for _, tc := range []struct {
		id   string
		want Action
	}{{"p/review-id", ActionCommand}, {"p/bak", ActionTrash}, {"p", ""}, {"docker/vol", ActionExport}, {"docker", ActionExport}} {
		p, err := e.Plan(context.Background(), Options{IDs: []string{tc.id}})
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" {
			if len(p.Items) != 2 {
				t.Fatalf("rule p items = %v", ids(p))
			}
			continue
		}
		if len(p.Items) != 1 || p.Items[0].Action != tc.want {
			t.Fatalf("%s: items = %+v", tc.id, p.Items)
		}
		if p.BackupNotNamed != 0 || len(p.Excluded) != 0 {
			t.Fatalf("%s: BackupNotNamed=%d excluded=%+v", tc.id, p.BackupNotNamed, p.Excluded)
		}
	}
}

func TestPlanExclusionReasons(t *testing.T) {
	e, _ := engine(t)
	locked := filepath.Join(e.Env.Home, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(locked, "sub"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(locked, "sub"), 0o755) })
	e.Env.Providers = []audit.Provider{fakeProv{id: "p", cands: []audit.Candidate{
		{Suffix: "busy", Name: "busy", Risk: rules.Safe, Bytes: 5, Clean: []string{"x"}, Busy: true, BusyReason: "gradle running"},
		{Suffix: "unr", Name: "unr", Risk: rules.Safe, Paths: []string{locked}},
		reported("bakvol", rules.Backup, 7),
	}}}
	check := func(opt Options, want map[string]string, named bool) {
		t.Helper()
		p, err := e.Plan(context.Background(), opt)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, x := range p.Excluded {
			got[x.Item.ID] = x.Reason
			if x.Named != named && x.Reason != "not named" {
				t.Fatalf("%s Named = %v", x.Item.ID, x.Named)
			}
		}
		for id, r := range want {
			if got[id] != r {
				t.Fatalf("%s reason = %q, want %q (all %v)", id, got[id], r, got)
			}
		}
	}
	want := map[string]string{"p/busy": "in use: gradle running", "p/unr": "has unreadable folders"}
	check(Options{}, want, false)
	check(Options{IDs: []string{"p/busy", "p/unr"}}, want, true)
	check(Options{IDs: []string{"p/bakvol"}}, map[string]string{"p/bakvol": "nothing to clean"}, true)

	// Unnamed non-backup items outside the level do not appear.
	e.Env.Providers = []audit.Provider{fakeProv{id: "p", cands: []audit.Candidate{
		{Suffix: "rev", Name: "rev", Risk: rules.Review, Bytes: 5, Clean: []string{"x"}, Busy: true, BusyReason: "r"},
	}}}
	if p, _ := e.Plan(context.Background(), Options{}); len(p.Excluded) != 0 || len(p.Items) != 0 {
		t.Fatalf("plan = %+v", p)
	}
}

func TestNotRunnable(t *testing.T) {
	cases := []struct {
		it   audit.Item
		want string
	}{
		{audit.Item{Risk: rules.Safe}, "nothing to clean"},
		{audit.Item{Risk: rules.Backup, Clean: []string{"x"}, Paths: []string{"/p"}}, "invalid: backup with a clean command"},
		{audit.Item{Risk: rules.Backup, RuleID: "other", Targets: []string{"v"}}, "nothing to clean"},
		{audit.Item{Risk: rules.Backup, RuleID: "docker", Targets: []string{"a", "b"}}, "nothing to clean"},
		{audit.Item{Risk: rules.Safe, Paths: []string{"/p"}}, ""},
		{audit.Item{Risk: rules.Safe, Clean: []string{"x"}, Paths: []string{"/p"}}, ""},
		{audit.Item{Risk: rules.Safe, Clean: []string{"x"}, Paths: []string{"/p"}, Exclude: []string{"/p/k"}}, "contains excluded paths"},
		{audit.Item{Risk: rules.Safe, Paths: []string{"/p"}, Exclude: []string{"/p/k"}}, ""},
	}
	for _, c := range cases {
		if got := notRunnable(c.it); got != c.want {
			t.Errorf("%+v: %q, want %q", c.it, got, c.want)
		}
	}
}

func TestPlanActions(t *testing.T) {
	e, _ := engine(t)
	dir := filepath.Join(e.Env.Home, "d")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	e.Env.Providers = []audit.Provider{
		fakeProv{id: "p", cands: []audit.Candidate{
			{Suffix: "cmd", Name: "cmd", Risk: rules.Safe, Bytes: 1, Clean: []string{"tool", "rm"}},
			{Suffix: "cmdn", Name: "cmdn", Risk: rules.Safe, Bytes: 1, Clean: []string{"tool", "rm"}, Targets: []string{"a", "b"}},
			{Suffix: "del", Name: "del", Risk: rules.Safe, Paths: []string{dir}},
		}},
		fakeProv{id: "q", cands: []audit.Candidate{{Suffix: "bak", Name: "bak", Risk: rules.Backup, Paths: []string{dir}}}},
		fakeProv{id: "docker", cands: []audit.Candidate{{Suffix: "v", Name: "v", Risk: rules.Backup, Bytes: 9, Targets: []string{"v"}}}},
	}
	p, err := e.Plan(context.Background(), Options{IDs: []string{"p", "docker"}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, pl := range p.Items {
		got[pl.Item.ID] = [2]string{string(pl.Action), pl.How}
	}
	want := map[string][2]string{
		"p/cmd": {"command", "tool rm"}, "p/cmdn": {"command", "tool rm (2)"}, "p/del": {"delete", "delete"},
		"docker/v": {"export", "export to trash"},
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s = %v, want %v", id, got[id], w)
		}
	}
	if h := How(audit.Item{Risk: rules.Backup, Paths: []string{"/x"}}); h != "move to trash" {
		t.Errorf("How = %q", h)
	}
}

func TestPlanUnknownID(t *testing.T) {
	e, run := engine(t, fakeProv{id: "p", cands: []audit.Candidate{reported("a", rules.Safe, 1, "x")}},
		fakeProv{id: "empty"})
	_, err := e.Plan(context.Background(), Options{IDs: []string{"nope"}})
	if err == nil || err.Error() != "unknown id: nope" {
		t.Fatalf("err = %v", err)
	}
	if len(run.Calls) != 0 {
		t.Fatalf("runner calls: %v", run.Calls)
	}
	p, err := e.Plan(context.Background(), Options{IDs: []string{"empty", "p/a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Missing) != 1 || p.Missing[0] != "empty" || len(p.Items) != 1 {
		t.Fatalf("plan = %+v", p)
	}
}

func TestPlanTotals(t *testing.T) {
	e, _ := engine(t, fakeProv{id: "p", cands: []audit.Candidate{
		reported("a", rules.Safe, 10, "x"),
		reported("b", rules.Review, 20, "y"),
		{Suffix: "busy", Name: "busy", Risk: rules.Safe, Bytes: 99, Clean: []string{"z"}, Busy: true, BusyReason: "r"},
	}}, fakeProv{id: "docker", cands: []audit.Candidate{
		{Suffix: "v", Name: "v", Risk: rules.Backup, Bytes: 7, Targets: []string{"v"}},
	}})
	p, err := e.Plan(context.Background(), Options{Level: rules.Review, IDs: nil})
	if err != nil {
		t.Fatal(err)
	}
	if p.FreesNow != 30 || p.ToTrash != 0 {
		t.Fatalf("totals = %d / %d", p.FreesNow, p.ToTrash)
	}
	p, err = e.Plan(context.Background(), Options{IDs: []string{"p", "docker/v"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.FreesNow != 30 || p.ToTrash != 7 {
		t.Fatalf("totals = %d / %d", p.FreesNow, p.ToTrash)
	}
}

func TestPlanCancelled(t *testing.T) {
	e, _ := engine(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Plan(ctx, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanCommandItemWithExclusionNotRunnable(t *testing.T) {
	e, _ := engine(t)
	keep := filepath.Join(e.Env.Home, "cache", "keep")
	if err := os.MkdirAll(keep, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(keep, "f"), filepath.Join(keep, "..", "other")} {
		if err := os.WriteFile(f, make([]byte, 4096), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.Rules = []rules.Rule{{
		ID: "c", Name: "c", Category: "x", Risk: rules.Safe,
		Paths: []rules.PathSpec{{Path: "~/cache"}},
		Clean: rules.CleanSpec{Command: []string{"tool", "purge"}},
	}}
	e.Env.Ignore = []string{keep}
	p, err := e.Plan(context.Background(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 0 || len(p.Excluded) != 1 || p.Excluded[0].Reason != "contains excluded paths" {
		t.Fatalf("plan = %+v", p)
	}
}

func TestPlanLevelBackupSelectsSafeOnly(t *testing.T) {
	prov := fakeProv{id: "p", cands: []audit.Candidate{
		reported("safe", rules.Safe, 10, "a"),
		reported("rev", rules.Review, 20, "b"),
	}}
	e, _ := engine(t, prov)
	p, err := e.Plan(context.Background(), Options{Level: rules.Backup})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(p); len(got) != 1 || got[0] != "p/safe" {
		t.Fatalf("ids = %v", got)
	}
}
