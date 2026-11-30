// Package size measures allocated disk usage of directory trees.
package size

import (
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
}

// Result is the outcome of a measurement.
type Result struct {
	Bytes      int64
	Files      int64
	NewestMod  time.Time
	Unreadable []string
}

type walker struct {
	rootDev uint64
	skip    map[string]struct{}
	seen    *InodeSet
	sem     chan struct{}
	wg      sync.WaitGroup

	mu  sync.Mutex
	res Result
}

// Measure returns the allocated size of root (st_blocks*512), counting each
// inode once, never following symlinks and never crossing filesystems. It
// errors only if root itself cannot be stat'ed.
func Measure(root string, opt Options) (Result, error) {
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
		sem:  make(chan struct{}, workers),
	}
	if w.seen == nil {
		w.seen = NewInodeSet()
	}
	for _, p := range opt.Exclude {
		w.skip[filepath.Clean(p)] = struct{}{}
	}
	for _, p := range opt.Skip {
		w.skip[filepath.Clean(p)] = struct{}{}
	}
	_, w.rootDev, _, _, _ = statInfo(fi)

	if !fi.IsDir() {
		w.account(fi)
		return w.res, nil
	}
	w.wg.Add(1)
	w.walkDir(abs, fi)
	w.wg.Wait()
	return w.res, nil
}

// account adds one non-directory entry to the result, honoring the seen set.
func (w *walker) account(fi fs.FileInfo) {
	bytes, dev, ino, nlink, ok := statInfo(fi)
	if ok && nlink > 1 && !w.seen.add(dev, ino) {
		return
	}
	w.mu.Lock()
	w.res.Bytes += bytes
	if fi.Mode().IsRegular() {
		w.res.Files++
		if m := fi.ModTime(); m.After(w.res.NewestMod) {
			w.res.NewestMod = m
		}
	}
	w.mu.Unlock()
}

// walkDir counts dir's own blocks and its entries, then recurses into
// subdirectories concurrently. The caller must have called wg.Add(1).
func (w *walker) walkDir(dir string, fi fs.FileInfo) {
	defer w.wg.Done()
	if _, skipped := w.skip[dir]; skipped {
		return
	}
	bytes, dev, _, _, ok := statInfo(fi)
	if ok && dev != w.rootDev {
		return
	}

	w.sem <- struct{}{}
	entries, err := os.ReadDir(dir)
	var subdirs []string
	var subInfos []fs.FileInfo
	var files []fs.FileInfo
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		efi, lerr := os.Lstat(p)
		if lerr != nil {
			continue
		}
		if efi.IsDir() {
			subdirs = append(subdirs, p)
			subInfos = append(subInfos, efi)
		} else {
			files = append(files, efi)
		}
	}
	<-w.sem

	w.mu.Lock()
	w.res.Bytes += bytes
	if err != nil {
		w.res.Unreadable = append(w.res.Unreadable, dir)
	}
	w.mu.Unlock()
	for _, f := range files {
		w.account(f)
	}
	for i, p := range subdirs {
		w.wg.Add(1)
		go w.walkDir(p, subInfos[i])
	}
}
