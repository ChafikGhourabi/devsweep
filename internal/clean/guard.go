package clean

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

// Checked is one audited path after the pre-action re-check.
type Checked struct {
	Path     string   // as audited
	Resolved string   // symlink-resolved; the only path actions use
	Exclude  []string // Item.Exclude entries (always spelled under Path, Task 3), rebased onto Resolved
	Gone     bool     // path no longer exists: "already removed"
}

// CheckPaths re-checks every path of it immediately before acting. The error
// text is the skip reason; the first failure fails the whole item and no
// partial list is returned. protected is devsweep's state dir and trash roots.
func CheckPaths(it audit.Item, home string, protected []string) ([]Checked, error) {
	scope := it.Scope
	if scope == "" {
		scope = home
	}
	out := make([]Checked, 0, len(it.Paths))
	for _, p := range it.Paths {
		c, err := checkPath(p, scope, home, protected, it.Exclude)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func checkPath(p, scope, home string, protected, exclude []string) (Checked, error) {
	if err := checkSafe(p, home, protected); err != nil {
		return Checked{}, err
	}
	c := Checked{Path: p}
	// Every component strictly below the scope, up to the parent, must be a
	// real directory. A path outside the scope has only its final component
	// checked, below.
	if rel, ok := paths.Under(p, scope); ok && rel != "." {
		parts := strings.Split(rel, string(filepath.Separator))
		cur := scope
		for _, part := range parts[:len(parts)-1] {
			cur = filepath.Join(cur, part)
			fi, err := os.Lstat(cur)
			if errors.Is(err, os.ErrNotExist) {
				c.Resolved, c.Gone = p, true
				return c, nil
			}
			if err != nil {
				return Checked{}, fmt.Errorf("cannot check %s: %w", p, err)
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return Checked{}, fmt.Errorf("path goes through a symlink: %s", cur)
			}
		}
	}
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		c.Resolved, c.Gone = p, true
		return c, nil
	}
	if err != nil {
		return Checked{}, fmt.Errorf("cannot check %s: %w", p, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return Checked{}, fmt.Errorf("is a symlink: %s", p)
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return Checked{}, fmt.Errorf("cannot check %s: %w", p, err)
	}
	if err := checkSafe(r, home, protected); err != nil {
		return Checked{}, err
	}
	c.Resolved = r
	c.Exclude = make([]string, 0, len(exclude))
	for _, e := range exclude {
		if _, under := paths.Under(e, p); !under {
			continue // belongs to another path of the item
		}
		re, ok := rebase(e, p, r)
		if !ok {
			return Checked{}, fmt.Errorf("unsafe path: %s (exclusion %s cannot be rebased)", r, e)
		}
		c.Exclude = addExclusion(c.Exclude, re)
		// Also protect the entry under every other spelling it can take
		// (through a symlink inside the item) that lies below the resolved root.
		for _, f := range paths.Forms(re) {
			if rel, ok := lexUnder(f, r); ok {
				c.Exclude = addExclusion(c.Exclude, filepath.Join(r, rel))
			}
		}
	}
	return c, nil
}

// checkSafe runs paths.CheckTarget and the devsweep-state comparison.
func checkSafe(p, home string, protected []string) error {
	if err := paths.CheckTarget(p, home); err != nil {
		return fmt.Errorf("unsafe path: %s (%w)", p, err)
	}
	for _, d := range protected {
		_, inside := paths.Under(p, d)
		_, contains := paths.Under(d, p)
		if inside || contains {
			return fmt.Errorf("unsafe path: %s (devsweep state)", p)
		}
	}
	return nil
}

// rebase respells e, an entry under from, as the same entry under to.
func rebase(e, from, to string) (string, bool) {
	e, from = filepath.Clean(e), filepath.Clean(from)
	if e == from {
		return to, true
	}
	if rest, ok := strings.CutPrefix(e, from+string(filepath.Separator)); ok {
		return filepath.Join(to, rest), true
	}
	if rel, ok := paths.Under(e, from); ok {
		return filepath.Join(to, rel), true
	}
	return "", false
}

func addExclusion(list []string, e string) []string {
	if slices.Contains(list, e) {
		return list
	}
	return append(list, e)
}

// lexUnder reports whether p lies strictly below dir by spelling alone.
func lexUnder(p, dir string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}
