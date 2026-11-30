package rules

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed builtin/*.yaml
var builtinFS embed.FS

// LoadWarning reports a file or rule that was skipped.
type LoadWarning struct {
	File string
	Err  string
}

// parse decodes a file holding either one rule mapping or a list of rules.
func parse(data []byte) ([]Rule, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if root.Kind == 0 || len(root.Content) == 0 {
		return nil, nil
	}
	doc := root.Content[0]
	switch doc.Kind {
	case yaml.SequenceNode:
		var rs []Rule
		return rs, doc.Decode(&rs)
	case yaml.MappingNode:
		var r Rule
		if err := doc.Decode(&r); err != nil {
			return nil, err
		}
		return []Rule{r}, nil
	}
	return nil, fmt.Errorf("expected a rule or a list of rules")
}

// LoadBuiltin loads the embedded rules.
func LoadBuiltin() ([]Rule, error) {
	entries, err := builtinFS.ReadDir("builtin")
	if err != nil {
		return nil, err
	}
	var out []Rule
	for _, e := range entries {
		data, err := builtinFS.ReadFile("builtin/" + e.Name())
		if err != nil {
			return nil, err
		}
		rs, err := parse(data)
		if err != nil {
			return nil, fmt.Errorf("builtin/%s: %w", e.Name(), err)
		}
		for _, r := range rs {
			if err := r.Validate(); err != nil {
				return nil, fmt.Errorf("builtin/%s: rule %q: %w", e.Name(), r.ID, err)
			}
			r.Source = "builtin"
			out = append(out, r)
		}
	}
	return out, nil
}

// LoadDir loads user rules from dir. A missing dir yields nothing; bad files
// or rules become warnings and are skipped.
func LoadDir(dir string) ([]Rule, []LoadWarning, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var out []Rule
	var warns []LoadWarning
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		file := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(file)
		if err != nil {
			warns = append(warns, LoadWarning{File: file, Err: err.Error()})
			continue
		}
		rs, err := parse(data)
		if err != nil {
			warns = append(warns, LoadWarning{File: file, Err: err.Error()})
			continue
		}
		for _, r := range rs {
			if err := r.Validate(); err != nil {
				warns = append(warns, LoadWarning{File: file, Err: fmt.Sprintf("rule %q: %v", r.ID, err)})
				continue
			}
			r.Source = file
			out = append(out, r)
		}
	}
	return out, warns, nil
}

// Merge lets user rules replace builtin rules with the same ID. The result is
// sorted by Category then ID.
func Merge(builtin, user []Rule) []Rule {
	byID := map[string]Rule{}
	for _, r := range builtin {
		byID[r.ID] = r
	}
	for _, r := range user {
		byID[r.ID] = r
	}
	out := make([]Rule, 0, len(byID))
	for _, r := range byID {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].ID < out[j].ID
	})
	return out
}
