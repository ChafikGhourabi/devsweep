// Package rules models, loads and resolves cleanup rules.
package rules

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Risk classifies how safe it is to delete a rule's paths.
type Risk string

// Risk values.
const (
	Safe   Risk = "safe"
	Review Risk = "review"
	Backup Risk = "backup"
)

// PathSpec locates junk either statically (Path) or via a Command that prints it.
type PathSpec struct {
	Path    string   `yaml:"path"`
	Command []string `yaml:"command"`
	OS      []string `yaml:"os"`
	Key     string   `yaml:"key"`
}

// UnmarshalYAML accepts a plain string or a mapping.
func (p *PathSpec) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		var s string
		if err := n.Decode(&s); err != nil {
			return err
		}
		*p = PathSpec{Path: s}
		return nil
	}
	type plain PathSpec
	var v plain
	if err := n.Decode(&v); err != nil {
		return err
	}
	*p = PathSpec(v)
	return nil
}

// CleanSpec describes the tool's own cleanup command.
type CleanSpec struct {
	Command []string `yaml:"command"`
}

// BusySpec describes what indicates the tool is in use.
type BusySpec struct {
	Processes []string `yaml:"processes"`
	Ports     []int    `yaml:"ports"`
}

// Rule describes where one tool's junk lives.
type Rule struct {
	ID         string     `yaml:"id"`
	Name       string     `yaml:"name"`
	Category   string     `yaml:"category"`
	Platforms  []string   `yaml:"platforms"`
	Risk       Risk       `yaml:"risk"`
	Paths      []PathSpec `yaml:"paths"`
	EachChild  bool       `yaml:"each_child"`
	MinAgeDays int        `yaml:"min_age_days"`
	Clean      CleanSpec  `yaml:"clean"`
	Busy       BusySpec   `yaml:"busy"`
	Notes      string     `yaml:"notes"`
	Source     string     `yaml:"-"`
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Validate checks the rule is well formed.
func (r Rule) Validate() error {
	if !idRe.MatchString(r.ID) {
		return fmt.Errorf("invalid id %q", r.ID)
	}
	if r.Name == "" {
		return errors.New("name is required")
	}
	if r.Category == "" {
		return errors.New("category is required")
	}
	if len(r.Paths) == 0 {
		return errors.New("at least one path is required")
	}
	for i, p := range r.Paths {
		if p.Path == "" && len(p.Command) == 0 {
			return fmt.Errorf("paths[%d]: path or command is required", i)
		}
		if p.Path != "" && !absoluteSpec(p.Path) {
			return fmt.Errorf("path must be absolute or start with ~: %s", p.Path)
		}
	}
	if r.MinAgeDays < 0 {
		return errors.New("min_age_days must not be negative")
	}
	if r.MinAgeDays > 0 && !r.EachChild {
		return errors.New("min_age_days needs each_child")
	}
	if r.EachChild {
		if err := r.validateEachChild(); err != nil {
			return err
		}
	}
	switch r.Risk {
	case Safe, Review, Backup:
	default:
		return fmt.Errorf("invalid risk %q", r.Risk)
	}
	if r.Risk == Backup && len(r.Clean.Command) > 0 {
		return errors.New("backup rules cannot have a clean command")
	}
	for _, p := range r.Platforms {
		if p != "darwin" && p != "linux" {
			return fmt.Errorf("invalid platform %q", p)
		}
	}
	return nil
}

// absoluteSpec reports whether a static path spec will be absolute once "~"
// and variables are expanded: it starts with "/", "$", or is "~" or "~/...".
func absoluteSpec(p string) bool {
	return strings.HasPrefix(p, "/") || strings.HasPrefix(p, "$") || p == "~" || strings.HasPrefix(p, "~/")
}

// AppliesTo reports whether the rule applies on goos; empty Platforms means all.
func (r Rule) AppliesTo(goos string) bool {
	return len(r.Platforms) == 0 || slices.Contains(r.Platforms, goos)
}

// validateEachChild checks the rules specific to each_child: no wildcards, and
// with several paths a unique, well-formed key on every path. Keys depend on
// the declaration only, never on the OS filter.
func (r Rule) validateEachChild() error {
	for i, p := range r.Paths {
		if strings.ContainsAny(p.Path, "*?[") {
			return fmt.Errorf("paths[%d]: each_child paths cannot use wildcards", i)
		}
	}
	if len(r.Paths) < 2 {
		return nil
	}
	keys := map[string]bool{}
	for _, p := range r.Paths {
		if !idRe.MatchString(p.Key) || keys[p.Key] {
			return errors.New("each_child rule with several paths needs a unique key on every path")
		}
		keys[p.Key] = true
	}
	return nil
}
