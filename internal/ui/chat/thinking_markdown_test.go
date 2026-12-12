package chat

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/i18n"
)

func TestThinkingMarkdownDisclosureStreamingAndCopy(t *testing.T) {
	body := "  **reasoning**\n\n```go\nprintln(1)\n```\n\n" + strings.Repeat("tail ", 100) + "END  "
	expanded := map[string]bool{}
	tt := ui.NewTester(func(c *ui.Context) { ThinkingBlockView(c, "reasoning", body, &expanded, ThinkingStyle{Size: 12}) }, 800, 1000)
	if _, ok := tt.Find(i18n.T(i18n.KeyMarkdownCopyCode)); ok {
		t.Fatal("collapsed reasoning exposed full markdown")
	}
	// The row is a disclosure whose title is the localized "思考".
	if err := tt.Click(i18n.T(i18n.KeyChatThinking)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !expanded["reasoning"] {
		t.Fatal("thinking row did not open")
	}
	if _, ok := tt.Find(i18n.T(i18n.KeyMarkdownCopyCode)); !ok {
		t.Fatal("expanded reasoning is not shared Markdown")
	}
	if err := tt.Click(i18n.T(i18n.KeyMarkdownCopyCode)); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != "println(1)\n" {
		t.Fatalf("code clipboard %q", tt.Clipboard())
	}
	if !tt.HasText("END") {
		t.Fatal("expanded reasoning dropped its tail")
	}
	body = strings.Replace(body, "println(1)", "println(2)", 1) + " streaming update"
	tt.Frame()
	if !tt.HasText("println(2)") {
		t.Fatal("stream update stuck on previous render")
	}
	if err := tt.Click(i18n.T(i18n.KeyChatThinking)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if expanded["reasoning"] {
		t.Fatal("collapse state lost")
	}
	if _, ok := tt.Find(i18n.T(i18n.KeyMarkdownCopyCode)); ok {
		t.Fatal("collapsed code remained visible")
	}
}

func TestThinkingPreviewAdvancesOnlyOnCompletedParagraphFirstLine(t *testing.T) {
	body := "**First line**\ncontinuation\n\n**Second paragraph**"
	streaming := true
	expanded := map[string]bool{}
	tt := ui.NewTester(func(c *ui.Context) {
		ThinkingBlockView(c, "summary", body, &expanded, ThinkingStyle{Size: 12, Streaming: streaming})
	}, 700, 130)
	if _, ok := tt.Find("First line"); !ok {
		t.Fatal("incomplete trailing paragraph replaced completed preview")
	}
	if _, ok := tt.Find("Second paragraph"); ok {
		t.Fatal("partial streaming tail shown as summary")
	}
	body += "\nunfinished continuation"
	tt.Frame()
	if _, ok := tt.Find("Second paragraph"); !ok {
		t.Fatal("completed new paragraph did not advance preview")
	}
	streaming = false
	tt.Frame()
	if _, ok := tt.Find("First line"); !ok {
		t.Fatal("settled reasoning did not return to first-line summary")
	}
}

func TestThinkingPreviewSinglePassEdgeCases(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		maxRunes int
		want     string
	}{
		{name: "empty", body: "", maxRunes: 120, want: ""},
		{name: "unicode whitespace only", body: " \t\n\r\u00a0\u3000\u2003 ", maxRunes: 120, want: ""},
		{name: "collapses unicode whitespace", body: " \t\u00a0hello\u3000\n\tworld\u2003 ", maxRunes: 120, want: "hello world"},
		{name: "exact limit no trailing", body: "hello", maxRunes: 5, want: "hello"},
		{name: "exact limit with trailing whitespace no ellipsis", body: "hello   \t\n\u3000", maxRunes: 5, want: "hello"},
		{name: "truncates before next word", body: "hello world", maxRunes: 5, want: "hello…"},
		{name: "truncates on collapsed interior space", body: "hello world", maxRunes: 6, want: "hello …"},
		{name: "multibyte runes with unicode space", body: "你好\u3000世界测试", maxRunes: 4, want: "你好 世…"},
		{name: "multibyte exact with trailing space", body: "你好\u3000世界  ", maxRunes: 5, want: "你好 世界"},
		{name: "non-positive maxRunes returns full normalized", body: "  alpha\t\tbeta\n\ngamma  ", maxRunes: 0, want: "alpha beta gamma"},
		{name: "negative maxRunes returns full normalized", body: "  alpha\u3000beta  ", maxRunes: -5, want: "alpha beta"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := thinkingPreview(tc.body, tc.maxRunes); got != tc.want {
				t.Fatalf("thinkingPreview(%q, %d) = %q, want %q", tc.body, tc.maxRunes, got, tc.want)
			}
		})
	}

	longBody := strings.Repeat("thought ", 5000)
	got := thinkingPreview(longBody, 120)
	want := strings.Repeat("thought ", 15) + "…"
	if got != want {
		t.Fatalf("long payload thinkingPreview = %q (len=%d), want %q (len=%d)", got, len([]rune(got)), want, len([]rune(want)))
	}
}
