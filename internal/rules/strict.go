package rules

import (
	"fmt"
	"reflect"

	"gopkg.in/yaml.v3"
)

// yamlKeys returns the yaml tag names of struct type t, skipping "-".
func yamlKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("yaml")
		name := tag
		for j := 0; j < len(tag); j++ {
			if tag[j] == ',' {
				name = tag[:j]
				break
			}
		}
		if name == "" || name == "-" {
			continue
		}
		keys[name] = true
	}
	return keys
}

var (
	ruleKeys  = yamlKeys(reflect.TypeOf(Rule{}))
	pathKeys  = yamlKeys(reflect.TypeOf(PathSpec{}))
	cleanKeys = yamlKeys(reflect.TypeOf(CleanSpec{}))
	busyKeys  = yamlKeys(reflect.TypeOf(BusySpec{}))
)

// deref follows YAML aliases, which Decode follows too.
func deref(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// checkMapping returns the first key of mapping n that is not in known.
// A nested mapping is checked by nested when its key is reached.
func checkMapping(n *yaml.Node, known map[string]bool, nested func(key string, v *yaml.Node) error) error {
	n = deref(n)
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if !known[k.Value] {
			return fmt.Errorf("unknown field %q (line %d)", k.Value, k.Line)
		}
		if nested != nil {
			if err := nested(k.Value, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkFields checks one rule's mapping node for unknown keys, in document
// order, returning the first one found.
func checkFields(n *yaml.Node) error {
	return checkMapping(n, ruleKeys, func(key string, v *yaml.Node) error {
		switch key {
		case "paths":
			v = deref(v)
			if v.Kind != yaml.SequenceNode {
				return nil
			}
			for _, item := range v.Content {
				if err := checkMapping(item, pathKeys, nil); err != nil {
					return err
				}
			}
		case "clean":
			return checkMapping(v, cleanKeys, nil)
		case "busy":
			return checkMapping(v, busyKeys, nil)
		}
		return nil
	})
}
