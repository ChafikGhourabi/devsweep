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

// Resolve returns the existing absolute paths for r on goos, de-duplicated in order.
func Resolve(ctx context.Context, r Rule, run execx.Runner, goos, home string, getenv func(string) string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, spec := range r.Paths {
		if len(spec.OS) > 0 && !slices.Contains(spec.OS, goos) {
			continue
		}
		if p, ok := fromCommand(ctx, spec, run); ok {
			add(p)
			continue
		}
		if spec.Path == "" {
			continue
		}
		pat, err := paths.Expand(spec.Path, home, getenv)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(pat) {
			continue
		}
		if strings.ContainsAny(pat, "*?[") {
			matches, _ := filepath.Glob(pat)
			for _, m := range matches {
				add(m)
			}
		} else if _, err := os.Lstat(pat); err == nil {
			add(pat)
		}
	}
	return out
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
