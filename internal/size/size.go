// Package size measures allocated disk usage of directory trees.
package size

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

type inodeKey struct{ dev, ino uint64 }

// InodeSet is a goroutine-safe set of {device, inode} pairs.
type InodeSet struct {
	mu sync.Mutex
	m  map[inodeKey]struct{}
}

// NewInodeSet returns an empty set.
func NewInodeSet() *InodeSet {
	return &InodeSet{m: make(map[inodeKey]struct{})}
}

// add inserts the key and reports whether it was newly added.
func (s *InodeSet) add(dev, ino uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := inodeKey{dev, ino}
	if _, ok := s.m[k]; ok {
		return false
	}
	s.m[k] = struct{}{}
	return true
}

// Options configures Measure.
type Options struct {
	// Exclude lists absolute directory paths whose subtrees are not counted.
	Exclude []string
	// Skip lists absolute directory paths that are never entered.
	Skip []string
	// Seen is the shared inode set; nil means a private set.
	Seen *InodeSet
	// Workers bounds concurrent directory reads; 0 means NumCPU*2.
	Workers int
	// Breakdown, when > 0, fills Result.Dirs for directories up to this
	// depth below root (root is depth 0), in the same single walk.
	Breakdown int
}

// Result is the outcome of a measurement.
type Result struct {
	Bytes      int64
	Files      int64
	NewestMod  time.Time
	Unreadable []string
	// Dirs holds, when Options.Breakdown > 0, the total allocated bytes of
	// every directory at relative depth 1..Breakdown (whole subtree, same
	// rules as Bytes) plus regular files and symlinks directly under root.
	Dirs map[string]int64
}

// item is a queued directory with the breakdown entries it contributes to.
type item struct {
	path  string
	own   int64    // the directory's own blocks, attributed to its chain
	chain []string // breakdown paths (depth 1..min(depth,Breakdown)) to credit
}

type walker struct {
	rootDev uint64
	skip    map[string]struct{}
	skipFi  []fs.FileInfo // identity of Options.Skip entries that exist
	seen    *InodeSet

	mu      sync.Mutex
	cond    *sync.Cond
	stack   []item // pending directories (LIFO keeps the frontier small)
	pending int    // queued + in-progress directories
	res     Result
	bd      int
}

// Measure returns the allocated size of root (st_blocks*512), counting each
// inode once, never following symlinks and never crossing filesystems. It
// errors if root itself cannot be stat'ed, or with ctx.Err() when ctx is
// done by the time the walk ends.
func Measure(ctx context.Context, root string, opt Options) (Result, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return Result{}, err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return Result{}, err
	}
	workers := opt.Workers
	if workers <= 0 {
		workers = runtime.NumCPU() * 2
	}
	w := &walker{
		skip: make(map[string]struct{}, len(opt.Exclude)+len(opt.Skip)),
		seen: opt.Seen,
		bd:   opt.Breakdown,
	}
	w.cond = sync.NewCond(&w.mu)
	if w.seen == nil {
		w.seen = NewInodeSet()
	}
	for _, p := range opt.Exclude {
		w.skip[filepath.Clean(p)] = struct{}{}
	}
	for _, p := range opt.Skip {
		w.skip[filepath.Clean(p)] = struct{}{}
	}
	w.skipFi = statSkips(opt.Skip)
	_, w.rootDev, _, _, _ = statInfo(fi)
	if w.bd > 0 {
		w.res.Dirs = map[string]int64{}
	}

	if !fi.IsDir() {
		var t total
		w.account(&t, fi)
		w.merge(&t)
		return w.res, nil
	}
	var t total
	if !w.admit(&t, abs, fi) {
		return w.res, nil
	}
	w.merge(&t)
	w.stack = append(w.stack, item{path: abs})
	w.pending = 1

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.worker(ctx)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return w.res, nil
}

// total is a per-directory accumulator merged into the result once.
type total struct {
	bytes      int64
	files      int64
	newest     time.Time
	unreadable []string
	subdirs    []item
	local      int64 // bytes of non-directory entries directly in the dir
	rootFiles  map[string]int64
}

func (w *walker) merge(t *total) {
	w.mu.Lock()
	w.res.Bytes += t.bytes
	w.res.Files += t.files
	if t.newest.After(w.res.NewestMod) {
		w.res.NewestMod = t.newest
	}
	w.res.Unreadable = append(w.res.Unreadable, t.unreadable...)
	w.mu.Unlock()
}

// admit decides whether directory dir should be entered, adding its own
// blocks to t when it is.
func (w *walker) admit(t *total, dir string, fi fs.FileInfo) bool {
	if _, skipped := w.skip[dir]; skipped || sameAsAny(fi, w.skipFi) {
		return false
	}
	bytes, dev, _, _, ok := statInfo(fi)
	if ok && dev != w.rootDev {
		return false
	}
	t.bytes += bytes
	return true
}

// account adds one non-directory entry to t, honoring the seen set.
func (w *walker) account(t *total, fi fs.FileInfo) int64 {
	bytes, dev, ino, nlink, ok := statInfo(fi)
	if ok && nlink > 1 && !w.seen.add(dev, ino) {
		return 0
	}
	t.bytes += bytes
	if fi.Mode().IsRegular() {
		t.files++
		if m := fi.ModTime(); m.After(t.newest) {
			t.newest = m
		}
	}
	return bytes
}

func (w *walker) worker(ctx context.Context) {
	for {
		w.mu.Lock()
		for len(w.stack) == 0 && w.pending > 0 {
			w.cond.Wait()
		}
		if w.pending == 0 {
			w.mu.Unlock()
			return
		}
		it := w.stack[len(w.stack)-1]
		w.stack = w.stack[:len(w.stack)-1]
		w.mu.Unlock()

		var t total
		if ctx.Err() == nil {
			w.scan(&t, it)
		}

		w.mu.Lock()
		w.res.Bytes += t.bytes
		w.res.Files += t.files
		if t.newest.After(w.res.NewestMod) {
			w.res.NewestMod = t.newest
		}
		w.res.Unreadable = append(w.res.Unreadable, t.unreadable...)
		if w.bd > 0 {
			c := it.own + t.local
			for _, p := range it.chain {
				w.res.Dirs[p] += c
			}
			for p, b := range t.rootFiles {
				w.res.Dirs[p] += b
			}
		}
		w.stack = append(w.stack, t.subdirs...)
		w.pending += len(t.subdirs) - 1
		w.cond.Broadcast()
		w.mu.Unlock()
	}
}

// scan reads dir in batches, accounting entries inline into t and recording
// admissible subdirectories in t.subdirs.
func (w *walker) scan(t *total, it item) {
	dir := it.path
	f, err := os.Open(dir)
	if err != nil {
		t.unreadable = append(t.unreadable, dir)
		return
	}
	defer f.Close()
	bad := false
	for {
		entries, err := f.ReadDir(256)
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			efi, lerr := os.Lstat(p)
			if lerr != nil {
				if !errors.Is(lerr, os.ErrNotExist) {
					bad = true
				}
				continue
			}
			if efi.IsDir() {
				before := t.bytes
				if w.admit(t, p, efi) {
					child := item{path: p, own: t.bytes - before, chain: it.chain}
					if w.bd > 0 && len(it.chain) < w.bd {
						child.chain = append(append([]string(nil), it.chain...), p)
					}
					t.subdirs = append(t.subdirs, child)
				}
			} else {
				b := w.account(t, efi)
				t.local += b
				if w.bd > 0 && len(it.chain) == 0 {
					if t.rootFiles == nil {
						t.rootFiles = map[string]int64{}
					}
					t.rootFiles[p] += b
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				bad = true
			}
			break
		}
	}
	if bad {
		t.unreadable = append(t.unreadable, dir)
	}
}

// ErrIncomplete is wrapped by Newest when some directory or entry under the
// root could not be read, so the returned time may be too old.
var ErrIncomplete = errors.New("could not read everything")

// Newest returns the newest regular-file mtime under root, never following
// symlinks, never crossing filesystems and never entering skip. It returns
// as soon as it sees an mtime after `after`; a zero `after` disables that
// early exit and scans fully. When something under root cannot be read it
// finishes the walk and returns the newest time seen with an error wrapping
// ErrIncomplete (unless the early exit fired first). A cancelled ctx returns
// ctx.Err().
func Newest(ctx context.Context, root string, skip []string, after time.Time) (time.Time, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return time.Time{}, err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return time.Time{}, err
	}
	skipSet := make(map[string]struct{}, len(skip))
	for _, p := range skip {
		skipSet[filepath.Clean(p)] = struct{}{}
	}
	skipFi := statSkips(skip)
	_, rootDev, _, _, _ := statInfo(fi)
	var newest time.Time
	incomplete := false
	var walk func(dir string) (bool, error)
	walk = func(dir string) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			incomplete = true // keep the entries we did get
		}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			efi, lerr := os.Lstat(p)
			if lerr != nil {
				if !errors.Is(lerr, os.ErrNotExist) {
					incomplete = true
				}
				continue
			}
			if efi.IsDir() {
				if _, skipped := skipSet[p]; skipped || sameAsAny(efi, skipFi) {
					continue
				}
				if _, dev, _, _, ok := statInfo(efi); ok && dev != rootDev {
					continue
				}
				done, err := walk(p)
				if err != nil || done {
					return done, err
				}
				continue
			}
			if efi.Mode().IsRegular() {
				if m := efi.ModTime(); m.After(newest) {
					newest = m
					if !after.IsZero() && m.After(after) {
						return true, nil
					}
				}
			}
		}
		return false, nil
	}
	if !fi.IsDir() {
		if fi.Mode().IsRegular() {
			return fi.ModTime(), nil
		}
		return time.Time{}, fmt.Errorf("%s: %w", abs, ErrIncomplete)
	}
	if _, skipped := skipSet[abs]; skipped || sameAsAny(fi, skipFi) {
		return time.Time{}, nil
	}
	done, err := walk(abs)
	if err != nil {
		return time.Time{}, err
	}
	if incomplete && !done {
		return newest, fmt.Errorf("%s: %w", abs, ErrIncomplete)
	}
	return newest, nil
}

// statSkips stats the skip entries that exist, so a directory can be skipped
// by file identity (another spelling of the same directory) as well as by name.
func statSkips(skip []string) []fs.FileInfo {
	var out []fs.FileInfo
	for _, p := range skip {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			out = append(out, fi)
		}
	}
	return out
}

func sameAsAny(fi fs.FileInfo, set []fs.FileInfo) bool {
	for _, o := range set {
		if os.SameFile(fi, o) {
			return true
		}
	}
	return false
}
