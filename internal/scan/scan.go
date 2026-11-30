// Package scan measures the largest folders under a root.
package scan

import (
	"context"
	"os"
	"path/filepath"
	"sort"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/size"
	"github.com/ChafikGhourabi/devsweep/internal/volume"
)

// Options configures Run. Zero Depth means 2 and zero Limit means 15.
type Options struct {
	Root   string
	Depth  int
	Limit  int
	Skip   []string
	Runner execx.Runner
	GOOS   string
}

// Entry is one measured path.
type Entry struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Depth int    `json:"depth"`
}

// Report is the result of a scan.
type Report struct {
	Volume     volume.Stats `json:"volume"`
	Top        []Entry      `json:"top"`
	Unreadable []string     `json:"unreadable"`
}

// DefaultSkip returns the cloud-storage folders that are never walked.
func DefaultSkip(home string) []string {
	return []string{
		filepath.Join(home, "Library", "CloudStorage"),
		filepath.Join(home, "Library", "Mobile Documents"),
	}
}

type scanner struct {
	o      Options
	skip   map[string]bool
	unread map[string]struct{}
	top    []Entry
}

// Run measures each child of o.Root, keeps the Limit largest, and recurses
// into kept directories until Depth. Top is depth-first, largest first.
func Run(ctx context.Context, o Options) (Report, error) {
	if o.Depth <= 0 {
		o.Depth = 2
	}
	if o.Limit <= 0 {
		o.Limit = 15
	}
	vol, err := volume.Get(ctx, o.Runner, o.GOOS, o.Root)
	if err != nil {
		return Report{}, err
	}
	s := &scanner{o: o, skip: map[string]bool{}, unread: map[string]struct{}{}}
	for _, p := range o.Skip {
		s.skip[filepath.Clean(p)] = true
	}
	if err := s.level(ctx, o.Root, 0); err != nil {
		return Report{}, err
	}
	un := make([]string, 0, len(s.unread))
	for p := range s.unread {
		un = append(un, p)
	}
	sort.Strings(un)
	return Report{Volume: vol, Top: s.top, Unreadable: un}, nil
}

type measured struct {
	Entry
	dir bool
}

// level measures the children of dir. Each sibling group gets its own inode
// set: a set shared with the parent's measurement would already hold every
// inode below it and report children as empty.
func (s *scanner) level(ctx context.Context, dir string, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		if depth == 0 {
			return err
		}
		s.unread[dir] = struct{}{}
		return nil
	}
	seen := size.NewInodeSet()
	var kids []measured
	for _, de := range names {
		p := filepath.Join(dir, de.Name())
		if s.skip[p] {
			continue
		}
		res, err := size.Measure(p, size.Options{Skip: s.o.Skip, Seen: seen})
		if err != nil {
			s.unread[p] = struct{}{}
			continue
		}
		for _, u := range res.Unreadable {
			s.unread[u] = struct{}{}
		}
		kids = append(kids, measured{Entry{Path: p, Bytes: res.Bytes, Depth: depth}, de.Type().IsDir()})
	}
	sort.SliceStable(kids, func(i, j int) bool { return kids[i].Bytes > kids[j].Bytes })
	if len(kids) > s.o.Limit {
		kids = kids[:s.o.Limit]
	}
	for _, k := range kids {
		s.top = append(s.top, k.Entry)
		if k.dir && depth+1 < s.o.Depth {
			if err := s.level(ctx, k.Path, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
