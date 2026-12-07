// Package projects holds the stale project build folders provider.
package projects

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

const maxDepth = 5

var (
	defaultRoots  = []string{"Desktop", "Documents", "Projects", "projects", "code", "dev", "src", "workspace", "Developer"}
	artifactNames = []string{"node_modules", "target", "build", "dist", ".gradle", ".venv", "Pods", ".next"}
	markerFiles   = map[string]bool{
		"package.json": true, "Cargo.toml": true, "build.gradle": true, "build.gradle.kts": true,
		"pyproject.toml": true, "go.mod": true, "pubspec.yaml": true,
	}
)

type stale struct {
	roots []string
	days  int
}

// NewStale returns the provider for build folders of projects untouched for
// staleDays days. roots are already expanded; empty means the default roots
// under the home directory.
func NewStale(roots []string, staleDays int) audit.Provider {
	if staleDays <= 0 {
		staleDays = 90
	}
	return stale{roots: roots, days: staleDays}
}

func (stale) Info() audit.ProviderInfo {
	return audit.ProviderInfo{
		ID: "stale-projects", Name: "Stale project build folders", Category: "projects",
		Tools: []string{"git"},
		Notes: "Build folders of projects untouched for a long time; reinstall or rebuild to restore.",
	}
}

func isArtifact(name string) bool {
	for _, a := range artifactNames {
		if a == name {
			return true
		}
	}
	return false
}

func skipName(name string) bool {
	return strings.HasPrefix(name, ".") || name == "Library" || isArtifact(name)
}

func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// resolveRoots returns existing, de-duplicated roots (outermost kept).
func (s stale) resolveRoots(home string) []string {
	cands := s.roots
	if len(cands) == 0 {
		for _, d := range defaultRoots {
			cands = append(cands, filepath.Join(home, d))
		}
	}
	cloud := []string{
		filepath.Join(home, "Library", "CloudStorage"),
		filepath.Join(home, "Library", "Mobile Documents"),
	}
	var existing []string
	for _, r := range cands {
		r = filepath.Clean(r)
		inCloud := false
		for _, c := range cloud {
			inCloud = inCloud || under(r, c)
		}
		if !inCloud && isDir(r) {
			existing = append(existing, r)
		}
	}
	sort.Strings(existing)
	var out []string
	for _, r := range existing {
		nested := false
		for _, k := range out {
			nested = nested || under(r, k)
		}
		if !nested {
			out = append(out, r)
		}
	}
	return out
}

type project struct {
	path      string
	artifacts []string // names, in fixed order
}

type walker struct {
	skipPaths []string
	found     map[string]project
}

func (w *walker) walk(dir string, depth int) {
	if depth > maxDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	isProject := false
	have := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsDir() {
			have[n] = true
			if strings.HasSuffix(n, ".xcodeproj") {
				isProject = true
			}
		} else if markerFiles[n] {
			isProject = true
		}
	}
	if isProject {
		p := project{path: dir}
		for _, a := range artifactNames {
			if have[a] {
				p.artifacts = append(p.artifacts, a)
			}
		}
		w.found[dir] = p
	}
	for _, e := range entries {
		if !e.Type().IsDir() || skipName(e.Name()) {
			continue
		}
		child := filepath.Join(dir, e.Name())
		skip := false
		for _, sp := range w.skipPaths {
			if under(child, sp) {
				skip = true
				break
			}
		}
		if !skip {
			w.walk(child, depth+1)
		}
	}
}

// lastActivity returns the project's last activity time, or reports that it
// is newer than threshold (fresh) without finishing a full scan.
func lastActivity(ctx context.Context, env audit.Env, dir string, threshold time.Time) (last time.Time, fresh bool) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		out, err := env.Runner.Run(ctx, "git", "-C", dir, "log", "-1", "--format=%ct")
		if err == nil {
			if sec, perr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); perr == nil {
				t := time.Unix(sec, 0)
				return t, t.After(threshold)
			}
		}
	}
	var newest time.Time
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != dir && skipName(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if m := info.ModTime(); m.After(newest) {
			newest = m
			if newest.After(threshold) {
				fresh = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	return newest, fresh
}

func (s stale) Collect(ctx context.Context, env audit.Env) ([]audit.Candidate, error) {
	roots := s.resolveRoots(env.Home)
	if len(roots) == 0 {
		return nil, audit.ErrNotFound
	}
	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}
	threshold := now.Add(-time.Duration(s.days) * 24 * time.Hour)
	w := &walker{
		found: map[string]project{},
		skipPaths: []string{
			filepath.Join(env.Home, "Library", "CloudStorage"),
			filepath.Join(env.Home, "Library", "Mobile Documents"),
		},
	}
	for _, r := range roots {
		w.walk(r, 0)
	}
	var out []audit.Candidate
	for _, p := range w.found {
		if len(p.artifacts) == 0 {
			continue
		}
		last, fresh := lastActivity(ctx, env, p.path, threshold)
		if fresh || last.IsZero() || !last.Before(threshold) {
			continue
		}
		display, suffix := p.path, p.path
		if rel, err := filepath.Rel(env.Home, p.path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			suffix = filepath.ToSlash(rel)
			display = "~/" + suffix
		}
		paths := make([]string, len(p.artifacts))
		for i, a := range p.artifacts {
			paths[i] = filepath.Join(p.path, a)
		}
		out = append(out, audit.Candidate{
			Suffix: suffix,
			Name:   "Stale project " + display + " (" + strings.Join(p.artifacts, ", ") + ")",
			Risk:   rules.Review,
			Paths:  paths,
			Clean:  []string{},
			Notes:  "Untouched for " + strconv.Itoa(int(now.Sub(last).Hours()/24)) + " days; reinstall or rebuild to restore",
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Suffix < out[j].Suffix })
	return out, nil
}
