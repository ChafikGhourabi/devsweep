package projects

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
)

var now = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func write(t *testing.T, p, s string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := now.Add(-age)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

// tmp returns a symlink-free temp dir; the provider resolves symlinks, and
// macOS temp dirs live behind /var -> /private/var.
func tmp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const day = 24 * time.Hour

func mkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func env(home string, r *execx.FakeRunner) audit.Env {
	if r == nil {
		r = &execx.FakeRunner{}
	}
	return audit.Env{Home: home, GOOS: "linux", Runner: r, Now: now, Getenv: func(string) string { return "" }}
}

func collect(t *testing.T, p audit.Provider, e audit.Env) []audit.Candidate {
	t.Helper()
	c, err := p.Collect(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func suffixes(cs []audit.Candidate) string {
	var s []string
	for _, c := range cs {
		s = append(s, c.Suffix)
	}
	return strings.Join(s, ",")
}

func TestStaleNodeProject(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	write(t, filepath.Join(p, "src", "a.js"), "x", 150*day)
	mkdir(t, filepath.Join(p, "node_modules", "dep"))
	mkdir(t, filepath.Join(p, "build"))
	cs := collect(t, NewStale(nil, 90), env(home, nil))
	if len(cs) != 1 {
		t.Fatalf("%+v", cs)
	}
	c := cs[0]
	if c.Suffix != "code/app" || c.Name != "Stale project ~/code/app (node_modules, build)" {
		t.Fatalf("%+v", c)
	}
	if c.Risk != "review" || len(c.Clean) != 0 || len(c.Paths) != 2 || c.Paths[0] != filepath.Join(p, "node_modules") {
		t.Fatalf("%+v", c)
	}
	if c.Notes != "Untouched for 150 days; reinstall or rebuild to restore" {
		t.Fatal(c.Notes)
	}
	info := NewStale(nil, 90).Info()
	if info.ID != "stale-projects" || info.Category != "projects" || len(info.Tools) != 1 || info.Tools[0] != "git" {
		t.Fatalf("%+v", info)
	}
}

func TestFreshProjectSkipped(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	write(t, filepath.Join(p, "src", "a.js"), "x", 5*day)
	mkdir(t, filepath.Join(p, "node_modules"))
	if cs := collect(t, NewStale(nil, 90), env(home, nil)); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func age(t *testing.T, p string, d time.Duration) {
	t.Helper()
	mt := now.Add(-d)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

// gitProject builds a project with a .git dir whose index and HEAD are aged.
func gitProject(t *testing.T, home string, files, gitAge time.Duration) string {
	t.Helper()
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", files)
	write(t, filepath.Join(p, "src", "a.js"), "x", files)
	write(t, filepath.Join(p, ".git", "index"), "x", gitAge)
	write(t, filepath.Join(p, ".git", "HEAD"), "x", gitAge)
	mkdir(t, filepath.Join(p, "node_modules"))
	return p
}

func commitAt(p string, ago time.Duration) *execx.FakeRunner {
	key := "git -C " + p + " log -1 --format=%ct"
	return &execx.FakeRunner{Out: map[string][]byte{
		key: []byte(strconv.FormatInt(now.Add(-ago).Unix(), 10) + "\n"),
		"git -C " + p + " ls-files -- node_modules": {},
	}}
}

func TestGitStale(t *testing.T) {
	home := tmp(t)
	p := gitProject(t, home, 200*day, 200*day)
	cs := collect(t, NewStale(nil, 90), env(home, commitAt(p, 200*day)))
	if len(cs) != 1 || !strings.Contains(cs[0].Notes, "200 days") {
		t.Fatalf("%+v", cs)
	}
}

func TestUncommittedEditIsActivity(t *testing.T) {
	home := tmp(t)
	p := gitProject(t, home, 200*day, 200*day)
	write(t, filepath.Join(p, "src", "a.js"), "x", 5*day)
	if cs := collect(t, NewStale(nil, 90), env(home, commitAt(p, 200*day))); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestGitIndexIsActivity(t *testing.T) {
	home := tmp(t)
	p := gitProject(t, home, 200*day, 200*day)
	age(t, filepath.Join(p, ".git", "index"), 2*day)
	if cs := collect(t, NewStale(nil, 90), env(home, commitAt(p, 200*day))); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestGitFileWorktree(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	write(t, filepath.Join(p, "src", "a.js"), "x", 200*day)
	write(t, filepath.Join(p, ".git"), "gitdir: /elsewhere\n", 200*day)
	age(t, filepath.Join(p, ".git"), 200*day)
	mkdir(t, filepath.Join(p, "node_modules"))
	cs := collect(t, NewStale(nil, 90), env(home, commitAt(p, 200*day)))
	if len(cs) != 1 {
		t.Fatalf("%+v", cs)
	}
}

func TestSymlinkedMarkerIgnored(t *testing.T) {
	home := tmp(t)
	write(t, filepath.Join(home, "elsewhere", "package.json"), "{}", 200*day)
	p := filepath.Join(home, "code", "app")
	mkdir(t, p)
	if err := os.Symlink(filepath.Join(home, "elsewhere", "package.json"), filepath.Join(p, "package.json")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p, "src", "a.js"), "x", 200*day)
	mkdir(t, filepath.Join(p, "node_modules"))
	if cs := collect(t, NewStale(nil, 90), env(home, nil)); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestUnreadableFolderWarned(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	home := tmp(t)
	root := filepath.Join(home, "code")
	locked := filepath.Join(root, "locked")
	mkdir(t, locked)
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	var reasons []string
	e := audit.WithWarn(env(home, nil), func(r string) { reasons = append(reasons, r) })
	_, _ = NewStale(nil, 90).Collect(context.Background(), e)
	want := "not readable: " + locked
	for _, r := range reasons {
		if r == want {
			return
		}
	}
	t.Fatalf("want %q in %v", want, reasons)
}

func TestUnreadableInsideProjectIsNotStale(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(p, "node_modules"))
	locked := filepath.Join(p, "locked")
	mkdir(t, locked)
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	var reasons []string
	e := audit.WithWarn(env(home, nil), func(r string) { reasons = append(reasons, r) })
	if cs := collect(t, NewStale(nil, 90), e); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
	if len(reasons) == 0 {
		t.Fatal("no warning")
	}
}

func TestGitFailureFallsBackToMtime(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 1*day)
	mkdir(t, filepath.Join(p, ".git"))
	mkdir(t, filepath.Join(p, "node_modules"))
	key := "git -C " + p + " log -1 --format=%ct"
	r := &execx.FakeRunner{Err: map[string]error{key: errors.New("boom")}}
	if cs := collect(t, NewStale(nil, 90), env(home, r)); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestMonorepoNested(t *testing.T) {
	home := tmp(t)
	root := filepath.Join(home, "code", "mono")
	write(t, filepath.Join(root, "package.json"), "{}", 200*day)
	write(t, filepath.Join(root, "packages", "a", "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(root, "node_modules"))
	mkdir(t, filepath.Join(root, "packages", "a", "node_modules"))
	mkdir(t, filepath.Join(root, "packages", "a", "dist"))
	cs := collect(t, NewStale(nil, 90), env(home, nil))
	if suffixes(cs) != "code/mono,code/mono/packages/a" {
		t.Fatalf("%v", suffixes(cs))
	}
	if len(cs[0].Paths) != 1 || len(cs[1].Paths) != 2 {
		t.Fatalf("%+v", cs)
	}
}

func TestSymlinkLoopAndSymlinkedArtifact(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(p, "build"))
	elsewhere := filepath.Join(home, "elsewhere")
	mkdir(t, elsewhere)
	if err := os.Symlink(elsewhere, filepath.Join(p, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "code"), filepath.Join(p, "loop")); err != nil {
		t.Fatal(err)
	}
	cs := collect(t, NewStale(nil, 90), env(home, nil))
	if len(cs) != 1 || len(cs[0].Paths) != 1 || cs[0].Paths[0] != filepath.Join(p, "build") {
		t.Fatalf("%+v", cs)
	}
}

func TestCloudAndHiddenSkipped(t *testing.T) {
	home := tmp(t)
	old := 200 * day
	for _, p := range []string{
		filepath.Join(home, "Library", "CloudStorage", "x", "app"),
		filepath.Join(home, "Library", "Mobile Documents", "app"),
		filepath.Join(home, "code", ".hidden", "app"),
		filepath.Join(home, "code", "Library", "app"),
	} {
		write(t, filepath.Join(p, "package.json"), "{}", old)
		mkdir(t, filepath.Join(p, "node_modules"))
	}
	roots := []string{filepath.Join(home, "Library", "CloudStorage"), filepath.Join(home, "Library"), filepath.Join(home, "code")}
	if cs := collect(t, NewStale(roots, 90), env(home, nil)); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestDefaultRootsMissing(t *testing.T) {
	_, err := NewStale(nil, 90).Collect(context.Background(), env(tmp(t), nil))
	if !errors.Is(err, audit.ErrNotFound) {
		t.Fatal(err)
	}
	_, err = NewStale([]string{"/nonexistent/devsweep-x"}, 90).Collect(context.Background(), env(tmp(t), nil))
	if !errors.Is(err, audit.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestDepthLimit(t *testing.T) {
	home := tmp(t)
	root := filepath.Join(home, "code")
	ok := filepath.Join(root, "a", "b", "c", "d", "e") // depth 5
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f")
	for _, p := range []string{ok, deep} {
		write(t, filepath.Join(p, "package.json"), "{}", 200*day)
		mkdir(t, filepath.Join(p, "node_modules"))
	}
	cs := collect(t, NewStale([]string{root}, 90), env(home, nil))
	if suffixes(cs) != "code/a/b/c/d/e" {
		t.Fatalf("%v", suffixes(cs))
	}
}

func TestNestedRootsDeduplicated(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "go.mod"), "x", 200*day)
	mkdir(t, filepath.Join(p, "build"))
	roots := []string{p, filepath.Join(home, "code"), filepath.Join(home, "code")}
	cs := collect(t, NewStale(roots, 90), env(home, nil))
	if len(cs) != 1 {
		t.Fatalf("%+v", cs)
	}
}

func TestXcodeprojAndOutsideHome(t *testing.T) {
	home := tmp(t)
	other := tmp(t)
	p := filepath.Join(other, "ios")
	mkdir(t, filepath.Join(p, "App.xcodeproj"))
	write(t, filepath.Join(p, "main.swift"), "x", 200*day)
	mkdir(t, filepath.Join(p, "Pods"))
	cs := collect(t, NewStale([]string{other}, 90), env(home, nil))
	if len(cs) != 1 || cs[0].Suffix != "abs/"+strings.TrimPrefix(p, "/") {
		t.Fatalf("%+v", cs)
	}
}

func TestExplicitRootInsideCloudIgnored(t *testing.T) {
	home := tmp(t)
	for _, c := range []string{"CloudStorage", "Mobile Documents"} {
		p := filepath.Join(home, "Library", c, "Drive", "proj")
		write(t, filepath.Join(p, "package.json"), "{}", 200*day)
		mkdir(t, filepath.Join(p, "node_modules"))
		cs, err := NewStale([]string{p}, 90).Collect(context.Background(), env(home, nil))
		if !errors.Is(err, audit.ErrNotFound) || len(cs) != 0 {
			t.Fatalf("%s: %+v %v", c, cs, err)
		}
	}
}

func TestProjectWithNoFilesSkipped(t *testing.T) {
	home := tmp(t)
	a := filepath.Join(home, "code", "a")
	write(t, filepath.Join(home, "code", "marker-target"), "x", 200*day)
	mkdir(t, a)
	if err := os.Symlink(filepath.Join(home, "code", "marker-target"), filepath.Join(a, "package.json")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(a, "node_modules", "dep", "i.js"), "x", 200*day)
	b := filepath.Join(home, "code", "b")
	mkdir(t, filepath.Join(b, "App.xcodeproj"))
	mkdir(t, filepath.Join(b, "Pods"))
	cs := collect(t, NewStale([]string{a, b}, 90), env(home, nil))
	if len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestNonPositiveStaleDaysDefaults(t *testing.T) {
	home := tmp(t)
	for name, age := range map[string]time.Duration{"old": 100 * day, "new": 50 * day} {
		p := filepath.Join(home, "code", name)
		write(t, filepath.Join(p, "package.json"), "{}", age)
		mkdir(t, filepath.Join(p, "node_modules"))
	}
	for _, d := range []int{0, -5} {
		cs := collect(t, NewStale(nil, d), env(home, nil))
		if suffixes(cs) != "code/old" {
			t.Fatalf("days %d: %v", d, suffixes(cs))
		}
	}
}

func TestRootDedupSiblingOrdering(t *testing.T) {
	home := tmp(t)
	a := filepath.Join(home, "a")
	deep := filepath.Join(a, "c", "d", "e", "f", "g", "h") // depth 5 under a/c, 7 under a
	write(t, filepath.Join(deep, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(deep, "node_modules"))
	mkdir(t, filepath.Join(home, "a-b"))
	roots := []string{a, filepath.Join(home, "a-b"), filepath.Join(a, "c")}
	cs, err := NewStale(roots, 90).Collect(context.Background(), env(home, nil))
	if err != nil || len(cs) != 0 {
		t.Fatalf("%+v %v", cs, err)
	}
}

func TestSymlinkedRootIntoCloudIgnored(t *testing.T) {
	for _, c := range []string{"CloudStorage", "Mobile Documents"} {
		home := tmp(t)
		p := filepath.Join(home, "Library", c, "Drop", "proj")
		write(t, filepath.Join(p, "package.json"), "{}", 200*day)
		mkdir(t, filepath.Join(p, "node_modules"))
		mkdir(t, filepath.Join(home, "elsewhere"))
		if err := os.Symlink(filepath.Join(home, "Library", c, "Drop"), filepath.Join(home, "code")); err != nil {
			t.Fatal(err)
		}
		for _, roots := range [][]string{nil, {filepath.Join(home, "code")}} {
			cs, err := NewStale(roots, 90).Collect(context.Background(), env(home, nil))
			if !errors.Is(err, audit.ErrNotFound) || len(cs) != 0 {
				t.Fatalf("%s %v: %+v %v", c, roots, cs, err)
			}
		}
	}
}

func TestSymlinkedHomeStillWorks(t *testing.T) {
	real := tmp(t)
	link := filepath.Join(tmp(t), "home")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(real, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(p, "node_modules"))
	cs := collect(t, NewStale(nil, 90), env(link, nil))
	if len(cs) != 1 || cs[0].Suffix != "code/app" || cs[0].Paths[0] != filepath.Join(p, "node_modules") {
		t.Fatalf("%+v", cs)
	}
}

func TestHomeNeverAProject(t *testing.T) {
	home := tmp(t)
	write(t, filepath.Join(home, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(home, ".gradle", "caches"))
	mkdir(t, filepath.Join(home, "build"))
	write(t, filepath.Join(filepath.Dir(home), "go.mod"), "x", 200*day)
	mkdir(t, filepath.Join(filepath.Dir(home), "build"))
	cs, err := NewStale([]string{home, filepath.Dir(home)}, 90).Collect(context.Background(), env(home, nil))
	if err != nil || len(cs) != 0 {
		t.Fatalf("%+v %v", cs, err)
	}
}

func TestOutsideHomeSuffixHasNoDoubleSlash(t *testing.T) {
	home, other := tmp(t), tmp(t)
	p := filepath.Join(other, "ios")
	mkdir(t, filepath.Join(p, "App.xcodeproj"))
	write(t, filepath.Join(p, "main.swift"), "x", 200*day)
	mkdir(t, filepath.Join(p, "Pods"))
	cs := collect(t, NewStale([]string{other}, 90), env(home, nil))
	if len(cs) != 1 || strings.HasPrefix(cs[0].Suffix, "/") || cs[0].Suffix != "abs/"+strings.TrimPrefix(p, "/") ||
		strings.Contains("stale-projects/"+cs[0].Suffix, "//") {
		t.Fatalf("%+v", cs)
	}
}

func TestNoGitWithoutCommandLineTools(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(p, ".git"))
	mkdir(t, filepath.Join(p, "node_modules"))
	r := &execx.FakeRunner{Err: map[string]error{"xcode-select -p": errors.New("exit 2")}}
	e := env(home, r)
	e.GOOS = "darwin"
	cs := collect(t, NewStale(nil, 90), e)
	if len(cs) != 0 { // inside a repo, git is needed to prove the folder is untracked
		t.Fatalf("%+v", cs)
	}
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "git") {
			t.Errorf("git called: %s", c)
		}
	}
	if len(r.Calls) != 1 {
		t.Errorf("xcode-select should run once per Collect: %v", r.Calls)
	}
}

func TestStaleCancelled(t *testing.T) {
	home := tmp(t)
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "go.mod"), "x", 200*day)
	mkdir(t, filepath.Join(p, "build"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	cs, err := NewStale(nil, 90).Collect(ctx, env(home, nil))
	if !errors.Is(err, context.Canceled) || len(cs) != 0 {
		t.Fatalf("%+v %v", cs, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("cancelled Collect was slow")
	}
	if _, _, _, err := walkNewest(ctx, p, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("walkNewest err = %v", err)
	}
}

func TestUnreadableWarningsSorted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	home := tmp(t)
	var locked []string
	for _, n := range []string{"p3", "p1", "p2"} {
		p := filepath.Join(home, "code", n)
		write(t, filepath.Join(p, "go.mod"), "x", 200*day)
		mkdir(t, filepath.Join(p, "build"))
		l := filepath.Join(p, "locked")
		mkdir(t, l)
		if err := os.Chmod(l, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(l, 0o755) })
	}
	for _, n := range []string{"p1", "p2", "p3"} {
		locked = append(locked, "not readable: "+filepath.Join(home, "code", n, "locked"))
	}
	for i := 0; i < 5; i++ {
		var reasons []string
		e := audit.WithWarn(env(home, nil), func(r string) { reasons = append(reasons, r) })
		_, _ = NewStale(nil, 90).Collect(context.Background(), e)
		want := append(append([]string{}, locked...), locked...)
		if strings.Join(reasons, "\n") != strings.Join(want, "\n") {
			t.Fatalf("run %d: %v", i, reasons)
		}
	}
}

func TestOutsideHomeSuffixCannotCollideWithHome(t *testing.T) {
	home, other := tmp(t), tmp(t)
	rel := strings.TrimPrefix(other, "/")
	// A project under home whose relative path equals the outside project's
	// absolute path minus its leading slash.
	inHome := filepath.Join(home, rel, "ios")
	write(t, filepath.Join(inHome, "go.mod"), "x", 200*day)
	mkdir(t, filepath.Join(inHome, "build"))
	out := filepath.Join(other, "ios")
	write(t, filepath.Join(out, "go.mod"), "x", 200*day)
	mkdir(t, filepath.Join(out, "build"))
	cs := collect(t, NewStale([]string{filepath.Join(home, rel), other}, 90), env(home, nil))
	seen := map[string]bool{}
	for _, c := range cs {
		if seen[c.Suffix] {
			t.Fatalf("duplicate suffix %q in %+v", c.Suffix, cs)
		}
		seen[c.Suffix] = true
	}
	if len(cs) != 2 {
		t.Fatalf("%+v", cs)
	}
}

func staleRepo(t *testing.T, home string) string {
	t.Helper()
	p := filepath.Join(home, "code", "app")
	write(t, filepath.Join(p, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(p, ".git"))
	mkdir(t, filepath.Join(p, "node_modules"))
	mkdir(t, filepath.Join(p, "build"))
	return p
}

func lsKey(p, a string) string { return "git -C " + p + " ls-files -- " + a }

func TestStaleScopeIsScanRoot(t *testing.T) {
	home := tmp(t)
	r1, r2 := filepath.Join(home, "code"), filepath.Join(home, "work")
	for _, r := range []string{r1, r2} {
		write(t, filepath.Join(r, "app", "package.json"), "{}", 200*day)
		mkdir(t, filepath.Join(r, "app", "node_modules"))
	}
	cs := collect(t, NewStale([]string{r1, r2}, 90), env(home, nil))
	if len(cs) != 2 {
		t.Fatalf("%+v", cs)
	}
	want := map[string]string{"code/app": r1, "work/app": r2}
	for _, c := range cs {
		if c.Scope != want[c.Suffix] {
			t.Errorf("%s scope %q, want %q", c.Suffix, c.Scope, want[c.Suffix])
		}
	}
}

func TestStaleOffersGitIgnoredBuildFolder(t *testing.T) {
	home := tmp(t)
	p := staleRepo(t, home)
	r := &execx.FakeRunner{Out: map[string][]byte{lsKey(p, "node_modules"): {}, lsKey(p, "build"): {}}}
	cs := collect(t, NewStale(nil, 90), env(home, r))
	if len(cs) != 1 || len(cs[0].Paths) != 2 {
		t.Fatalf("%+v", cs)
	}
}

func TestStaleSkipsTrackedBuildFolder(t *testing.T) {
	home := tmp(t)
	p := staleRepo(t, home)
	r := &execx.FakeRunner{Out: map[string][]byte{lsKey(p, "node_modules"): {}, lsKey(p, "build"): []byte("build/x.go\n")}}
	cs := collect(t, NewStale(nil, 90), env(home, r))
	if len(cs) != 1 || len(cs[0].Paths) != 1 || cs[0].Paths[0] != filepath.Join(p, "node_modules") {
		t.Fatalf("%+v", cs)
	}
	if strings.Contains(cs[0].Name, "build") {
		t.Errorf("name %q", cs[0].Name)
	}
}

func TestStaleGitFailureNotOffered(t *testing.T) {
	home := tmp(t)
	p := staleRepo(t, home)
	r := &execx.FakeRunner{
		Out: map[string][]byte{lsKey(p, "node_modules"): {}},
		Err: map[string]error{lsKey(p, "build"): errors.New("boom")},
	}
	var reasons []string
	e := audit.WithWarn(env(home, r), func(s string) { reasons = append(reasons, s) })
	cs := collect(t, NewStale(nil, 90), e)
	if len(cs) != 1 || len(cs[0].Paths) != 1 {
		t.Fatalf("%+v", cs)
	}
	if want := "could not check git: " + filepath.Join(p, "build"); len(reasons) != 1 || reasons[0] != want {
		t.Fatalf("reasons %v, want %q", reasons, want)
	}

	// no .git anywhere: offered without calling git
	home2 := tmp(t)
	q := filepath.Join(home2, "code", "app")
	write(t, filepath.Join(q, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(q, "node_modules"))
	r2 := &execx.FakeRunner{}
	if cs := collect(t, NewStale(nil, 90), env(home2, r2)); len(cs) != 1 {
		t.Fatalf("%+v", cs)
	}
	for _, c := range r2.Calls {
		if strings.Contains(c, "ls-files") {
			t.Errorf("git called: %s", c)
		}
	}

	// ancestor repo, git unavailable: not offered, same reason
	home3 := tmp(t)
	mkdir(t, filepath.Join(home3, "code", ".git"))
	w := filepath.Join(home3, "code", "sub", "app")
	write(t, filepath.Join(w, "package.json"), "{}", 200*day)
	mkdir(t, filepath.Join(w, "node_modules"))
	r3 := &execx.FakeRunner{Err: map[string]error{"xcode-select -p": errors.New("exit 2")}}
	e3 := env(home3, r3)
	e3.GOOS = "darwin"
	reasons = nil
	e3 = audit.WithWarn(e3, func(s string) { reasons = append(reasons, s) })
	if cs := collect(t, NewStale(nil, 90), e3); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
	if want := "could not check git: " + filepath.Join(w, "node_modules"); len(reasons) != 1 || reasons[0] != want {
		t.Fatalf("reasons %v, want %q", reasons, want)
	}
}

// An unreadable .git check (anything but "does not exist") must count as being
// in a repo, so the git ls-files check decides and fails closed.
func TestInRepoLstatErrorFailsClosed(t *testing.T) {
	d := filepath.Join(tmp(t), strings.Repeat("a", 300)) // ENAMETOOLONG on <d>/.git
	if !inRepo(d) {
		t.Fatal("an Lstat error other than not-exist must report in-repo")
	}
}
