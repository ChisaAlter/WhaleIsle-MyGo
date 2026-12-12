package markdown

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestStreamingCodeHighlightBoundsLexerWorkAndSettlesMultilineTokens(t *testing.T) {
	parsed := 0
	state := codeHighlightCache{tokenize: func(language, code string, st Style) []ui.Span {
		parsed += len(code)
		return highlightedCodeSpans(language, code, st)
	}}
	code := "package main\n/* ongoing comment\n"
	st := Style{Streaming: true, FontSize: 14}
	for index := range 400 {
		code += fmt.Sprintf("comment line %d\n", index)
		if got := concat(state.update("go", code, st)); got != strings.TrimRight(code, "\n") {
			t.Fatalf("growing code disappeared: %q", got)
		}
	}
	if parsed > len(code)*4 {
		t.Fatalf("lexer work grew with every full prefix: parsed=%d source=%d", parsed, len(code))
	}
	t.Logf("400 appended code lines: source=%d lexer-input=%d", len(code), parsed)
	code += "*/\nvar answer = 42\n"
	st.Streaming = false
	got := state.update("go", code, st)
	want := highlightedCodeSpans("go", strings.TrimRight(code, "\n"), st)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatal("settlement did not fully recolor multiline source")
	}
	before := parsed
	state.update("go", code, st)
	if before != parsed {
		t.Fatal("idle frame reran lexer")
	}
}

func TestCodeHighlightCacheCodeSurfaceAndSingleNewlineTrim(t *testing.T) {
	calls := 0
	var lastInput string
	state := codeHighlightCache{
		trimSingleNewline: true,
		tokenize: func(language, code string, st Style) []ui.Span {
			calls++
			lastInput = code
			return toolCodeSpans(language, code, st)
		},
	}
	raw := "\tconst n = 1;\r\n\n\n"
	want := "\tconst n = 1;\r\n\n"
	st := Style{FontSize: 14, FG: ui.RGB(20, 20, 20), Muted: ui.RGB(100, 100, 100), CodeBG: ui.RGB(249, 250, 251)}

	spans := state.update("typescript", raw, st)
	if calls != 1 || lastInput != want || concat(spans) != want {
		t.Fatalf("first update: calls=%d input=%q concat=%q want=%q", calls, lastInput, concat(spans), want)
	}
	if spans[0].Background != st.CodeBG {
		t.Fatalf("opaque CodeBG background=%v want=%v", spans[0].Background, st.CodeBG)
	}

	// Steady-state frame hits cache.
	state.update("typescript", raw, st)
	if calls != 1 {
		t.Fatalf("steady frame re-tokenized: calls=%d", calls)
	}

	// Switching to frosted CodeSurface invalidates cache so Background becomes Transparent.
	st.CodeSurface = func(el ui.Element, _ float32) ui.Element { return el }
	frosted := state.update("typescript", raw, st)
	if calls != 2 {
		t.Fatalf("CodeSurface toggle did not invalidate cache: calls=%d", calls)
	}
	if frosted[0].Background != ui.Transparent {
		t.Fatalf("frosted background=%v want Transparent", frosted[0].Background)
	}

	// Steady-state frosted frame hits cache even with a new closure instance.
	st.CodeSurface = func(el ui.Element, _ float32) ui.Element { return el }
	state.update("typescript", raw, st)
	if calls != 2 {
		t.Fatalf("steady frosted frame re-tokenized: calls=%d", calls)
	}
}
