package providerdiscovery

import (
	"encoding/json"
	"fmt"
	"testing"

	"whaleisle/internal/dsh/api"
)

func TestMergeCandidatesOmitsUndeclaredInput(t *testing.T) {
	merged := MergeEditorCandidates(nil, []Candidate{
		{ID: "text-only", Name: "Text only", InputModalities: []string{}, Picked: true},
		{ID: "vision", Name: "Vision", InputModalities: []string{"text", "image"}, Picked: true},
	})
	if len(merged) != 2 {
		t.Fatalf("merged %d rows, want 2", len(merged))
	}
	if _, exists := merged[0]["input"]; exists {
		t.Fatalf("empty discovered modalities became an explicit empty input: %#v", merged[0])
	}
	if got, ok := merged[1]["input"].([]string); !ok || len(got) != 2 || got[0] != "text" || got[1] != "image" {
		t.Fatalf("declared modalities were not preserved: %#v", merged[1]["input"])
	}
}

func TestMergeCandidatesCleansDiscoveredNames(t *testing.T) {
	merged := MergeEditorCandidates(nil, []Candidate{
		{ID: "auto/gpt-6-astra", Name: "GPT-6 Astra · routing group", Picked: true},
		{ID: "gateway/claude-opus-5-5", Name: "Claude Opus 5.5 · https://gogo.aiqingxiang.xyz/v1", Picked: true},
		{ID: "ai-apizn-com/gpt-6.2-sol", Name: "GPT-6.2 Sol · ai.apizn.com", Picked: true},
		{ID: "endpoint-only/example", Name: "https://provider.example/v1", Picked: true},
	})
	want := []string{"GPT-6 Astra", "Claude Opus 5.5", "GPT-6.2 Sol", "endpoint-only/example"}
	if len(merged) != len(want) {
		t.Fatalf("merged %d rows, want %d", len(merged), len(want))
	}
	for i, name := range want {
		if merged[i]["name"] != name {
			t.Fatalf("merged name %d = %#v, want %q (row %#v)", i, merged[i]["name"], name, merged[i])
		}
	}
}

func TestDiscoverCleansHostDisplayNames(t *testing.T) {
	dirty := map[string]string{
		"auto/gpt-6-astra":                        "GPT-6 Astra · routing group",
		"gateway/claude-opus-5-5":                 "Claude Opus 5.5 · https://gogo.aiqingxiang.xyz/v1",
		"ai-apizn-com/gpt-6.2-sol":                "GPT-6.2 Sol · ai.apizn.com",
		"claude-2/claude-haiku-5-5":               "Haiku 5.5 · Claude",
		"endpoint-only/example":                   "https://provider.example/v1",
		"endpoint-only/example-with-missing-name": "",
	}
	call := func(method string, args, out any) error {
		if method != "llm/discoverModels" {
			t.Fatalf("unexpected RPC %s", method)
		}
		result := out.(*api.DiscoverModelsResult)
		for id, name := range dirty {
			item := api.DiscoverModelsResultItem{Id: id}
			if name != "" {
				value := name
				item.Name = &value
			}
			*result = append(*result, item)
		}
		return nil
	}
	candidates, err := discover(call, Row{}, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, candidate := range candidates {
		got[candidate.ID] = candidate.Name
	}
	want := map[string]string{
		"auto/gpt-6-astra":                        "GPT-6 Astra",
		"gateway/claude-opus-5-5":                 "Claude Opus 5.5",
		"ai-apizn-com/gpt-6.2-sol":                "GPT-6.2 Sol",
		"claude-2/claude-haiku-5-5":               "Haiku 5.5 · Claude",
		"endpoint-only/example":                   "endpoint-only/example",
		"endpoint-only/example-with-missing-name": "endpoint-only/example-with-missing-name",
	}
	for id, name := range want {
		if got[id] != name {
			t.Fatalf("discovered name for %s = %q, want %q (all %#v)", id, got[id], name, got)
		}
	}
}

func BenchmarkLoadSchemaReuse(b *testing.B) {
	schemaJSON, err := json.Marshal(map[string]any{
		"uid": 1,
		"refs": map[string]any{
			"1": map[string]any{"type": "object", "dict": map[string]any{"providers": 2}},
			"2": map[string]any{"type": "dict", "inner": 3},
			"3": map[string]any{"type": "object", "dict": map[string]any{
				"models":    map[string]any{"type": "array"},
				"baseURL":   map[string]any{"type": "string"},
				"api":       map[string]any{"type": "string"},
				"apiKeyEnv": map[string]any{"type": "string"},
			}},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	valuesMap := make(map[string]any, 25)
	providers := make([]provider, 0, 25)
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("provider-%02d", i)
		providers = append(providers, provider{
			Provider:  id,
			Name:      id,
			Namespace: "llm-pi-ai",
			Path:      []string{"providers", id},
		})
		valuesMap[id] = map[string]any{
			"baseURL":   "https://example.invalid/v1",
			"api":       "openai-completions",
			"apiKeyEnv": fmt.Sprintf("PROVIDER_%02d_KEY", i),
			"models":    []any{map[string]any{"id": "model-a"}},
		}
	}
	valueJSON, err := json.Marshal(map[string]any{"providers": valuesMap})
	if err != nil {
		b.Fatal(err)
	}
	view := settingsView{
		Writable: true,
		Namespaces: []namespace{{
			NS:       "llm-pi-ai",
			Revision: 7,
			Schema:   schemaJSON,
			Value:    valueJSON,
		}},
	}
	call := func(method string, _ any, out any) error {
		switch method {
		case "settings/describe":
			*(out.(*settingsView)) = view
		case "llm/listConfigurableProviders":
			*(out.(*[]provider)) = providers
		case "credentials/describe":
		}
		return nil
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := load(call)
		if err != nil || len(rows) != 25 || rows[0].Blocked != "" {
			b.Fatalf("unexpected load result: len=%d err=%v", len(rows), err)
		}
	}
}
