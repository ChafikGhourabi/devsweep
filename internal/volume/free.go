package volume

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ChafikGhourabi/devsweep/internal/size"
)

// Probe is one free-space sample for a device.
type Probe struct {
	Path string
	Dev  uint64
	Free uint64
}

// Sample returns one probe per distinct device among ps. A missing path is
// probed through its nearest existing ancestor.
func Sample(ps []string) ([]Probe, error) {
	var out []Probe
	seen := map[uint64]bool{}
	for _, p := range ps {
		p = filepath.Clean(p)
		for {
			fi, err := os.Stat(p) // follows links, like statfs; a dangling link falls to its parent
			if err == nil {
				dev, ok := size.Device(fi)
				if !ok {
					return nil, fmt.Errorf("volume: no device id for %s", p)
				}
				if !seen[dev] {
					_, free, _, err := statfs(p)
					if err != nil {
						return nil, fmt.Errorf("volume: %w", err)
					}
					seen[dev] = true
					out = append(out, Probe{Path: p, Dev: dev, Free: free})
				}
				break
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("volume: %w", err)
			}
			parent := filepath.Dir(p)
			if parent == p {
				return nil, fmt.Errorf("volume: no existing ancestor of %s", p)
			}
			p = parent
		}
	}
	return out, nil
}

// Freed sums after.Free-before.Free over devices present in both, never negative overall.
func Freed(before, after []Probe) int64 {
	b := map[uint64]uint64{}
	for _, p := range before {
		b[p.Dev] = p.Free
	}
	var sum int64
	for _, a := range after {
		if f, ok := b[a.Dev]; ok {
			sum += int64(a.Free) - int64(f)
		}
	}
	if sum < 0 {
		return 0
	}
	return sum
}
