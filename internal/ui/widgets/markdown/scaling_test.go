package markdown

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestMarkdownCardsExpandAt24DIPWithoutClipping(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	setSizes := func(iface, chat, code float32) {
		p := theme.Defaults()
		p.Interface.Size = iface
		p.Chat.Size = chat
		p.Code.Size = code
		theme.SetPreferences(p)
	}

	// 1. ToolCodeBlock expands banner and body at 24 DIP and preserves sticky clamping.
	measureToolCode := func(fontSize, scrollY float32) (card, banner ui.Rect) {
		st := Style{
			FontSize: fontSize,
			FG:       ui.RGB(20, 20, 20),
			Muted:    ui.RGB(100, 100, 100),
			CodeBG:   ui.RGB(245, 245, 245),
		}
		code := strings.Repeat("const x = 1;\n", 10)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				ToolCodeBlock(c, "typescript", code, st, scrollY).Label("tool-card")
			})
		}, 480, 600)
		card, _ = tt.Find("tool-card")
		banner, _ = tt.Find("code")
		return card, banner
	}
	setSizes(16, 14, 13)
	defCard, defBanner := measureToolCode(14, 0)
	setSizes(24, 24, 24)
	bigCard, bigBanner := measureToolCode(24, 0)
	if bigBanner.H <= defBanner.H {
		t.Fatalf("ToolCodeBlock banner did not expand at 24 DIP: got %g default %g", bigBanner.H, defBanner.H)
	}
	if bigCard.H <= defCard.H {
		t.Fatalf("ToolCodeBlock card did not expand at 24 DIP: got %g default %g", bigCard.H, defCard.H)
	}
	// Verify sticky banner clamps inside card bounds when scrolled far down.
	stuckCard, stuckBanner := measureToolCode(24, 10000)
	if stuckBanner.Y+stuckBanner.H > stuckCard.Y+stuckCard.H+0.5 {
		t.Fatalf("ToolCodeBlock sticky banner escaped card bounds: banner=%+v card=%+v", stuckBanner, stuckCard)
	}

	// 2. Markdown fenced codeblock (standard and plain banners) expands at 24 DIP.
	for _, plain := range []bool{false, true} {
		measureFence := func(fontSize float32) ui.Rect {
			st := Style{
				FontSize:        fontSize,
				FG:              ui.RGB(20, 20, 20),
				Muted:           ui.RGB(100, 100, 100),
				CodeBG:          ui.RGB(245, 245, 245),
				PlainCodeBanner: plain,
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					View(c, "```go\npackage main\n```\n", st)
				})
			}, 480, 400)
			r, ok := tt.Find(i18n.Pick("代码块标题栏", "Code block banner"))
			if !ok {
				t.Fatalf("plain=%v size=%g: banner not found", plain, fontSize)
			}
			return r
		}
		setSizes(16, 14, 13)
		defB := measureFence(14)
		setSizes(24, 24, 24)
		bigB := measureFence(24)
		if bigB.H <= defB.H {
			t.Fatalf("fenced codeblock plain=%v banner did not expand at 24 DIP: got %g default %g", plain, bigB.H, defB.H)
		}
	}

	// 3. ToolWebBlock expands cleanly for both search and fetch cards at 24 DIP.
	for _, data := range []WebData{
		{
			Kind: "search",
			Sources: []WebSource{{
				URL:         "https://example.test/doc",
				Title:       "Example result",
				Snippet:     "Snippet text",
				PublishedAt: "2026-10-24",
			}},
			Truncated: true,
		},
		{
			Kind:       "fetch",
			URL:        "https://example.test/fetch",
			StatusCode: 200,
			Truncated:  true,
		},
	} {
		measureWeb := func(iface, chat, code float32) ui.Rect {
			setSizes(iface, chat, code)
			tt := ui.NewTester(func(c *ui.Context) {
				theme.ApplyInterface(c)
				ui.Column(c).Fill().Children(func() {
					ToolWebBlock(c, data, Style{
						FG:               ui.Hex("#0f1115"),
						Muted:            ui.Hex("#61666b"),
						ToolCodeLanguage: ui.Hex("#81858c"),
						CodeBG:           ui.Hex("#f9fafb"),
						Accent:           ui.Hex("#4d6bfe"),
					}, webTestLabels()).Label("web-card")
				})
			}, 520, 900)
			tt.Frame()
			r, _ := tt.Find("web-card")
			return r
		}
		defR := measureWeb(16, 14, 13)
		bigR := measureWeb(24, 24, 24)
		if bigR.H <= defR.H {
			t.Fatalf("ToolWebBlock kind=%s did not expand at 24 DIP: got %g default %g", data.Kind, bigR.H, defR.H)
		}
	}
}
