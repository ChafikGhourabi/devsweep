package rules

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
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
// err is file-level (syntax error, unusable top level). Each rule is checked
// and decoded on its own; failures go into bad.
func parse(data []byte) (rs []Rule, bad []error, err error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	for {
		var extra yaml.Node
		err := dec.Decode(&extra)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		if !emptyDoc(&extra) {
			return nil, nil, errors.New("only one YAML document is allowed")
		}
	}
	if root.Kind == 0 || len(root.Content) == 0 {
		return nil, nil, nil
	}
	doc := root.Content[0]
	var nodes []*yaml.Node
	switch doc.Kind {
	case yaml.SequenceNode:
		nodes = doc.Content
	case yaml.MappingNode:
		nodes = []*yaml.Node{doc}
	default:
		return nil, nil, fmt.Errorf("expected a rule or a list of rules")
	}
	for i, n := range nodes {
		var r Rule
		var rerr error
		if n.Kind != yaml.MappingNode {
			rerr = fmt.Errorf("expected a rule mapping")
		} else if rerr = checkFields(n); rerr == nil {
			rerr = n.Decode(&r)
		}
		if rerr != nil {
			bad = append(bad, fmt.Errorf("%s: %w", ruleLabel(n, i), rerr))
			continue
		}
		rs = append(rs, r)
	}
	return rs, bad, nil
}

// ruleLabel names a rule by its id, or by 1-based position when it has none.
func ruleLabel(n *yaml.Node, i int) string {
	if n.Kind == yaml.MappingNode {
		for j := 0; j+1 < len(n.Content); j += 2 {
			if n.Content[j].Value == "id" && n.Content[j+1].Kind == yaml.ScalarNode && n.Content[j+1].Value != "" {
				return fmt.Sprintf("rule %q", n.Content[j+1].Value)
			}
		}
	}
	return fmt.Sprintf("rule #%d", i+1)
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
		rs, bad, err := parse(data)
		if err != nil {
			return nil, fmt.Errorf("builtin/%s: %w", e.Name(), err)
		}
		if len(bad) > 0 {
			return nil, fmt.Errorf("builtin/%s: %w", e.Name(), bad[0])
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
	idx := map[string]int{} // rule id -> index in out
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
		rs, bad, err := parse(data)
		if err != nil {
			warns = append(warns, LoadWarning{File: file, Err: err.Error()})
			continue
		}
		for _, b := range bad {
			warns = append(warns, LoadWarning{File: file, Err: b.Error()})
		}
		for _, r := range rs {
			if err := r.Validate(); err != nil {
				warns = append(warns, LoadWarning{File: file, Err: fmt.Sprintf("rule %q: %v", r.ID, err)})
				continue
			}
			r.Source = file
			if j, ok := idx[r.ID]; ok {
				warns = append(warns, LoadWarning{File: out[j].Source, Err: fmt.Sprintf("rule %q: replaced by duplicate in %s", r.ID, file)})
				out[j] = r
				continue
			}
			idx[r.ID] = len(out)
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
