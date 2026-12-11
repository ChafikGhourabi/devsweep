package clean

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

// beforeDescend is a test hook called with a directory's path just before it
// is opened.
var beforeDescend func(path string)

// RemoveOptions configure Remove.
type RemoveOptions struct {
	Device func(fs.FileInfo) (uint64, bool) // nil: the device from the entry's own stat
	Allow  []string                         // roots Remove may act under (the engine passes [Env.Home]); empty refuses everything
}

// RemoveResult counts what Remove did. Err is the first remove error.
type RemoveResult struct {
	Removed, Kept int
	Err           error
}

const openDir = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// Remove deletes the measured set under c.Resolved: everything except the
// excluded entries, entries on another device (mount points) and the
// ancestors of kept entries. It walks relative to open directory descriptors
// (openat, fstatat, unlinkat), never follows symlinks and never uses
// os.RemoveAll, so a directory swapped mid-walk cannot redirect it.
func Remove(c Checked, opt RemoveOptions) RemoveResult {
	if c.Gone {
		return RemoveResult{}
	}
	if !allowed(c.Resolved, opt.Allow) {
		return RemoveResult{Err: errors.New("refusing to remove outside allowed roots: " + c.Resolved)}
	}
	root := filepath.Clean(c.Resolved)
	parent, name := filepath.Dir(root), filepath.Base(root)
	w := &remover{hook: opt.Device, excl: map[string]bool{}}
	for _, e := range c.Exclude {
		w.excl[filepath.Clean(e)] = true
		// Backstop: an exclusion spelled through a symlink is also matched by
		// identity, so the entry is kept under any name it is reached by.
		var xst unix.Stat_t
		if unix.Stat(filepath.Clean(e), &xst) == nil {
			w.exclIno = append(w.exclIno, &xst)
		}
	}
	pfi, err := os.Lstat(parent)
	if err != nil {
		return RemoveResult{Kept: 1, Err: err}
	}
	pfd, err := unix.Open(parent, openDir, 0)
	if err != nil {
		return RemoveResult{Kept: 1, Err: &fs.PathError{Op: "open", Path: parent, Err: err}}
	}
	defer func() { _ = unix.Close(pfd) }()
	var pst unix.Stat_t
	if err := unix.Fstat(pfd, &pst); err != nil {
		return RemoveResult{Kept: 1, Err: &fs.PathError{Op: "fstat", Path: parent, Err: err}}
	}
	if sys, ok := pfi.Sys().(*syscall.Stat_t); !ok || uint64(sys.Dev) != uint64(pst.Dev) || uint64(sys.Ino) != uint64(pst.Ino) {
		return RemoveResult{Kept: 1, Err: errors.New("changed during removal: " + parent)}
	}
	var st unix.Stat_t
	if err := unix.Fstatat(pfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return RemoveResult{}
		}
		return RemoveResult{Kept: 1, Err: &fs.PathError{Op: "fstatat", Path: root, Err: err}}
	}
	w.rootReal = uint64(st.Dev)
	pd, ok := w.dirDev(pfd, filepath.Base(parent), &pst)
	if !ok {
		return RemoveResult{Kept: 1, Err: errors.New("could not check device: " + root)}
	}
	w.parentDev = pd
	top := &dirCtx{fd: pfd, path: parent, fixed: true}
	w.entry(top, name, &st)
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

// dirCtx is an open directory being emptied. fixed marks a directory that must
// never be chmodded (the item root's parent).
type dirCtx struct {
	fd      int
	path    string
	orig    uint32 // permission bits when opened
	changed bool   // made owner-writable by us; restore when kept
	fixed   bool
}

type remover struct {
	hook      func(fs.FileInfo) (uint64, bool)
	rootReal  uint64 // device of the root from its own stat
	rootDev   uint64 // device of the root as the hook (if any) sees it
	parentDev uint64
	excl      map[string]bool
	exclIno   []*unix.Stat_t // identities of the resolved exclusions
	removed   int
	kept      int
	err       error
}

func (w *remover) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// keep records an error and counts a kept entry.
func (w *remover) keep(err error) bool {
	if err != nil {
		w.fail(err)
	}
	w.kept++
	return true
}

// dirDev returns the device of an open directory.
func (w *remover) dirDev(fd int, name string, st *unix.Stat_t) (uint64, bool) {
	if w.hook == nil {
		return uint64(st.Dev), true
	}
	n, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return 0, false
	}
	f := os.NewFile(uintptr(n), name)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, false
	}
	return w.hook(fi)
}

func (w *remover) isExcludedInode(st *unix.Stat_t) bool {
	for _, x := range w.exclIno {
		if sameInode(x, st) {
			return true
		}
	}
	return false
}

func isDir(st *unix.Stat_t) bool { return uint32(st.Mode)&unix.S_IFMT == unix.S_IFDIR }

func sameInode(a, b *unix.Stat_t) bool {
	return uint64(a.Dev) == uint64(b.Dev) && uint64(a.Ino) == uint64(b.Ino)
}

// entry removes name (already stat'ed as st) inside parent and reports whether
// anything of it was kept.
func (w *remover) entry(parent *dirCtx, name string, st *unix.Stat_t) bool {
	p := filepath.Join(parent.path, name)
	if w.excl[p] || w.isExcludedInode(st) {
		w.kept++
		return true
	}
	if !isDir(st) {
		if uint64(st.Dev) != w.rootReal {
			return w.keep(nil)
		}
		return w.unlink(parent, name, 0, p)
	}
	if beforeDescend != nil {
		beforeDescend(p)
	}
	fd, err := unix.Openat(parent.fd, name, openDir, 0)
	chmodded := false
	if errors.Is(err, unix.EACCES) {
		// unreadable directory: make it accessible without following links
		if unix.Fchmodat(parent.fd, name, 0o700, unix.AT_SYMLINK_NOFOLLOW) == nil {
			chmodded = true
			fd, err = unix.Openat(parent.fd, name, openDir, 0)
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, unix.ENOENT):
			return false
		case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
			return w.keep(errors.New("changed during removal: " + p))
		}
		return w.keep(&fs.PathError{Op: "open", Path: p, Err: err})
	}
	defer func() { _ = unix.Close(fd) }()
	d := &dirCtx{fd: fd, path: p, orig: uint32(st.Mode) & 0o7777, changed: chmodded}
	restore := func() {
		if d.changed {
			_ = unix.Fchmod(fd, d.orig)
		}
	}
	var nst unix.Stat_t
	if err := unix.Fstat(fd, &nst); err != nil {
		restore()
		return w.keep(&fs.PathError{Op: "fstat", Path: p, Err: err})
	}
	if !sameInode(st, &nst) {
		restore()
		return w.keep(errors.New("changed during removal: " + p))
	}
	dev, ok := w.dirDev(fd, name, &nst)
	if !ok {
		restore()
		return w.keep(errors.New("could not check device: " + p))
	}
	if parent.fixed { // the item root
		w.rootDev = dev
		if dev != w.parentDev {
			restore()
			return w.keep(errors.New("is a mount point: " + p))
		}
	} else if dev != w.rootDev {
		restore()
		return w.keep(nil)
	}
	names, err := readNames(fd)
	if errors.Is(err, unix.EACCES) || errors.Is(err, fs.ErrPermission) {
		if unix.Fchmod(fd, 0o700) == nil {
			d.changed = true
			names, err = readNames(fd)
		}
	}
	if err != nil {
		restore()
		return w.keep(&fs.PathError{Op: "readdir", Path: p, Err: err})
	}
	kept := false
	for _, n := range names {
		var cst unix.Stat_t
		if err := unix.Fstatat(fd, n, &cst, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			w.keep(&fs.PathError{Op: "fstatat", Path: filepath.Join(p, n), Err: err})
			kept = true
			continue
		}
		if w.entry(d, n, &cst) {
			kept = true
		}
	}
	if kept {
		restore()
		return true
	}
	if w.unlink(parent, name, unix.AT_REMOVEDIR, p) {
		restore()
		return true
	}
	return false
}

// unlink removes name from parent. On EACCES (only) it makes the parent
// owner-writable once and retries. It reports whether the entry was kept.
func (w *remover) unlink(parent *dirCtx, name string, flags int, p string) bool {
	err := unix.Unlinkat(parent.fd, name, flags)
	if errors.Is(err, unix.EACCES) && !parent.fixed && !parent.changed {
		if unix.Fchmod(parent.fd, 0o700) == nil {
			parent.changed = true
			err = unix.Unlinkat(parent.fd, name, flags)
		}
	}
	switch {
	case err == nil:
		w.removed++
		return false
	case errors.Is(err, unix.ENOENT):
		return false
	}
	return w.keep(fmt.Errorf("remove %s: %w", p, err))
}

func readNames(fd int) ([]string, error) {
	n, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(n), "dir")
	defer f.Close()
	return f.Readdirnames(-1)
}
