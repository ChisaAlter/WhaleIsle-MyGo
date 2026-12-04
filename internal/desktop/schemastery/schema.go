// Package schemastery provides shared JSON Schema parsing and path lookup
// helpers for serialized schemastery descriptors returned by settings/describe.
package schemastery

import (
	"encoding/json"
	"strconv"
	"strings"
)

const maxSchemaDepth = 64

// Schema represents a parsed inline or $refs-serialized schemastery tree.
type Schema struct {
	root any
	refs map[string]any
}

// Parse decodes raw schemastery JSON once and unwraps any $refs envelope.
func Parse(raw json.RawMessage) (Schema, bool) {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return Schema{}, false
	}
	var refs map[string]any
	if env, ok := root.(map[string]any); ok {
		if r, ok := env["refs"].(map[string]any); ok {
			refs = r
			root = env["uid"]
		}
	}
	return Schema{root: root, refs: refs}, true
}

func (s Schema) resolveRef(node any) any {
	var key string
	switch x := node.(type) {
	case string:
		key = x
	case float64:
		if i := int64(x); float64(i) == x {
			key = strconv.FormatInt(i, 10)
		} else {
			b, _ := json.Marshal(x)
			key = string(b)
		}
	default:
		return nil
	}
	return s.refs[key]
}

func (s Schema) visitAt(path []string, match func(node map[string]any, kind string) bool) bool {
	var walk func(any, []string, int) bool
	walk = func(node any, remaining []string, depth int) bool {
		if depth > maxSchemaDepth {
			return false
		}
		m, ok := node.(map[string]any)
		if !ok {
			next := s.resolveRef(node)
			if next == nil {
				return false
			}
			return walk(next, remaining, depth+1)
		}
		kind, _ := m["type"].(string)
		kind = strings.TrimSpace(kind)
		if len(remaining) == 0 && match(m, kind) {
			return true
		}
		switch kind {
		case "object":
			if len(remaining) == 0 {
				return false
			}
			dict, _ := m["dict"].(map[string]any)
			return walk(dict[remaining[0]], remaining[1:], depth+1)
		case "dict":
			if len(remaining) == 0 {
				return false
			}
			return walk(m["inner"], remaining[1:], depth+1)
		case "intersect", "union":
			list, _ := m["list"].([]any)
			for _, part := range list {
				if walk(part, remaining, depth+1) {
					return true
				}
			}
		}
		return false
	}
	return walk(s.root, path, 0)
}

// KindAt returns the declared schemastery type at path, or "" if unresolved.
func (s Schema) KindAt(path []string) string {
	var found string
	s.visitAt(path, func(_ map[string]any, kind string) bool {
		if kind == "" {
			return false
		}
		found = kind
		return true
	})
	return found
}

// HasKindAt reports whether any schema branch at path declares type want.
func (s Schema) HasKindAt(path []string, want string) bool {
	return s.visitAt(path, func(_ map[string]any, kind string) bool {
		return kind == want
	})
}

// HasStringOrConstAt reports whether path declares a string or a string const.
func (s Schema) HasStringOrConstAt(path []string) bool {
	return s.visitAt(path, func(m map[string]any, kind string) bool {
		if kind == "string" {
			return true
		}
		if kind == "const" {
			_, isString := m["value"].(string)
			return isString
		}
		return false
	})
}

// StringAt reports whether path declares a writable string schema.
func (s Schema) StringAt(path []string) bool {
	return s.HasKindAt(path, "string")
}
