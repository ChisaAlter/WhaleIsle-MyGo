package settings

import (
	"strings"
	"testing"

	"whaleisle/internal/ui/i18n"
)

func TestConfigurationModelErrorInputFallback(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	valid := []struct {
		name string
		row  map[string]any
	}{
		{"omitted input", map[string]any{"id": "text-only"}},
		{"empty input array", map[string]any{"id": "text-only", "input": []any{}}},
		{"empty input string slice", map[string]any{"id": "text-only", "input": []string{}}},
		{"empty inputModalities array", map[string]any{"id": "text-only", "inputModalities": []any{}}},
		{"text only", map[string]any{"id": "text-only", "input": []any{"text"}}},
		{"text only string slice", map[string]any{"id": "text-only", "input": []string{"text"}}},
		{"text and image", map[string]any{"id": "vision", "input": []any{"text", "image"}, "imagePixelBudget": float64(1024), "imageMaxBytes": float64(2048)}},
		{"text and image string slice", map[string]any{"id": "vision", "input": []string{"text", "image"}, "imagePixelBudget": float64(1024), "imageMaxBytes": float64(2048)}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			if message := configurationModelError([]any{tc.row}); message != "" {
				t.Fatalf("configurationModelError() = %q, want empty", message)
			}
		})
	}
}

func TestConfigurationModelErrorStillRejectsInvalidRows(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	if message := configurationModelError([]any{map[string]any{"id": ""}}); !strings.Contains(message, "unique model ID") {
		t.Fatalf("empty id was accepted: %q", message)
	}
	if message := configurationModelError([]any{map[string]any{"id": "same"}, map[string]any{"id": "same"}}); !strings.Contains(message, "unique model ID") {
		t.Fatalf("duplicate id was accepted: %q", message)
	}
	for _, row := range []map[string]any{
		{"id": "text-only", "input": []any{"text"}, "imagePixelBudget": float64(1024)},
		{"id": "text-only", "input": []string{"text"}, "imageMaxBytes": float64(2048)},
		{"id": "text-only", "input": []any{}, "imagePixelBudget": float64(1024)},
		{"id": "text-only", "imageMaxBytes": float64(2048)},
	} {
		if message := configurationModelError([]any{row}); !strings.Contains(message, "Text-only models cannot set image limits") {
			t.Fatalf("text-only image limits were accepted for %#v: %q", row, message)
		}
	}
}

func TestConfigurationNormalizeDraftValueOmitsEmptyInput(t *testing.T) {
	rows := []any{
		map[string]any{"id": "text-only", "input": []any{}, "inputModalities": []string{}, "contextWindow": float64(128000)},
		map[string]any{"id": "explicit-text", "input": []string{"text"}},
		map[string]any{"id": "omitted"},
	}
	normalized, ok := configurationNormalizeDraftValue("models", rows).([]any)
	if !ok || len(normalized) != 3 {
		t.Fatalf("normalized rows = %#v", normalized)
	}
	first := normalized[0].(map[string]any)
	if _, exists := first["input"]; exists {
		t.Fatalf("empty input survived normalization: %#v", first)
	}
	if _, exists := first["inputModalities"]; exists {
		t.Fatalf("empty inputModalities survived normalization: %#v", first)
	}
	if first["contextWindow"] != float64(128000) {
		t.Fatalf("unrelated model fields were dropped: %#v", first)
	}
	second := normalized[1].(map[string]any)
	if got, ok := second["input"].([]string); !ok || len(got) != 1 || got[0] != "text" {
		t.Fatalf("explicit text input was not preserved: %#v", second["input"])
	}
	if _, exists := normalized[2].(map[string]any)["input"]; exists {
		t.Fatal("normalization invented an input override")
	}
	if _, exists := rows[0].(map[string]any)["input"]; !exists {
		t.Fatal("normalization mutated the editor row instead of copying the draft boundary")
	}

	providers := map[string]any{"custom": map[string]any{"baseURL": "https://api.example/v1", "models": rows}}
	normalizedProviders := configurationNormalizeDraftValue("providers", providers).(map[string]any)
	profile := normalizedProviders["custom"].(map[string]any)
	providerRows := profile["models"].([]any)
	if _, exists := providerRows[0].(map[string]any)["input"]; exists {
		t.Fatalf("provider draft kept empty input: %#v", providerRows[0])
	}

	overrides := map[string]any{"live": map[string]any{"inputModalities": []any{}, "name": "Live"}}
	normalizedOverrides := configurationNormalizeDraftValue("modelOverrides", overrides).(map[string]any)
	override := normalizedOverrides["live"].(map[string]any)
	if _, exists := override["inputModalities"]; exists || override["name"] != "Live" {
		t.Fatalf("model override normalization mismatch: %#v", override)
	}
}
