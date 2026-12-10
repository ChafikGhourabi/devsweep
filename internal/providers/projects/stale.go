// Package projects holds the stale project build folders provider.
package projects

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/size"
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

// resolveSymlinks returns p with symlinks resolved, or p cleaned when it does
// not resolve (home and cloud folders may not exist).
func resolveSymlinks(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// resolveRoots returns the resolved home and the existing, de-duplicated,
// symlink-resolved roots (outermost kept). A root that cannot be resolved is
// dropped, and the cloud check runs on the resolved path, so a symlink into
// cloud storage is never walked.
func (s stale) resolveRoots(home string) (string, []string) {
	home = resolveSymlinks(home)
	cands := s.roots
	if len(cands) == 0 {
		for _, d := range defaultRoots {
			cands = append(cands, filepath.Join(home, d))
		}
	}
	cloud := paths.CloudDirs(home)
	var existing []string
	for _, r := range cands {
		r, err := filepath.EvalSymlinks(r)
		if err != nil {
			continue
		}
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
	return home, out
}

type project struct {
	path      string
	root      string   // scan root the project was found under
	artifacts []string // names, in fixed order
}

type walker struct {
	ctx       context.Context
	env       audit.Env
	home      string
	rootDev   uint64
	devOK     bool
	root      string
	skipPaths []string
	found     map[string]project
}

func (w *walker) walk(dir string, depth int) {
	if depth > maxDepth || w.ctx.Err() != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			w.env.Warn("not readable: " + dir)
		}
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
		} else if e.Type().IsRegular() && markerFiles[n] {
			isProject = true
		}
	}
	// Home, or a folder containing it, is never a project: a stray marker file
	// there must not turn ~/.gradle into a "build folder".
	if isProject && !under(w.home, dir) {
		p := project{path: dir, root: w.root}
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
		if w.otherDevice(child) {
			continue
		}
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

// otherDevice reports whether p lives on a different filesystem than the
// walk root. Unknown devices are treated as the same.
func (w *walker) otherDevice(p string) bool {
	if !w.devOK {
		return false
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	dev, ok := size.Device(fi)
	return ok && dev != w.rootDev
}

func (w *walker) setRoot(root string) {
	w.devOK = false
	if fi, err := os.Lstat(root); err == nil {
		w.rootDev, w.devOK = size.Device(fi)
	}
}

// lastActivity returns the newest of the project's last commit time, the
// mtimes of .git/index and .git/HEAD, and the newest file mtime outside build
// folders. It stops as soon as one signal is newer than threshold (fresh).
// ok is false when part of the project could not be read, so the activity is
// undecidable; the unreadable path is reported through env.Warn.
func lastActivity(ctx context.Context, env audit.Env, useGit bool, dir string, threshold time.Time) (last time.Time, fresh, ok bool) {
	gitDir := filepath.Join(dir, ".git")
	if useGit {
		if _, err := os.Lstat(gitDir); err == nil {
			out, err := env.Runner.Run(ctx, "git", "-C", dir, "log", "-1", "--format=%ct")
			if err == nil {
				if sec, perr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); perr == nil {
					last = time.Unix(sec, 0)
					if last.After(threshold) {
						return last, true, true
					}
				}
			}
		}
	}
	for _, f := range []string{"index", "HEAD"} {
		if st, err := os.Stat(filepath.Join(gitDir, f)); err == nil && st.ModTime().After(last) {
			last = st.ModTime()
			if last.After(threshold) {
				return last, true, true
			}
		}
	}
	newest, fresh, bad, err := walkNewest(ctx, dir, threshold)
	if err != nil {
		return last, false, false // cancelled: Collect returns ctx.Err()
	}
	if newest.After(last) {
		last = newest
	}
	if fresh {
		return last, true, true
	}
	if bad != "" {
		env.Warn("not readable: " + bad)
		return last, false, false
	}
	return last, false, true
}

// walkNewest finds the newest regular-file mtime under dir, skipping build
// and hidden folders by name at any depth and never crossing filesystems or
// following symlinks. It stops early once something newer than threshold is
// seen. unreadable is the first path that could not be read (the result may
// then be too old).
func walkNewest(ctx context.Context, dir string, threshold time.Time) (newest time.Time, fresh bool, unreadable string, err error) {
	var rootDev uint64
	devOK := false
	if fi, err := os.Lstat(dir); err == nil {
		rootDev, devOK = size.Device(fi)
	}
	bad := func(p string) {
		if unreadable == "" {
			unreadable = p
		}
	}
	var walk func(d string) bool
	walk = func(d string) bool {
		if err = ctx.Err(); err != nil {
			return true
		}
		entries, rerr := os.ReadDir(d)
		if rerr != nil {
			bad(d)
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			switch {
			case e.Type().IsDir():
				if skipName(e.Name()) {
					continue
				}
				if devOK {
					if fi, err := os.Lstat(p); err == nil {
						if dev, ok := size.Device(fi); ok && dev != rootDev {
							continue
						}
					}
				}
				if walk(p) {
					return true
				}
			case e.Type().IsRegular():
				info, err := e.Info()
				if err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						bad(p)
					}
					continue
				}
				if m := info.ModTime(); m.After(newest) {
					newest = m
					if newest.After(threshold) {
						return true
					}
				}
			}
		}
		return false
	}
	fresh = walk(dir)
	if err != nil {
		return newest, false, unreadable, err
	}
	return newest, fresh, unreadable, nil
}

// inRepo reports whether .git exists (file or directory) in dir or any
// ancestor up to the filesystem root.
func inRepo(dir string) bool {
	for d := filepath.Clean(dir); ; {
		// Only a definite "does not exist" means no .git here; any other
		// answer (EACCES, EIO, ...) is unknown, so assume a repo and let the
		// git check decide.
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil || !errors.Is(err, fs.ErrNotExist) {
			return true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return false
		}
		d = parent
	}
}

// untracked reports whether git knows no file under the artifact folder. Any
// failure, or git being unavailable, means it cannot be said.
func untracked(ctx context.Context, env audit.Env, useGit bool, project, artifact string) bool {
	if !useGit {
		return false
	}
	out, err := env.Runner.Run(ctx, "git", "-C", project, "ls-files", "--", artifact)
	return err == nil && strings.TrimSpace(string(out)) == ""
}

func (s stale) Collect(ctx context.Context, env audit.Env) ([]audit.Candidate, error) {
	home, roots := s.resolveRoots(env.Home)
	if len(roots) == 0 {
		return nil, audit.ErrNotFound
	}
	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}
	threshold := now.Add(-time.Duration(s.days) * 24 * time.Hour)
	w := &walker{ctx: ctx, env: env, home: home, found: map[string]project{}, skipPaths: paths.CloudDirs(home)}
	// Checked once per Collect: on macOS the git shim pops an install dialog
	// when the Command Line Tools are missing.
	useGit := audit.DevToolsAvailable(ctx, env)
	for _, r := range roots {
		w.setRoot(r)
		w.root = r
		w.walk(r, 0)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	// Sorted, so "not readable" warnings come out in a stable order.
	keys := make([]string, 0, len(w.found))
	for k := range w.found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []audit.Candidate
	for _, k := range keys {
		p := w.found[k]
		if len(p.artifacts) == 0 {
			continue
		}
		last, fresh, ok := lastActivity(ctx, env, useGit, p.path, threshold)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !ok || fresh || last.IsZero() || !last.Before(threshold) {
			continue
		}
		artifacts := p.artifacts
		if inRepo(p.path) {
			artifacts = nil
			for _, a := range p.artifacts {
				if untracked(ctx, env, useGit, p.path, a) {
					artifacts = append(artifacts, a)
				} else {
					env.Warn("could not check git: " + filepath.Join(p.path, a))
				}
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if len(artifacts) == 0 {
				continue
			}
		}
		display := p.path
		// Outside home the suffix keeps an "abs/" prefix so it can never
		// collide with a project of the same shape under home.
		suffix := "abs/" + strings.TrimLeft(filepath.ToSlash(p.path), "/")
		if rel, err := filepath.Rel(home, p.path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			suffix = filepath.ToSlash(rel)
			display = "~/" + suffix
		}
		if suffix == "" || suffix == "." {
			continue
		}
		paths := make([]string, len(artifacts))
		for i, a := range artifacts {
			paths[i] = filepath.Join(p.path, a)
		}
		out = append(out, audit.Candidate{
			Suffix: suffix,
			Name:   "Stale project " + display + " (" + strings.Join(artifacts, ", ") + ")",
			Risk:   rules.Review,
			Paths:  paths,
			Scope:  p.root,
			Clean:  []string{},
			Notes:  "Untouched for " + strconv.Itoa(int(now.Sub(last).Hours()/24)) + " days; reinstall or rebuild to restore",
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Suffix < out[j].Suffix })
	return out, nil
}
