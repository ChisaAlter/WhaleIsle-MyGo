package markdown

import (
	"testing"
	"whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestSourceSpansGo(t *testing.T) {
	st := Style{FontSize: 12, FG: ui.RGB(0, 0, 0), CodeBG: ui.RGB(240, 240, 240)}
	spans := SourceSpans("main.go", "package main\n", st)
	if len(spans) == 0 {
		t.Fatal("expected spans")
	}
}

func TestLanguageFromPath(t *testing.T) {
	cases := map[string]string{
		"main.go":       "go",
		`C:\src\app.py`: "python",
		"lib/index.ts":  "typescript",
		"a.tsx":         "tsx",
		"script.js":     "javascript",
		"README.md":     "markdown",
		"config.yml":    "yaml",
		"main.rs":       "rust",
		"util.hpp":      "cpp",
		"run.ps1":       "powershell",
		"data.csv":      "csv",
		"noext":         "",
		"UPPER.GO":      "go",
	}
	for path, want := range cases {
		if got := LanguageFromPath(path); got != want {
			t.Fatalf("%q: got %q want %q", path, got, want)
		}
	}
}

func TestCanSourceHighlight(t *testing.T) {
	if !CanSourceHighlight("main.go", "package main\n") {
		t.Fatal("go source should highlight")
	}
	if CanSourceHighlight("data.csv", "a,b\n") {
		t.Fatal("csv should not use chroma highlight")
	}
	if CanSourceHighlight("main.go", "") {
		t.Fatal("empty code should not highlight")
	}
	huge := make([]byte, maxSourceHighlightBytes)
	if CanSourceHighlight("main.go", string(huge)) {
		t.Fatal("huge buffer should skip highlight")
	}
}

func TestSourceSpansUsesLanguageFromPath(t *testing.T) {
	st := Style{FontSize: 12, FG: ui.RGB(0, 0, 0), CodeBG: ui.RGB(240, 240, 240)}
	py := SourceSpans("app.py", "def hello():\n    return 1\n", st)
	if len(py) == 0 {
		t.Fatal("expected python spans")
	}
	md := SourceSpans("README.md", "# Title\n", st)
	if len(md) == 0 {
		t.Fatal("expected markdown spans")
	}
}

func TestSourceSpansUsesCodeSizeDirectlyWithoutBlockDelta(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	for _, wantSize := range []float32{13, 18, 24} {
		p := theme.Defaults()
		p.Code.Size = wantSize
		theme.SetPreferences(p)

		for _, lineNumbers := range []bool{false, true} {
			st := Style{FG: ui.RGB(0, 0, 0), Muted: ui.RGB(90, 90, 90), CodeBG: ui.RGB(240, 240, 240), LineNumbers: lineNumbers}
			spans := SourceSpans("main.go", "package main\nfunc main() {}\n", st)
			if len(spans) == 0 {
				t.Fatalf("size=%g lineNumbers=%v: expected spans", wantSize, lineNumbers)
			}
			for _, sp := range spans {
				if sp.Size != wantSize {
					t.Fatalf("size=%g lineNumbers=%v span=%q: got Size=%g want %g", wantSize, lineNumbers, sp.Text, sp.Size, wantSize)
				}
			}
		}
	}
}
