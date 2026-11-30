// Package scan measures the largest folders under a root.
package scan

import (
	"context"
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

// Run walks Root once, then keeps the Limit largest children of Root and,
// recursively, of each kept directory until Depth. Top is depth-first,
// largest first.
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
	res, err := size.Measure(o.Root, size.Options{
		Skip: o.Skip, Breakdown: o.Depth, Seen: size.NewInodeSet(),
	})
	if err != nil {
		return Report{}, err
	}
	children := map[string][]Entry{}
	for p, b := range res.Dirs {
		parent := filepath.Dir(p)
		children[parent] = append(children[parent], Entry{Path: p, Bytes: b})
	}
	rep := Report{Volume: vol, Top: []Entry{}, Unreadable: []string{}}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		kids := children[dir]
		sort.Slice(kids, func(i, j int) bool {
			if kids[i].Bytes != kids[j].Bytes {
				return kids[i].Bytes > kids[j].Bytes
			}
			return kids[i].Path < kids[j].Path
		})
		if len(kids) > o.Limit {
			kids = kids[:o.Limit]
		}
		for _, k := range kids {
			k.Depth = depth
			rep.Top = append(rep.Top, k)
			walk(k.Path, depth+1)
		}
	}
	walk(filepath.Clean(o.Root), 0)
	seen := map[string]bool{}
	for _, u := range res.Unreadable {
		if !seen[u] {
			seen[u] = true
			rep.Unreadable = append(rep.Unreadable, u)
		}
	}
	sort.Strings(rep.Unreadable)
	return rep, nil
}
