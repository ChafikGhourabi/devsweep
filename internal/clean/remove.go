package clean

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/size"
)

// RemoveOptions configure Remove.
type RemoveOptions struct {
	Device func(fs.FileInfo) (uint64, bool) // nil: size.Device
	Allow  []string                         // roots Remove may act under (the engine passes [Env.Home]); empty refuses everything
}

// RemoveResult counts what Remove did. Err is the first remove error.
type RemoveResult struct {
	Removed, Kept int
	Err           error
}

// Remove deletes the measured set under c.Resolved: everything except the
// excluded entries, entries on another device (mount points) and the
// ancestors of kept entries. It never follows symlinks and never uses
// os.RemoveAll.
func Remove(c Checked, opt RemoveOptions) RemoveResult {
	if c.Gone {
		return RemoveResult{}
	}
	if !allowed(c.Resolved, opt.Allow) {
		return RemoveResult{Err: errors.New("refusing to remove outside allowed roots: " + c.Resolved)}
	}
	fi, err := os.Lstat(c.Resolved)
	if errors.Is(err, os.ErrNotExist) {
		return RemoveResult{}
	}
	if err != nil {
		return RemoveResult{Kept: 1, Err: err}
	}
	w := &remover{dev: opt.Device, excl: map[string]bool{}, chmodded: map[string]bool{}}
	if w.dev == nil {
		w.dev = size.Device
	}
	for _, e := range c.Exclude {
		w.excl[filepath.Clean(e)] = true
	}
	w.rootDev, w.rootDevOK = w.dev(fi)
	w.walk(filepath.Clean(c.Resolved), fi, "")
	return RemoveResult{Removed: w.removed, Kept: w.kept, Err: w.err}
}

func allowed(p string, allow []string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	for _, a := range allow {
		if rel, ok := paths.Under(p, a); ok && rel != "." {
			return true
		}
	}
	return false
}

type remover struct {
	dev       func(fs.FileInfo) (uint64, bool)
	rootDev   uint64
	rootDevOK bool
	excl      map[string]bool
	chmodded  map[string]bool
	removed   int
	kept      int
	err       error
}

func (w *remover) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// walk removes p (described by fi) and reports whether anything of it was
// kept. parent is the in-tree directory holding p ("" for the root, whose
// parent is never chmodded).
func (w *remover) walk(p string, fi fs.FileInfo, parent string) bool {
	if w.excl[p] {
		w.kept++
		return true
	}
	if !fi.IsDir() {
		return w.removeOne(p, parent)
	}
	if d, ok := w.dev(fi); ok && w.rootDevOK && d != w.rootDev {
		w.kept++
		return true
	}
	ents, err := os.ReadDir(p)
	if err != nil && errors.Is(err, fs.ErrPermission) && w.chmod(p) {
		ents, err = os.ReadDir(p)
	}
	if err != nil {
		w.fail(err)
		w.kept++
		return true
	}
	kept := false
	for _, e := range ents {
		cp := filepath.Join(p, e.Name())
		cfi, err := os.Lstat(cp)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			w.fail(err)
			w.kept++
			kept = true
			continue
		}
		if w.walk(cp, cfi, p) {
			kept = true
		}
	}
	if kept {
		return true
	}
	return w.removeOne(p, parent)
}

// removeOne removes a file, link or emptied directory. On a permission error
// it makes the in-tree parent writable once and retries.
func (w *remover) removeOne(p, parent string) bool {
	err := os.Remove(p)
	if err != nil && parent != "" && isPerm(err) && w.chmod(parent) {
		err = os.Remove(p)
	}
	if err == nil || errors.Is(err, os.ErrNotExist) {
		w.removed++
		return false
	}
	w.fail(err)
	w.kept++
	return true
}

// chmod gives dir owner rwx, once per directory.
func (w *remover) chmod(dir string) bool {
	if w.chmodded[dir] {
		return false
	}
	w.chmodded[dir] = true
	return os.Chmod(dir, 0o700) == nil
}

func isPerm(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}
