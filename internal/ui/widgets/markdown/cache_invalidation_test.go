package markdown

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/theme"
)

func TestBodyKeyInvalidatesOnStyleAndThemeRevisionChanges(t *testing.T) {
	original := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(original) })

	base := Style{FontSize: 14}
	baseKey := makeBodyKey(base)

	// Unchanged style and theme revision produce the exact same key.
	if got := makeBodyKey(base); got != baseKey {
		t.Fatal("unchanged Style produced a different bodyKey")
	}

	withInlineCodeBG := base
	withInlineCodeBG.InlineCodeBG = ui.RGB(240, 240, 240)
	if makeBodyKey(withInlineCodeBG) == baseKey {
		t.Fatal("InlineCodeBG change did not invalidate bodyKey")
	}

	withMarker := base
	withMarker.Marker = ui.RGB(100, 110, 120)
	if makeBodyKey(withMarker) == baseKey {
		t.Fatal("Marker change did not invalidate bodyKey")
	}

	withCompact := base
	withCompact.Compact = true
	if makeBodyKey(withCompact) == baseKey {
		t.Fatal("Compact change did not invalidate bodyKey")
	}

	withCodeSurface := base
	withCodeSurface.CodeSurface = func(e ui.Element, _ float32) ui.Element { return e }
	if makeBodyKey(withCodeSurface) == baseKey {
		t.Fatal("CodeSurface change did not invalidate bodyKey")
	}

	p := theme.CurrentPreferences()
	if p.Light == "claude" {
		p.Light = "codex"
	} else {
		p.Light = "claude"
	}
	theme.SetPreferences(p)
	if makeBodyKey(base) == baseKey {
		t.Fatal("theme.SetPreferences did not invalidate bodyKey")
	}
}

func TestCodeHighlightCacheInvalidatesOnCodeSurfaceAndThemeRevision(t *testing.T) {
	original := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(original) })

	calls := 0
	cache := codeHighlightCache{
		tokenize: func(language, code string, st Style) []ui.Span {
			calls++
			return highlightedCodeSpans(language, code, st)
		},
	}

	st := Style{FontSize: 14}
	code := "package main\nfunc main() {}"

	cache.update("go", code, st)
	if calls != 1 {
		t.Fatalf("initial tokenize calls = %d, want 1", calls)
	}

	// Unchanged frame must not re-tokenize.
	cache.update("go", code, st)
	if calls != 1 {
		t.Fatalf("unchanged frame re-tokenized: calls = %d, want 1", calls)
	}

	// Toggling CodeSurface (glass mode) must invalidate and re-tokenize.
	st.CodeSurface = func(e ui.Element, _ float32) ui.Element { return e }
	cache.update("go", code, st)
	if calls != 2 {
		t.Fatalf("CodeSurface toggle did not re-tokenize: calls = %d, want 2", calls)
	}

	// Changing theme preferences must bump theme.Revision() and re-tokenize.
	p := theme.CurrentPreferences()
	if p.Light == "claude" {
		p.Light = "codex"
	} else {
		p.Light = "claude"
	}
	theme.SetPreferences(p)
	cache.update("go", code, st)
	if calls != 3 {
		t.Fatalf("theme.SetPreferences did not re-tokenize: calls = %d, want 3", calls)
	}
}
