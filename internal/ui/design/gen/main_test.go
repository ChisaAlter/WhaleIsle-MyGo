package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenFormattingHelpers(t *testing.T) {
	if got := camel("card-foreground"); got != "CardForeground" {
		t.Errorf("camel = %q, want CardForeground", got)
	}
	if got := camel("shadow_sm/alt"); got != "ShadowSmAlt" {
		t.Errorf("camel(mixed) = %q, want ShadowSmAlt", got)
	}
	if got := scaleName("2xl"); got != "XL2" {
		t.Errorf("scaleName(2xl) = %q, want XL2", got)
	}
	if got := scaleName("md"); got != "MD" {
		t.Errorf("scaleName(md) = %q, want MD", got)
	}
	if got := colorLit("#112233"); got != "ui.Color{R: 17, G: 34, B: 51, A: 255}" {
		t.Errorf("colorLit(6) = %q", got)
	}
	if got := colorLit("#01020380"); got != "ui.Color{R: 1, G: 2, B: 3, A: 128}" {
		t.Errorf("colorLit(8) = %q", got)
	}
	if got := px("12.5px (extra)"); got != 12.5 {
		t.Errorf("px = %v, want 12.5", got)
	}
	if got := em("-0.025em"); got != -0.025 {
		t.Errorf("em = %v, want -0.025", got)
	}
	if got := dur("150ms"); got != "150 * time.Millisecond" {
		t.Errorf("dur = %q", got)
	}
	if got := bezierLit("cubic-bezier(0.22, 1, 0.36, 1)"); got != "CubicBezier{0.22, 1, 0.36, 1}" {
		t.Errorf("bezierLit = %q", got)
	}
	if got := shadowLit("0 1px 3px 0 #0000001a, inset 0 1px #ffffff80"); !strings.Contains(got, "Inset: true") || !strings.Contains(got, "Inset: false") {
		t.Errorf("shadowLit = %q", got)
	}
	if !paletteLess("red-100", "blue-50") || !paletteLess("blue-50", "blue-200") {
		t.Errorf("paletteLess ordering unexpected")
	}

	order := semanticOrder([]string{"custom-token", "foreground", "background"})
	if len(order) != 3 || order[0] != "background" || order[1] != "foreground" || order[2] != "custom-token" {
		t.Errorf("semanticOrder = %v", order)
	}

	dl := deltaLit(map[string]json.RawMessage{
		"opacity":   json.RawMessage(`"0%"`),
		"scale":     json.RawMessage(`"95%"`),
		"translate": json.RawMessage(`"0px -4px"`),
		"transform": json.RawMessage(`"translateY(calc(-100% - 8px))"`),
		"height":    json.RawMessage(`"0px"`),
		"custom":    json.RawMessage(`"auto"`),
	})
	for _, want := range []string{"Opacity: 0", "HasOpacity: true", "Scale: 0.95", "Collapse: true", "SlideY: -1", `Raw: "custom: auto"`} {
		if !strings.Contains(dl, want) {
			t.Errorf("deltaLit = %q, missing %q", dl, want)
		}
	}
}

func TestGenerateMatchesCommittedTokens(t *testing.T) {
	inPath := filepath.Join("..", "..", "..", "..", "docs", "design", "coss", "tokens.json")
	outPath := filepath.Join(t.TempDir(), "tokens_gen.go")
	if err := generate(inPath, outPath); err != nil {
		t.Fatalf("generate(%q, %q): %v", inPath, outPath, err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile(generated): %v", err)
	}
	wantPath := filepath.Join("..", "tokens_gen.go")
	want, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("ReadFile(committed): %v", err)
	}
	// Normalize CRLF in case of Windows checkout line endings.
	gotNorm := bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n"))
	wantNorm := bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(gotNorm, wantNorm) {
		t.Fatalf("generated tokens_gen.go differs from committed %s; run `go generate ./internal/ui/design`", wantPath)
	}
}

func TestGenerateReturnsErrorsOnInvalidInput(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "out.go")
	if err := generate(filepath.Join(t.TempDir(), "missing.json"), outPath); err == nil {
		t.Fatal("expected error for missing input file")
	}
	badJSON := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badJSON, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(badJSON, outPath); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}
