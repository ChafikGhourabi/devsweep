package rules

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

// Resolved is one existing, safe target path and the key of the spec it came from.
type Resolved struct{ Path, Key string }

// Resolve returns the existing, safe absolute paths for r on goos, de-duplicated
// in order (the first spec to produce a path keeps it). The second value holds
// the skip reasons for paths it dropped: an unsafe path or an unset variable.
func Resolve(ctx context.Context, r Rule, run execx.Runner, goos, home string, getenv func(string) string) ([]Resolved, []string) {
	var out []Resolved
	var reasons []string
	seen := map[string]bool{}
	var infos []os.FileInfo
	add := func(p, key string) {
		p = filepath.Clean(p)
		if err := paths.CheckTarget(p, home); err != nil {
			reasons = append(reasons, "unsafe path: "+p+" ("+err.Error()+")")
			return
		}
		if seen[p] {
			return
		}
		seen[p] = true
		if fi, err := os.Lstat(p); err == nil {
			if slices.ContainsFunc(infos, func(o os.FileInfo) bool { return os.SameFile(o, fi) }) {
				return
			}
			infos = append(infos, fi)
		}
		out = append(out, Resolved{Path: p, Key: key})
	}
	for _, spec := range r.Paths {
		if len(spec.OS) > 0 && !slices.Contains(spec.OS, goos) {
			continue
		}
		if p, ok := fromCommand(ctx, spec, run); ok {
			add(p, spec.Key)
			continue
		}
		if spec.Path == "" {
			continue
		}
		pat, err := paths.Expand(spec.Path, home, getenv)
		if err != nil {
			reasons = append(reasons, err.Error())
			continue
		}
		if !filepath.IsAbs(pat) {
			continue
		}
		if strings.ContainsAny(pat, "*?[") {
			matches, _ := filepath.Glob(pat)
			for _, m := range matches {
				add(m, spec.Key)
			}
		} else if _, err := os.Lstat(pat); err == nil {
			add(pat, spec.Key)
		}
	}
	return out, reasons
}

func fromCommand(ctx context.Context, spec PathSpec, run execx.Runner) (string, bool) {
	if len(spec.Command) == 0 {
		return "", false
	}
	if _, err := run.LookPath(spec.Command[0]); err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := run.Run(ctx, spec.Command[0], spec.Command[1:]...)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if filepath.IsAbs(line) {
			if _, err := os.Lstat(line); err == nil {
				return line, true
			}
		}
		return "", false
	}
	return "", false
}
