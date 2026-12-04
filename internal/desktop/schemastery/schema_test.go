package schemastery

import (
	"encoding/json"
	"testing"
)

func TestSchemaLookupVariants(t *testing.T) {
	inlineRaw := json.RawMessage(`{
		"type": "object",
		"dict": {
			"providers": {
				"type": "dict",
				"inner": {
					"type": "object",
					"dict": {
						"models": {"type": "array"},
						"baseURL": {"type": "union", "list": [{"type": "const", "value": null}, {"type": "string"}]},
						"api": {"type": "union", "list": [{"type": "const", "value": "openai"}, {"type": "const", "value": "anthropic"}]},
						"apiKeyEnv": {"type": "string"},
						"fixed": {"type": "const", "value": "literal"}
					}
				}
			}
		}
	}`)
	inline, ok := Parse(inlineRaw)
	if !ok {
		t.Fatal("failed to parse inline schema")
	}
	if !inline.HasKindAt([]string{"providers", "any", "models"}, "array") {
		t.Fatal("expected dict/array lookup to succeed")
	}
	if inline.KindAt([]string{"providers", "any", "models"}) != "array" {
		t.Fatalf("unexpected KindAt for models: %q", inline.KindAt([]string{"providers", "any", "models"}))
	}
	if !inline.StringAt([]string{"providers", "any", "baseURL"}) {
		t.Fatal("expected union with string to match StringAt")
	}
	if inline.StringAt([]string{"providers", "any", "fixed"}) {
		t.Fatal("const value must not match StringAt")
	}
	if !inline.HasStringOrConstAt([]string{"providers", "any", "api"}) {
		t.Fatal("expected union of string consts to match HasStringOrConstAt")
	}

	refsRaw := json.RawMessage(`{
		"uid": 1,
		"refs": {
			"1": {"type": "object", "dict": {"providers": 2}},
			"2": {"type": "dict", "inner": "entry"},
			"entry": {"type": "intersect", "list": [{"type": "object", "dict": {"apiKeyEnv": {"type": "string"}}}]}
		}
	}`)
	refs, ok := Parse(refsRaw)
	if !ok {
		t.Fatal("failed to parse $refs schema")
	}
	if !refs.StringAt([]string{"providers", "p1", "apiKeyEnv"}) {
		t.Fatal("expected $refs int+string uid traversal to succeed")
	}

	cycleRaw := json.RawMessage(`{"uid": 1, "refs": {"1": 2, "2": 1}}`)
	cycle, ok := Parse(cycleRaw)
	if !ok {
		t.Fatal("failed to parse cycle fixture")
	}
	if cycle.KindAt([]string{"anything"}) != "" || cycle.StringAt([]string{"anything"}) {
		t.Fatal("expected cyclic $refs lookup to terminate safely as false/empty")
	}
}
