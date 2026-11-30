// Package volume reports disk capacity and, on macOS, APFS container details.
package volume

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
)

// Stats describes the volume holding a path.
type Stats struct {
	Path           string `json:"path"`
	Total          uint64 `json:"total"`
	Free           uint64 `json:"free"`
	Used           uint64 `json:"used"`
	ContainerFree  uint64 `json:"container_free"`
	LocalSnapshots int    `json:"local_snapshots"`
	HasMacInfo     bool   `json:"has_mac_info"`
}

// Get returns statfs numbers for path and, on darwin, APFS container free
// space and the local Time Machine snapshot count. Failures of the macOS
// tools leave HasMacInfo false and are never returned as errors.
func Get(ctx context.Context, r execx.Runner, goos, path string) (Stats, error) {
	total, free, used, err := statfs(path)
	if err != nil {
		return Stats{}, fmt.Errorf("statfs %s: %w", path, err)
	}
	s := Stats{Path: path, Total: total, Free: free, Used: used}
	if goos != "darwin" {
		return s, nil
	}
	mp := mountPoint(path)
	out, err := r.Run(ctx, "diskutil", "info", "-plist", mp)
	if err != nil {
		return s, nil
	}
	keys, err := topLevelIntegers(out)
	if err != nil {
		return s, nil
	}
	snaps, err := r.Run(ctx, "tmutil", "listlocalsnapshots", mp)
	if err != nil {
		return s, nil
	}
	s.ContainerFree = keys["APFSContainerFree"]
	for _, line := range strings.Split(string(snaps), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "com.apple.TimeMachine") {
			s.LocalSnapshots++
		}
	}
	s.HasMacInfo = true
	return s, nil
}

// topLevelIntegers reads the <key>/<integer> pairs of a plist's top-level dict.
func topLevelIntegers(data []byte) (map[string]uint64, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	res := map[string]uint64{}
	depth := 0
	key := ""
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return res, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict", "array":
				depth++
				key = ""
			case "key", "integer":
				var text string
				if err := dec.DecodeElement(&text, &t); err != nil {
					return nil, err
				}
				if depth != 1 {
					continue
				}
				if t.Name.Local == "key" {
					key = text
				} else if key != "" {
					if n, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64); err == nil {
						res[key] = n
					}
					key = ""
				}
			default:
				key = ""
			}
		case xml.EndElement:
			if t.Name.Local == "dict" || t.Name.Local == "array" {
				depth--
			}
		}
	}
}
