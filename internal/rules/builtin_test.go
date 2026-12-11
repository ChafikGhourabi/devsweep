package rules_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

var allowedCategories = []string{"apple", "android", "package-caches", "editors", "ai-tools", "other"}

func TestBuiltinValid(t *testing.T) {
	rs, err := rules.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) == 0 {
		t.Fatal("no builtin rules")
	}
	seen := map[string]bool{}
	for _, r := range rs {
		if err := r.Validate(); err != nil {
			t.Errorf("rule %q: %v", r.ID, err)
		}
		if seen[r.ID] {
			t.Errorf("duplicate id %q", r.ID)
		}
		seen[r.ID] = true
		if !slices.Contains(allowedCategories, r.Category) {
			t.Errorf("rule %q: unexpected category %q", r.ID, r.Category)
		}
	}
}

func writeFile(t *testing.T, path string, age time.Duration, now time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("payload data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if age > 0 {
		old := now.Add(-age)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuiltinFakeHome(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	day := 24 * time.Hour

	writeFile(t, filepath.Join(home, ".cache", "uv", "wheel.bin"), 0, now)
	writeFile(t, filepath.Join(home, ".cache", "codacy", "data.bin"), 0, now)
	writeFile(t, filepath.Join(home, ".gradle", "caches", "modules.bin"), 0, now)
	writeFile(t, filepath.Join(home, ".claude-mem", "db.sqlite"), 0, now)
	writeFile(t, filepath.Join(home, ".claude", "projects", "-Users-x--claude-mem-observer-sessions", "s.jsonl"), 0, now)
	writeFile(t, filepath.Join(home, ".claude", "projects", "old-proj", "s.jsonl"), 40*day, now)
	writeFile(t, filepath.Join(home, ".claude", "projects", "recent-proj", "s.jsonl"), 0, now)

	rs, err := rules.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{}
	for _, r := range rs {
		for _, p := range r.Paths {
			if len(p.Command) > 0 {
				missing[p.Command[0]] = true
			}
		}
	}
	runner := &execx.FakeRunner{Missing: missing}

	rep, err := audit.Run(context.Background(), rs, audit.Env{
		Home:   home,
		GOOS:   "darwin",
		Getenv: func(string) string { return "" },
		Runner: runner,
		Now:    now,
	})
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, it := range rep.Items {
		got = append(got, it.ID)
	}
	slices.Sort(got)
	want := []string{"claude-mem", "claude-projects/old-proj", "gradle-caches", "unknown-cache/codacy", "uv-cache"}
	if !slices.Equal(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
}

func TestBuiltinCleanCommands(t *testing.T) {
	rs, err := rules.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{"uv", "pip3", "npm", "pnpm", "yarn", "bun", "brew", "go", "pod", "conda"}
	for _, r := range rs {
		if len(r.Clean.Command) == 0 {
			continue
		}
		if !slices.Contains(allowed, r.Clean.Command[0]) {
			t.Errorf("rule %q: clean command %q is not on the allowlist", r.ID, r.Clean.Command[0])
		}
	}
}

var cleanCommandScope = map[string]string{
	"uv-cache":        "uv cache prune removes only entries in the uv cache folder",
	"pip-cache":       "pip cache purge removes only the pip cache folder",
	"npm-cache":       "npm cache clean removes only the _cacache folder",
	"pnpm-store":      "pnpm store prune removes only unreferenced packages in the store",
	"yarn-cache":      "yarn cache clean removes only the yarn cache folder",
	"bun-cache":       "bun pm cache rm removes only the bun install cache",
	"go-build-cache":  "go clean -cache removes only the build cache",
	"go-mod-cache":    "go clean -modcache removes only the module cache",
	"cocoapods-cache": "pod cache clean --all removes only the CocoaPods cache",
	"conda-pkgs":      "conda clean -a -y removes only package tarballs and caches in pkgs",
}

func TestBuiltinCleanCommandsScoped(t *testing.T) {
	rs, err := rules.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, r := range rs {
		if len(r.Clean.Command) == 0 {
			continue
		}
		have[r.ID] = true
		if cleanCommandScope[r.ID] == "" {
			t.Errorf("rule %q has a clean command with no scope entry", r.ID)
		}
	}
	for id := range cleanCommandScope {
		if !have[id] {
			t.Errorf("scope entry %q has no clean command", id)
		}
	}
	for _, r := range rs {
		if r.ID == "homebrew-cache" && len(r.Clean.Command) > 0 {
			t.Error("homebrew-cache must have no clean command")
		}
	}
}

func TestBuiltinBackupRulesHaveNoCommand(t *testing.T) {
	rs, err := rules.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.Risk == rules.Backup && len(r.Clean.Command) > 0 {
			t.Errorf("backup rule %q has a clean command", r.ID)
		}
	}
}

func TestClaudeProjectsPolicy(t *testing.T) {
	rs, err := rules.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, r := range rs {
		switch r.ID {
		case "claude-projects":
			found++
			if r.MinAgeDays != 30 || len(r.Busy.Processes) != 0 || len(r.Busy.Ports) != 0 {
				t.Errorf("claude-projects: %+v", r)
			}
		case "claude-mem":
			found++
			if !slices.Equal(r.Busy.Processes, []string{"worker-service"}) || !slices.Equal(r.Busy.Ports, []int{37777}) {
				t.Errorf("claude-mem busy: %+v", r.Busy)
			}
		}
	}
	if found != 2 {
		t.Fatalf("found %d of 2 rules", found)
	}
}
