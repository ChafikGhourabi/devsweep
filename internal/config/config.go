// Package config loads the devsweep configuration file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

// Config is the user configuration.
type Config struct {
	ProjectRoots       []string `yaml:"project_roots"`
	TrashRetentionDays int      `yaml:"trash_retention_days"`
	StaleDays          int      `yaml:"stale_days"`
	RulesDir           string   `yaml:"rules_dir"`
	Ignore             []string `yaml:"ignore"`
}

const defaultFile = `# devsweep configuration

# Folders scanned for projects. Empty means built-in defaults.
project_roots: []

# Days a trashed item is kept before it may be purged.
trash_retention_days: 30

# Days without modification after which a project is considered stale.
stale_days: 90

# Directory with custom rule files. Empty means <config dir>/rules.
rules_dir: ""

# Paths or patterns to ignore.
ignore: []
`

// Load reads config.yaml in d.Config, creating a commented default if absent.
// Zero values are filled with defaults.
func Load(d paths.Dirs) (Config, error) {
	file := filepath.Join(d.Config, "config.yaml")
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(d.Config, 0o755); err != nil {
			return Config{}, fmt.Errorf("create config dir: %w", err)
		}
		if err := os.WriteFile(file, []byte(defaultFile), 0o644); err != nil {
			return Config{}, fmt.Errorf("write default config: %w", err)
		}
		b = []byte(defaultFile)
	} else if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	// io.EOF means an empty or comment-only document: keep the defaults.
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse %s: %w", file, err)
	}
	for {
		var extra yaml.Node
		err := dec.Decode(&extra)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || !emptyDoc(&extra) {
			return Config{}, fmt.Errorf("%s: only one YAML document is allowed", file)
		}
	}
	if c.TrashRetentionDays < 0 {
		return Config{}, fmt.Errorf("%s: trash_retention_days must not be negative", file)
	}
	if c.StaleDays < 0 {
		return Config{}, fmt.Errorf("%s: stale_days must not be negative", file)
	}
	if c.TrashRetentionDays == 0 {
		c.TrashRetentionDays = 30
	}
	if c.StaleDays == 0 {
		c.StaleDays = 90
	}
	return c, nil
}

// EffectiveRulesDir returns RulesDir or <config dir>/rules when empty.
func (c Config) EffectiveRulesDir(d paths.Dirs) string {
	if c.RulesDir != "" {
		return c.RulesDir
	}
	return filepath.Join(d.Config, "rules")
}

// emptyDoc reports whether n is an empty document (no content, or only a null
// scalar with no text), as left by a trailing "---".
func emptyDoc(n *yaml.Node) bool {
	if n.Kind == 0 {
		return true
	}
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return true
		}
		n = n.Content[0]
	}
	return n.Kind == yaml.ScalarNode && n.Value == "" && n.Tag == "!!null"
}
