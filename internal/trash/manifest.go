package trash

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

// Kind says what an entry holds.
type Kind string

// Kind values.
const (
	KindPaths  Kind = "paths"
	KindDocker Kind = "docker-volume"
)

const (
	manifestName = "manifest.json"
	volumesName  = "volumes.json"
	volumeDir    = ".devsweep-trash"
)

var idPattern = regexp.MustCompile(`^\d{8}-\d{6}-\d+$`)

// Moved is one path held by an entry. Stored is its name inside the entry
// directory.
type Moved struct {
	Original string `json:"original"`
	Stored   string `json:"stored"`
}

// DockerInfo describes an exported Docker volume.
type DockerInfo struct {
	Name   string            `json:"name"`
	Driver string            `json:"driver"`
	Labels map[string]string `json:"labels,omitempty"`
}

// Manifest is the manifest.json of a trash entry.
type Manifest struct {
	ID      string      `json:"id"`
	ItemID  string      `json:"item_id"`
	RuleID  string      `json:"rule_id"`
	Name    string      `json:"name"`
	Risk    rules.Risk  `json:"risk"`
	Kind    Kind        `json:"kind"`
	Paths   []Moved     `json:"paths"`
	Docker  *DockerInfo `json:"docker,omitempty"`
	Bytes   int64       `json:"bytes"`
	Created time.Time   `json:"created"`
	Version string      `json:"version"`
}

// Info is a listed entry.
type Info struct {
	Manifest
	Dir     string
	SizeNow int64
}

func noEntry(id string) error { return errors.New("no such trash entry: " + id) }

// writeManifest creates dir/manifest.json (0600), failing if it exists.
func writeManifest(dir string, m Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, manifestName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// readManifest reads the manifest of the entry directory dir named id.
func readManifest(dir, id string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, fmt.Errorf("bad manifest in %s: %w", dir, err)
	}
	if m.ID != id {
		return Manifest{}, fmt.Errorf("bad manifest in %s: id %q", dir, m.ID)
	}
	return m, nil
}

// realDir reports an error unless p is a real directory (not a symlink).
func realDir(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("not a directory: %s", p)
	}
	return nil
}

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
