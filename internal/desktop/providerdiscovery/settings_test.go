package providerdiscovery

import "testing"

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
