package markdown

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/theme"
)

func TestToolCodeSourceCopyPreservesTabsAndSingleTerminatorRule(t *testing.T) {
	for _, code := range []string{"\tconst n = 1;\r\n\n\n", " \n", "\n", "const text = '<b>&</b>';"} {
		t.Run(code, func(t *testing.T) {
			st := Style{FontSize: 14, FG: ui.RGB(20, 20, 20), Muted: ui.RGB(100, 100, 100), CodeBG: ui.RGB(249, 250, 251)}
			want := strings.TrimSuffix(code, "\n")
			spans := toolCodeSpans("typescript", want, st)
			var joined strings.Builder
			for _, span := range spans {
				joined.WriteString(span.Text)
			}
			if joined.String() != want {
				t.Fatalf("display altered source %q want%q", joined.String(), want)
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() { ToolCodeBlock(c, "typescript", code, st, 0) })
			}, 400, 500)
			tt.SetTime(time.Unix(12000, 0))
			if err := tt.Click("Copy code"); err != nil {
				t.Fatal(err)
			}
			if tt.Clipboard() != want {
				t.Fatalf("copy=%q want%q", tt.Clipboard(), want)
			}
		})
	}
}

func TestToolCodeWrapChangesSourceGeometryAndRetainsChoice(t *testing.T) {
	st := Style{FontSize: 14, FG: ui.RGB(20, 20, 20), Muted: ui.RGB(100, 100, 100), CodeBG: ui.RGB(249, 250, 251)}
	code := "const sentence = '" + strings.Repeat("wide ", 25) + "';"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { ToolCodeBlock(c, "typescript", code, st, 0).Label("card") })
	}, 320, 500)
	tt.SetTime(time.Unix(12000, 0))
	wrapped, _ := tt.Find("card")
	if err := tt.Click("Wrap lines"); err != nil {
		t.Fatal(err)
	}
	unwrapped, _ := tt.Find("card")
	if wrapped.H <= unwrapped.H {
		t.Fatalf("wrap did not change layout %v ->%v", wrapped, unwrapped)
	}
	tt.Frame()
	still, _ := tt.Find("card")
	if still.H != unwrapped.H {
		t.Fatal("wrap choice reset")
	}
	tt.Key(0, ui.KeyEnter)
	rewrapped, _ := tt.Find("card")
	if rewrapped.H != wrapped.H {
		t.Fatal("focused Enter failed wrap")
	}
}

func TestToolCodeHighlightUsesInstalledLightAndDarkTokens(t *testing.T) {
	for _, tc := range []struct {
		dark                         bool
		keyword, stringColor, number string
	}{{false, "#d6336c", "#2b8a3e", "#1c7ed6"}, {true, "#faa2c1", "#8ce99a", "#4dabf7"}} {
		spans := toolCodeSpans("typescript", "const label = 'text'; const n = 42;", Style{FG: ui.RGB(20, 20, 20), Dark: tc.dark})
		foundKeyword, foundString, foundNumber := false, false, false
		for _, span := range spans {
			if strings.Contains(span.Text, "const") {
				foundKeyword = span.Color == ui.Hex(tc.keyword)
			}
			if strings.Contains(span.Text, "text") {
				foundString = span.Color == ui.Hex(tc.stringColor)
			}
			if strings.Contains(span.Text, "42") {
				foundNumber = span.Color == ui.Hex(tc.number)
			}
		}
		if !foundKeyword || !foundString || !foundNumber {
			t.Fatalf("dark%v palette missing: keyword%v string%v number%v", tc.dark, foundKeyword, foundString, foundNumber)
		}
	}
}

func TestToolCodeBlockCachesSpansAndInvalidatesOnInputOrThemeChange(t *testing.T) {
	beforePrefs := theme.CurrentPreferences()
	theme.SetPreferences(theme.Defaults())
	t.Cleanup(func() { theme.SetPreferences(beforePrefs) })

	prevTokenize := toolCodeTokenize
	var calls int
	toolCodeTokenize = func(language, code string, st Style) []ui.Span {
		calls++
		return defaultToolCodeSpans(language, code, st)
	}
	t.Cleanup(func() { toolCodeTokenize = prevTokenize })

	lang := "typescript"
	code := "const answer = 42;\nconsole.log(answer);\n\n"
	st := Style{
		FontSize: 14,
		FG:       ui.RGB(20, 20, 20),
		Muted:    ui.RGB(100, 100, 100),
		CodeBG:   ui.RGB(249, 250, 251),
	}
	scrollY := float32(0)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			ToolCodeBlock(c, lang, code, st, scrollY).Label("card")
		})
	}, 420, 500)
	tt.SetTime(time.Unix(12000, 0))
	tt.Frame()

	if calls != 1 {
		t.Fatalf("initial mount calls=%d want 1", calls)
	}

	// Scroll changes, wrap toggle, and copy action must all reuse cached spans.
	for _, y := range []float32{12, 48, 96, 0} {
		scrollY = y
		tt.Frame()
	}
	if err := tt.Click("Wrap lines"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Copy code"); err != nil {
		t.Fatal(err)
	}
	tt.SetTime(time.Unix(12002, 0))
	tt.Frame()
	if calls != 1 {
		t.Fatalf("steady frames/scroll/wrap/copy re-tokenized: calls=%d want 1", calls)
	}
	if tt.Clipboard() != strings.TrimSuffix(code, "\n") {
		t.Fatalf("clipboard=%q want=%q", tt.Clipboard(), strings.TrimSuffix(code, "\n"))
	}

	// Changing code invalidates cache.
	code = "const answer = 43;\n"
	tt.Frame()
	if calls != 2 {
		t.Fatalf("code change did not invalidate: calls=%d want 2", calls)
	}
	tt.Frame()
	if calls != 2 {
		t.Fatalf("steady frame after code change re-tokenized: calls=%d", calls)
	}

	// Changing language invalidates cache.
	lang = "javascript"
	tt.Frame()
	if calls != 3 {
		t.Fatalf("language change did not invalidate: calls=%d want 3", calls)
	}

	// Changing st.Dark invalidates cache.
	st.Dark = true
	tt.Frame()
	if calls != 4 {
		t.Fatalf("Dark change did not invalidate: calls=%d want 4", calls)
	}

	// Changing st.CodeSurface != nil invalidates cache.
	st.CodeSurface = func(el ui.Element, _ float32) ui.Element { return el }
	tt.Frame()
	if calls != 5 {
		t.Fatalf("CodeSurface change did not invalidate: calls=%d want 5", calls)
	}

	// Changing Code.Family invalidates cache.
	prefs := theme.CurrentPreferences()
	prefs.Code.Family = "JetBrains Mono"
	theme.SetPreferences(prefs)
	tt.Frame()
	if calls != 6 {
		t.Fatalf("Code.Family change did not invalidate: calls=%d want 6", calls)
	}
	tt.Frame()
	if calls != 6 {
		t.Fatalf("steady frame after Code.Family change re-tokenized: calls=%d", calls)
	}

	// Streaming mode uses geometric checkpoints and settles when Streaming becomes false.
	st.Streaming = true
	code = "const a = 1;"
	tt.Frame()
	streamStartCalls := calls
	for range 5 {
		code += "a"
		tt.Frame()
	}
	if calls != streamStartCalls {
		t.Fatalf("streaming small appends re-tokenized before checkpoint: calls=%d start=%d", calls, streamStartCalls)
	}
	st.Streaming = false
	tt.Frame()
	if calls != streamStartCalls+1 {
		t.Fatalf("streaming settlement did not re-tokenize once: calls=%d want %d", calls, streamStartCalls+1)
	}
	tt.Frame()
	if calls != streamStartCalls+1 {
		t.Fatalf("post-settlement steady frame re-tokenized: calls=%d", calls)
	}
}
