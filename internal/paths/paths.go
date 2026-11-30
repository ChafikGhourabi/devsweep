// Package paths resolves devsweep directories and expands path strings.
package paths

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Dirs holds the resolved directories.
type Dirs struct{ Home, Config, State string }

// DefaultDirs resolves home, config and state directories using getenv.
func DefaultDirs(getenv func(string) string) (Dirs, error) {
	home := getenv("HOME")
	if home == "" {
		return Dirs{}, errors.New("HOME is not set")
	}
	cfg := getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	st := getenv("XDG_STATE_HOME")
	if st == "" {
		st = filepath.Join(home, ".local", "state")
	}
	return Dirs{Home: home, Config: filepath.Join(cfg, "devsweep"), State: filepath.Join(st, "devsweep")}, nil
}

// Expand expands a leading "~/" (or "~") and $VAR / ${VAR} references.
func Expand(p, home string, getenv func(string) string) string {
	if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") {
		p = home + p[1:]
	}
	return os.Expand(p, getenv)
}
