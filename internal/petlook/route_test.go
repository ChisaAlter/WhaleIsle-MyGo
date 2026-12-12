package petlook

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestNormalizeID(t *testing.T) {
	if got := NormalizeID("  gpt-4o-mini \t\n "); got != "gpt-4o-mini" {
		t.Fatalf("NormalizeID(trim) = %q, want %q", got, "gpt-4o-mini")
	}

	// Exactly 128 UTF-16 code units stays intact.
	exact := strings.Repeat("a", 128)
	if got := NormalizeID(exact); got != exact {
		t.Fatalf("NormalizeID(128) len = %d, want 128", len(got))
	}

	// Over 128 UTF-16 code units truncates to 128.
	over := strings.Repeat("b", 140)
	if got := NormalizeID(over); got != strings.Repeat("b", 128) {
		t.Fatalf("NormalizeID(140) len = %d, want 128", len(got))
	}

	// Surrogate pair straddling boundary (127 BMP chars + 1 supplementary rune = 129 UTF-16 code units)
	// must drop the unpaired high surrogate at index 127.
	prefix127 := strings.Repeat("x", 127)
	withEmoji := prefix127 + "😀tail"
	got := NormalizeID(withEmoji)
	if got != prefix127 {
		t.Fatalf("NormalizeID(surrogate boundary) = %q (utf16 len %d), want 127 x's", got, len(utf16.Encode([]rune(got))))
	}

	// Surrogate pair fully inside 128 UTF-16 code units (126 BMP + 2 units = 128) is preserved.
	prefix126 := strings.Repeat("y", 126)
	fitEmoji := prefix126 + "😀"
	if got := NormalizeID(fitEmoji + "z"); got != fitEmoji {
		t.Fatalf("NormalizeID(surrogate fits) = %q, want %q", got, fitEmoji)
	}
}

func TestLegacy(t *testing.T) {
	if !Legacy("", "vision-model") {
		t.Fatal("Legacy(\"\", \"vision-model\") = false, want true")
	}
	if Legacy("openai", "vision-model") {
		t.Fatal("Legacy with non-empty provider = true, want false")
	}
	if Legacy("", "") {
		t.Fatal("Legacy with empty model = true, want false")
	}
	if Legacy("", " vision-model ") {
		t.Fatal("Legacy with unnormalized model = true, want false")
	}
	if Legacy("", strings.Repeat("m", 129)) {
		t.Fatal("Legacy with overlong model = true, want false")
	}
}

func TestResolve(t *testing.T) {
	catalog := Catalog{
		Connected: true,
		Routes: []Route{
			{Provider: "openai", Model: "gpt-4o", Label: "GPT-4o"},
			{Provider: "anthropic", Model: "claude-sonnet", Label: "Claude Sonnet"},
		},
	}

	if !Resolve("openai", "gpt-4o", catalog) {
		t.Fatal("Resolve(exact match) = false, want true")
	}
	if Resolve("openai", "unknown-model", catalog) {
		t.Fatal("Resolve(missing route) = true, want false")
	}
	if Resolve("", "gpt-4o", catalog) || Resolve("openai", "", catalog) {
		t.Fatal("Resolve(empty provider/model) = true, want false")
	}
	if Resolve(" openai", "gpt-4o", catalog) || Resolve("openai", "gpt-4o ", catalog) {
		t.Fatal("Resolve(unnormalized) = true, want false")
	}

	disconnected := catalog
	disconnected.Connected = false
	if Resolve("openai", "gpt-4o", disconnected) {
		t.Fatal("Resolve(disconnected) = true, want false")
	}

	loading := catalog
	loading.Loading = true
	if Resolve("openai", "gpt-4o", loading) {
		t.Fatal("Resolve(loading) = true, want false")
	}

	errored := catalog
	errored.Err = "catalog failed"
	if Resolve("openai", "gpt-4o", errored) {
		t.Fatal("Resolve(errored) = true, want false")
	}
}
