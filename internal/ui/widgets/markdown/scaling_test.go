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

	// 4. ToolDiffBlock expands banner and card cleanly at 24 DIP without clipping.
	measureDiff := func(iface, chat, code float32) (card, lang ui.Rect, bannerH float32) {
		setSizes(iface, chat, code)
		st := Style{
			FontSize:         chat,
			FG:               ui.Hex("#0f1115"),
			Muted:            ui.Hex("#61666b"),
			CodeBG:           ui.Hex("#f9fafb"),
			ToolCodeLanguage: ui.Hex("#81858c"),
		}
		palette := DiffPalette{
			Added:     ui.Hex("#22c55e"),
			Deleted:   ui.Hex("#ec1313"),
			AddedBG:   ui.Hex("#22c55e").Alpha(20.0 / 255),
			DeletedBG: ui.Hex("#ec1313").Alpha(20.0 / 255),
		}
		rows := []DiffLine{{Kind: "path", Text: "src/a.go"}, {Kind: "add", Text: "line-1"}}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				ToolDiffBlock(c, "go", rows, "src/a.go\n+ line-1", 9, st, palette, diffTestLabels()).Label("diff-card")
			})
		}, 616, 600)
		tt.Frame()
		card, _ = tt.Find("diff-card")
		lang, _ = tt.Find("go")
		first, _ := tt.Find("src/a.go")
		return card, lang, first.Y - card.Y - 6
	}
	defDiffCard, defDiffLang, defDiffBannerH := measureDiff(16, 14, 13)
	bigDiffCard, bigDiffLang, bigDiffBannerH := measureDiff(24, 24, 24)
	if bigDiffBannerH <= defDiffBannerH {
		t.Fatalf("ToolDiffBlock banner did not expand at 24 DIP: got %g default %g", bigDiffBannerH, defDiffBannerH)
	}
	if bigDiffCard.H <= defDiffCard.H {
		t.Fatalf("ToolDiffBlock card did not expand at 24 DIP: got %g default %g", bigDiffCard.H, defDiffCard.H)
	}
	if bigDiffLang.H <= defDiffLang.H {
		t.Fatalf("ToolDiffBlock banner language label did not scale: got %g default %g", bigDiffLang.H, defDiffLang.H)
	}
	if bigDiffLang.Y < bigDiffCard.Y || bigDiffLang.Y+bigDiffLang.H > bigDiffCard.Y+bigDiffBannerH+0.5 {
		t.Fatalf("ToolDiffBlock banner language clipped: lang=%+v card=%+v bannerH=%g", bigDiffLang, bigDiffCard, bigDiffBannerH)
	}

	// 5. ToolReadBlock expands banner, file path, window summary, and card at 24 DIP without clipping.
	measureRead := func(iface, chat, code float32) (card, lang, path, win ui.Rect, bannerH float32) {
		setSizes(iface, chat, code)
		st := Style{
			FontSize:         chat,
			FG:               ui.RGB(20, 20, 20),
			Muted:            ui.RGB(100, 100, 100),
			CodeBG:           ui.RGB(249, 250, 251),
			ToolCodeLanguage: ui.Hex("#81858c"),
		}
		lines := []ReadLine{{Number: 1, Text: "package main"}, {Number: 2, Text: "func main() {}"}}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				ToolReadBlock(c, "src/read.go", "go", lines, 20, 8, st, readTestLabels()).Label("read-card")
			})
		}, 616, 600)
		tt.Frame()
		card, _ = tt.Find("read-card")
		lang, _ = tt.Find("go")
		path, _ = tt.Find("src/read.go")
		win, _ = tt.Find("Showing 2 of 20 lines")
		firstGutter, _ := tt.Find("1")
		return card, lang, path, win, firstGutter.Y - card.Y - 6
	}
	defReadCard, defReadLang, defReadPath, defReadWin, defReadBannerH := measureRead(16, 14, 13)
	bigReadCard, bigReadLang, bigReadPath, bigReadWin, bigReadBannerH := measureRead(24, 24, 24)
	if bigReadBannerH <= defReadBannerH {
		t.Fatalf("ToolReadBlock banner did not expand at 24 DIP: got %g default %g", bigReadBannerH, defReadBannerH)
	}
	if bigReadCard.H <= defReadCard.H {
		t.Fatalf("ToolReadBlock card did not expand at 24 DIP: got %g default %g", bigReadCard.H, defReadCard.H)
	}
	if bigReadLang.H <= defReadLang.H || bigReadPath.H <= defReadPath.H || bigReadWin.H <= defReadWin.H {
		t.Fatalf("ToolReadBlock banner texts did not scale: lang=%g/%g path=%g/%g win=%g/%g",
			bigReadLang.H, defReadLang.H, bigReadPath.H, defReadPath.H, bigReadWin.H, defReadWin.H)
	}
	for name, r := range map[string]ui.Rect{"lang": bigReadLang, "path": bigReadPath, "window": bigReadWin} {
		if r.Y < bigReadCard.Y || r.Y+r.H > bigReadCard.Y+bigReadBannerH+0.5 {
			t.Fatalf("ToolReadBlock banner %s clipped: rect=%+v card=%+v bannerH=%g", name, r, bigReadCard, bigReadBannerH)
		}
	}

	// 6. ToolSearchBlock expands banner and card cleanly at 24 DIP without clipping.
	measureSearch := func(iface, chat, code float32) (card, summary, copyBtn ui.Rect, bannerH float32) {
		setSizes(iface, chat, code)
		st := Style{
			FontSize:         chat,
			FG:               ui.Hex("#0f1115"),
			Muted:            ui.Hex("#61666b"),
			ToolCodeLanguage: ui.Hex("#81858c"),
			CodeBG:           ui.Hex("#f9fafb"),
			CodeBanner:       ui.Hex("#f9fafb"),
		}
		data := SearchData{Kind: "paths", Paths: []string{"src/a.go"}, Total: 1}
		tt := ui.NewTester(func(c *ui.Context) {
			theme.ApplyInterface(c)
			ui.Column(c).Fill().Children(func() {
				ToolSearchBlock(c, data, 8, st, searchTestLabels()).Label("search-card")
			})
		}, 616, 600)
		tt.Frame()
		card, _ = tt.Find("search-card")
		summary, _ = tt.Find("1 paths")
		copyBtn, _ = tt.Find("Copy")
		firstRow, _ := tt.Find("src/a.go")
		return card, summary, copyBtn, firstRow.Y - card.Y - 8
	}
	defSearchCard, defSearchSummary, defSearchCopy, defSearchBannerH := measureSearch(16, 14, 13)
	bigSearchCard, bigSearchSummary, bigSearchCopy, bigSearchBannerH := measureSearch(24, 24, 24)
	if bigSearchBannerH <= defSearchBannerH {
		t.Fatalf("ToolSearchBlock banner did not expand at 24 DIP: got %g default %g", bigSearchBannerH, defSearchBannerH)
	}
	if bigSearchCard.H <= defSearchCard.H {
		t.Fatalf("ToolSearchBlock card did not expand at 24 DIP: got %g default %g", bigSearchCard.H, defSearchCard.H)
	}
	if bigSearchSummary.H <= defSearchSummary.H || bigSearchCopy.H <= defSearchCopy.H {
		t.Fatalf("ToolSearchBlock banner texts did not scale: summary=%g/%g copy=%g/%g",
			bigSearchSummary.H, defSearchSummary.H, bigSearchCopy.H, defSearchCopy.H)
	}
	for name, r := range map[string]ui.Rect{"summary": bigSearchSummary, "copy": bigSearchCopy} {
		if r.Y < bigSearchCard.Y || r.Y+r.H > bigSearchCard.Y+bigSearchBannerH+0.5 {
			t.Fatalf("ToolSearchBlock banner %s clipped: rect=%+v card=%+v bannerH=%g", name, r, bigSearchCard, bigSearchBannerH)
		}
	}
}
