package main

import (
	"encoding/json"
	"fmt"
)

// Inventory is the machine-readable persistence schema inventory
// (docs/persistence-schema.json, formatVersion 1|2).
type Inventory struct {
	FormatVersion int                         `json:"formatVersion"`
	Roots         []PersistenceRoot           `json:"roots"`
	Types         []json.RawMessage           `json:"types"` // retained for parse checks; unused by emit
	Nodes         map[string]pooledSchemaNode `json:"nodes,omitempty"`
}

type pooledSchemaNode struct {
	Kind       string               `json:"kind"`
	Type       string               `json:"type,omitempty"`
	Value      json.RawMessage      `json:"value,omitempty"`
	Reason     string               `json:"reason,omitempty"`
	Element    *string              `json:"element,omitempty"`
	Elements   []pooledTupleElement `json:"elements,omitempty"`
	Properties []pooledProperty     `json:"properties,omitempty"`
	Indices    []pooledIndex        `json:"indices,omitempty"`
	Types      []string             `json:"types,omitempty"`
}

type pooledProperty struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Optional bool   `json:"optional"`
}

type pooledIndex struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type pooledTupleElement struct {
	Type     string `json:"type"`
	Optional bool   `json:"optional"`
	Rest     bool   `json:"rest"`
}

// PersistenceRoot is one independently tracked persistent record vocabulary.
type PersistenceRoot struct {
	Key     string          `json:"key"`
	Kind    string          `json:"kind"` // header | envelope | event
	Event   string          `json:"event,omitempty"`
	Surface bool            `json:"surface,omitempty"`
	Digest  string          `json:"digest"`
	Schema  CanonicalSchema `json:"schema"`
}

// CanonicalSchema is a self-contained minimized type graph.
type CanonicalSchema struct {
	Root  int          `json:"root"`
	Nodes []SchemaNode `json:"nodes"`
}

// SchemaNode is one resolved persisted type; numeric refs address nodes in the
// enclosing graph.
type SchemaNode struct {
	Kind string `json:"kind"`

	// primitive
	Type string `json:"type,omitempty"` // null | boolean | number | string | never

	// literal
	Value json.RawMessage `json:"value,omitempty"`

	// opaque
	Reason string `json:"reason,omitempty"` // any | unknown

	// array
	Element *int `json:"element,omitempty"`

	// tuple
	Elements []SchemaTupleElement `json:"elements,omitempty"`

	// object
	Properties []SchemaProperty `json:"properties,omitempty"`
	Indices    []SchemaIndex    `json:"indices,omitempty"`

	// union
	Types []int `json:"types,omitempty"`
}

// SchemaProperty is one JSON object property.
type SchemaProperty struct {
	Name     string `json:"name"`
	Type     int    `json:"type"`
	Optional bool   `json:"optional"`
}

// SchemaIndex is one object index signature (key/value type refs).
type SchemaIndex struct {
	Key   int `json:"key"`
	Value int `json:"value"`
}

// SchemaTupleElement is one positional tuple slot.
type SchemaTupleElement struct {
	Type     int  `json:"type"`
	Optional bool `json:"optional"`
	Rest     bool `json:"rest"`
}

func parseInventory(data []byte) (*Inventory, error) {
	var inv Inventory
	if err := json.Unmarshal(data, &inv); err != nil {
		return nil, fmt.Errorf("decode persistence schema: %w", err)
	}
	if inv.FormatVersion != 1 && inv.FormatVersion != 2 {
		return nil, fmt.Errorf("unsupported formatVersion %d (want 1 or 2)", inv.FormatVersion)
	}
	if len(inv.Roots) == 0 {
		return nil, fmt.Errorf("persistence schema has no roots")
	}
	for i, r := range inv.Roots {
		if r.Key == "" {
			return nil, fmt.Errorf("roots[%d]: missing key", i)
		}
		switch r.Kind {
		case "header", "envelope", "event":
		default:
			return nil, fmt.Errorf("roots[%d] %q: unknown kind %q", i, r.Key, r.Kind)
		}
		if r.Kind == "event" && r.Event == "" {
			return nil, fmt.Errorf("roots[%d] %q: event root missing event field", i, r.Key)
		}
		if len(r.Schema.Nodes) == 0 && len(inv.Nodes) > 0 {
			expanded, err := expandPooledRoot(r.Digest, inv.Nodes)
			if err != nil {
				return nil, fmt.Errorf("roots[%d] %q: %w", i, r.Key, err)
			}
			inv.Roots[i].Schema = expanded
			r = inv.Roots[i]
		}
		if len(r.Schema.Nodes) == 0 {
			return nil, fmt.Errorf("roots[%d] %q: empty schema.nodes", i, r.Key)
		}
		if r.Schema.Root < 0 || r.Schema.Root >= len(r.Schema.Nodes) {
			return nil, fmt.Errorf("roots[%d] %q: root index %d out of range", i, r.Key, r.Schema.Root)
		}
		for j, n := range r.Schema.Nodes {
			if n.Kind == "" {
				return nil, fmt.Errorf("roots[%d] %q: nodes[%d] missing kind", i, r.Key, j)
			}
		}
	}
	return &inv, nil
}

func resolvePooledKey(digest string, pool map[string]pooledSchemaNode) (string, bool) {
	if digest == "" {
		return "", false
	}
	if _, ok := pool[digest]; ok {
		return digest, true
	}
	if len(digest) >= 16 {
		prefix := digest[:16]
		if _, ok := pool[prefix]; ok {
			return prefix, true
		}
	}
	return "", false
}

func expandPooledRoot(digest string, pool map[string]pooledSchemaNode) (CanonicalSchema, error) {
	rootKey, ok := resolvePooledKey(digest, pool)
	if !ok {
		return CanonicalSchema{}, fmt.Errorf("root digest %q not found in shared nodes pool", digest)
	}
	visited := make(map[string]int)
	var nodes []SchemaNode
	var resolve func(ref string) (int, error)
	resolve = func(ref string) (int, error) {
		key, ok := resolvePooledKey(ref, pool)
		if !ok {
			return -1, fmt.Errorf("referenced node %q not found in shared nodes pool", ref)
		}
		if idx, seen := visited[key]; seen {
			return idx, nil
		}
		src := pool[key]
		if src.Kind == "" {
			return -1, fmt.Errorf("node %q missing kind", key)
		}
		idx := len(nodes)
		visited[key] = idx
		nodes = append(nodes, SchemaNode{
			Kind:   src.Kind,
			Type:   src.Type,
			Value:  src.Value,
			Reason: src.Reason,
		})
		if src.Element != nil {
			elemIdx, err := resolve(*src.Element)
			if err != nil {
				return -1, err
			}
			nodes[idx].Element = &elemIdx
		}
		if len(src.Elements) > 0 {
			elems := make([]SchemaTupleElement, len(src.Elements))
			for i, el := range src.Elements {
				elIdx, err := resolve(el.Type)
				if err != nil {
					return -1, err
				}
				elems[i] = SchemaTupleElement{Type: elIdx, Optional: el.Optional, Rest: el.Rest}
			}
			nodes[idx].Elements = elems
		}
		if len(src.Properties) > 0 {
			props := make([]SchemaProperty, len(src.Properties))
			for i, prop := range src.Properties {
				pIdx, err := resolve(prop.Type)
				if err != nil {
					return -1, err
				}
				props[i] = SchemaProperty{Name: prop.Name, Type: pIdx, Optional: prop.Optional}
			}
			nodes[idx].Properties = props
		}
		if len(src.Indices) > 0 {
			indices := make([]SchemaIndex, len(src.Indices))
			for i, ix := range src.Indices {
				kIdx, err := resolve(ix.Key)
				if err != nil {
					return -1, err
				}
				vIdx, err := resolve(ix.Value)
				if err != nil {
					return -1, err
				}
				indices[i] = SchemaIndex{Key: kIdx, Value: vIdx}
			}
			nodes[idx].Indices = indices
		}
		if len(src.Types) > 0 {
			members := make([]int, len(src.Types))
			for i, mRef := range src.Types {
				mIdx, err := resolve(mRef)
				if err != nil {
					return -1, err
				}
				members[i] = mIdx
			}
			nodes[idx].Types = members
		}
		return idx, nil
	}
	rootIdx, err := resolve(rootKey)
	if err != nil {
		return CanonicalSchema{}, err
	}
	return CanonicalSchema{Root: rootIdx, Nodes: nodes}, nil
}
