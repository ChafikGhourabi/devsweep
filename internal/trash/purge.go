package trash

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// Purge permanently deletes the named entries. Entries that fail an identity
// check are skipped with an error; the rest are still purged.
func (s *Store) Purge(_ context.Context, ids []string) (int, int64, error) {
	var targets []Info
	var errs []error
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		dir, _, err := s.findEntryLoose(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		targets = append(targets, Info{Manifest: Manifest{ID: id}, Dir: dir})
	}
	purged, freed, err := s.purgeDirs(targets)
	errs = append(errs, err)
	return len(purged), freed, errors.Join(errs...)
}

// PurgeOlderThan purges entries created more than days days ago and returns
// their ids.
func (s *Store) PurgeOlderThan(_ context.Context, days int) ([]string, int64, error) {
	if days <= 0 {
		return nil, 0, errors.New("older-than must be at least 1 day")
	}
	if _, err := s.safeRoots(); err != nil {
		return nil, 0, err
	}
	if days > 3_650_000 { // ten thousand years: nothing is that old, and AddDate would overflow
		return nil, 0, nil
	}
	cutoff := s.now().AddDate(0, 0, -days)
	all, err := s.entries()
	if err != nil {
		return nil, 0, err
	}
	var targets []Info
	for _, e := range all {
		if e.Created.Before(cutoff) {
			targets = append(targets, e)
		}
	}
	return s.purgeDirs(targets)
}

// Expired returns the ids of entries created more than days days ago, the
// ones PurgeOlderThan(days) would purge, without touching anything.
func (s *Store) Expired(days int) ([]string, error) {
	if days <= 0 {
		return nil, errors.New("older-than must be at least 1 day")
	}
	if _, err := s.safeRoots(); err != nil {
		return nil, err
	}
	if days > 3_650_000 {
		return nil, nil
	}
	cutoff := s.now().AddDate(0, 0, -days)
	all, err := s.entries()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range all {
		if e.Created.Before(cutoff) {
			ids = append(ids, e.ID)
		}
	}
	return ids, nil
}

// PurgeExpired is PurgeOlderThan(retentionDays).
func (s *Store) PurgeExpired(ctx context.Context, retentionDays int) ([]string, int64, error) {
	return s.PurgeOlderThan(ctx, retentionDays)
}

// findEntryLoose finds id's directory in the known roots without requiring a
// real directory, so that Purge can report a symlink or a bad entry by name.
func (s *Store) findEntryLoose(id string) (dir, root string, err error) {
	if !idPattern.MatchString(id) {
		return "", "", noEntry(id)
	}
	roots, err := s.safeRoots()
	if err != nil {
		return "", "", err
	}
	for _, r := range roots {
		d := filepath.Join(r, id)
		if _, err := os.Lstat(d); err == nil {
			return d, r, nil
		}
	}
	return "", "", noEntry(id)
}

// checkIdentity verifies dir is a real directory that is a direct child of a
// known root, named like an id, with a manifest that parses.
func (s *Store) checkIdentity(dir string) error {
	id := filepath.Base(dir)
	if !idPattern.MatchString(id) {
		return noEntry(id)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("not a real directory, skipped: %s", dir)
	}
	parent, err := os.Lstat(filepath.Dir(dir))
	if err != nil {
		return err
	}
	roots, err := s.safeRoots()
	if err != nil {
		return err
	}
	ok := false
	for _, r := range roots {
		if rfi, err := os.Lstat(r); err == nil && rfi.IsDir() && os.SameFile(rfi, parent) {
			ok = true
			break
		}
	}
	if !ok {
		return fmt.Errorf("not inside a trash root, skipped: %s", dir)
	}
	if _, err := readManifest(dir, id); err != nil {
		return fmt.Errorf("no readable manifest, skipped: %s: %w", dir, err)
	}
	return nil
}

func (s *Store) purgeDirs(targets []Info) ([]string, int64, error) {
	var purged []string
	var errs []error
	var roots []string
	for _, t := range targets {
		if r := filepath.Dir(t.Dir); !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	before := s.freeBy(roots)
	for _, t := range targets {
		if err := s.checkIdentity(t.Dir); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := removeEntry(t.Dir); err != nil {
			errs = append(errs, err)
			continue
		}
		purged = append(purged, filepath.Base(t.Dir))
	}
	var freed int64
	for dev, a := range s.freeBy(roots) {
		if b, ok := before[dev]; ok && a > b {
			freed += int64(a - b)
		}
	}
	return purged, freed, errors.Join(errs...)
}

// freeBy samples free space once per device among roots.
func (s *Store) freeBy(roots []string) map[uint64]uint64 {
	out := map[uint64]uint64{}
	for _, r := range roots {
		dev, ok := s.device(r)
		if !ok {
			continue
		}
		if _, dup := out[dev]; dup {
			continue
		}
		if free, err := s.freeSpace(r); err == nil {
			out[dev] = free
		}
	}
	return out
}

const openDir = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

func isDirMode(st *unix.Stat_t) bool { return uint32(st.Mode)&unix.S_IFMT == unix.S_IFDIR }

// removeEntry deletes the directory dir and everything in it, relative to open
// directory descriptors: symlinks are never followed and other devices are not
// entered.
func removeEntry(dir string) error {
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	pfd, err := unix.Open(parent, openDir, 0)
	if err != nil {
		return &fs.PathError{Op: "open", Path: parent, Err: err}
	}
	defer func() { _ = unix.Close(pfd) }()
	var st unix.Stat_t
	if err := unix.Fstatat(pfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return &fs.PathError{Op: "fstatat", Path: dir, Err: err}
	}
	if !isDirMode(&st) {
		return errors.New("not a real directory: " + dir)
	}
	if err := emptyAt(pfd, name, &st, uint64(st.Dev), dir); err != nil {
		return err
	}
	if err := unix.Unlinkat(pfd, name, unix.AT_REMOVEDIR); err != nil {
		return &fs.PathError{Op: "remove", Path: dir, Err: err}
	}
	return nil
}

// emptyAt opens name (stat'ed as st) inside pfd and removes its contents.
func emptyAt(pfd int, name string, st *unix.Stat_t, dev uint64, p string) error {
	fd, err := unix.Openat(pfd, name, openDir, 0)
	if errors.Is(err, unix.EACCES) && unix.Fchmodat(pfd, name, 0o700, unix.AT_SYMLINK_NOFOLLOW) == nil {
		fd, err = unix.Openat(pfd, name, openDir, 0)
	}
	if err != nil {
		return &fs.PathError{Op: "open", Path: p, Err: err}
	}
	defer func() { _ = unix.Close(fd) }()
	var nst unix.Stat_t
	if err := unix.Fstat(fd, &nst); err != nil {
		return &fs.PathError{Op: "fstat", Path: p, Err: err}
	}
	if uint64(nst.Dev) != uint64(st.Dev) || uint64(nst.Ino) != uint64(st.Ino) {
		return errors.New("changed during purge: " + p)
	}
	if uint64(nst.Dev) != dev {
		return errors.New("is a mount point: " + p)
	}
	_ = unix.Fchmod(fd, uint32(nst.Mode)&0o7777|0o700) // owner-accessible so entries can be unlinked
	names, err := readNames(fd)
	if err != nil {
		return &fs.PathError{Op: "readdir", Path: p, Err: err}
	}
	var first error
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	for _, n := range names {
		var cst unix.Stat_t
		if err := unix.Fstatat(fd, n, &cst, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if !errors.Is(err, unix.ENOENT) {
				keep(&fs.PathError{Op: "fstatat", Path: filepath.Join(p, n), Err: err})
			}
			continue
		}
		cp := filepath.Join(p, n)
		if !isDirMode(&cst) {
			if err := unix.Unlinkat(fd, n, 0); err != nil && !errors.Is(err, unix.ENOENT) {
				keep(&fs.PathError{Op: "remove", Path: cp, Err: err})
			}
			continue
		}
		if uint64(cst.Dev) != dev {
			keep(errors.New("is a mount point: " + cp))
			continue
		}
		if err := emptyAt(fd, n, &cst, dev, cp); err != nil {
			keep(err)
			continue
		}
		if err := unix.Unlinkat(fd, n, unix.AT_REMOVEDIR); err != nil && !errors.Is(err, unix.ENOENT) {
			keep(&fs.PathError{Op: "remove", Path: cp, Err: err})
		}
	}
	return first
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
