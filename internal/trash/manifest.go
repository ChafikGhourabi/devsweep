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
	// State is "pending" while the paths are being moved in and "complete"
	// after; an empty state (older manifests) counts as complete.
	State string `json:"state"`
}

const (
	statePending  = "pending"
	stateComplete = "complete"
	manifestTmp   = ".manifest.tmp"
)

// Info is a listed entry.
type Info struct {
	Manifest
	Dir     string
	SizeNow int64
	Pending bool // the move did not finish; restore recovers what is there
}

func noEntry(id string) error { return errors.New("no such trash entry: " + id) }

// writeManifest atomically writes dir/manifest.json (0600): a temp file in dir,
// fsync, rename over the manifest, fsync of dir.
func writeManifest(dir string, m Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, manifestTmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, manifestName)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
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
	if m.State != "" && m.State != statePending && m.State != stateComplete {
		return Manifest{}, fmt.Errorf("bad manifest in %s: state %q", dir, m.State)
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
