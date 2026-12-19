package markdown

import (
	"math"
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

func TestLinkActionsScalingAndFlexibleHeight(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	links := []Link{{Label: "Release Notes", URL: "https://example.com/releases"}}
	caption := "↗ Release Notes"

	measure := func(ifaceSize, chatSize, fontSize float32) (host, btn, refText ui.Rect) {
		p := theme.Defaults()
		p.Interface.Size = ifaceSize
		p.Chat.Size = chatSize
		theme.SetPreferences(p)

		expectedSize := fontSize
		if expectedSize <= 0 {
			expectedSize = chatSize
		}
		expectedLinkSize := max(float32(8), expectedSize-1)

		tt := ui.NewTester(func(c *ui.Context) {
			theme.ApplyInterface(c)
			ui.Column(c).FillWidth().AlignItems(ui.Start).Gap(8).Children(func() {
				ui.Column(c).Label("link-host").Children(func() {
					LinkActions(c, links, Style{FontSize: fontSize, Accent: ui.Hex("#2563eb")}, func(string) {})
				})
				ui.Text(c, caption).SingleLine().FontSize(expectedLinkSize).Label("ref-text")
			})
		}, 900, 300)
		tt.Frame()
		host, _ = tt.Find("link-host")
		btn, _ = tt.Find(caption)
		refText, _ = tt.Find("ref-text")
		return host, btn, refText
	}

	// Default preferences (Interface=16, Chat=14): button keeps 24 DIP height.
	defHost, defBtn, defRef := measure(16, 14, 14)
	if math.Abs(float64(defHost.H-24)) > 0.5 {
		t.Fatalf("default LinkActions height = %g, want 24", defHost.H)
	}
	if defHost.H+0.5 < defRef.H {
		t.Fatalf("default LinkActions clipped text: host.H=%g ref.H=%g", defHost.H, defRef.H)
	}

	// 24 DIP preference: expands beyond 24 DIP, matches single-scaled 23 DIP text, no double scaling when Interface.Size rises.
	host24At16, btn24At16, ref24 := measure(16, 24, 24)
	host24At24, btn24At24, _ := measure(24, 24, 24)
	if host24At24.H <= 24 {
		t.Fatalf("24 DIP LinkActions did not expand past 24 DIP: host.H=%g", host24At24.H)
	}
	if host24At24.H+0.5 < ref24.H {
		t.Fatalf("24 DIP LinkActions clipped text: host.H=%g ref.H=%g", host24At24.H, ref24.H)
	}
	if math.Abs(float64(btn24At24.W-btn24At16.W)) > 0.5 || math.Abs(float64(host24At24.H-host24At16.H)) > 0.5 {
		t.Fatalf("24 DIP LinkActions double-scaled with Interface.Size: iface16=(%g,%g) iface24=(%g,%g)",
			btn24At16.W, host24At16.H, btn24At24.W, host24At24.H)
	}
	if math.Abs(float64(btn24At24.W-ref24.W)) > 4 {
		t.Fatalf("24 DIP LinkActions width = %g, want ~%g (single-scaled 23 DIP)", btn24At24.W, ref24.W)
	}

	// 32 DIP preference: expands further, matches single-scaled 31 DIP text, no double scaling when Interface.Size rises.
	host32At16, btn32At16, ref32 := measure(16, 32, 32)
	host32At32, btn32At32, _ := measure(32, 32, 32)
	if host32At32.H <= host24At24.H {
		t.Fatalf("32 DIP LinkActions did not expand beyond 24 DIP: h32=%g h24=%g", host32At32.H, host24At24.H)
	}
	if host32At32.H+0.5 < ref32.H {
		t.Fatalf("32 DIP LinkActions clipped text: host.H=%g ref.H=%g", host32At32.H, ref32.H)
	}
	if math.Abs(float64(btn32At32.W-btn32At16.W)) > 0.5 || math.Abs(float64(host32At32.H-host32At16.H)) > 0.5 {
		t.Fatalf("32 DIP LinkActions double-scaled with Interface.Size: iface16=(%g,%g) iface32=(%g,%g)",
			btn32At16.W, host32At16.H, btn32At32.W, host32At32.H)
	}
	if math.Abs(float64(btn32At32.W-ref32.W)) > 4 {
		t.Fatalf("32 DIP LinkActions width = %g, want ~%g (single-scaled 31 DIP)", btn32At32.W, ref32.W)
	}
	if defBtn.W >= btn24At24.W || btn24At24.W >= btn32At32.W {
		t.Fatalf("LinkActions width did not grow monotonically: def=%g 24=%g 32=%g", defBtn.W, btn24At24.W, btn32At32.W)
	}

	// 48 DIP upper-bound preference: expands cleanly without vertical clipping or horizontal overflow.
	p := theme.Defaults()
	p.Interface.Size = 48
	p.Chat.Size = 48
	theme.SetPreferences(p)
	var clicked string
	const maxContainerW float32 = 320
	tt := ui.NewTester(func(c *ui.Context) {
		theme.ApplyInterface(c)
		ui.Column(c).Width(maxContainerW).Children(func() {
			ui.Column(c).FillWidth().Label("link-host-48").Children(func() {
				LinkActions(c, links, Style{FontSize: 48, Accent: ui.Hex("#2563eb")}, func(u string) { clicked = u })
			})
		})
	}, 400, 200)
	tt.Frame()
	host48, _ := tt.Find("link-host-48")
	btn48, ok := tt.Find(caption)
	if !ok {
		t.Fatalf("48 DIP LinkActions button not found")
	}
	if host48.H <= host32At32.H {
		t.Fatalf("48 DIP LinkActions did not expand beyond 32 DIP: h48=%g h32=%g", host48.H, host32At32.H)
	}
	if btn48.W > maxContainerW+0.5 {
		t.Fatalf("48 DIP LinkActions overflowed container: btn.W=%g maxW=%g", btn48.W, maxContainerW)
	}
	if err := tt.Click(caption); err != nil {
		t.Fatalf("click 48 DIP LinkActions button: %v", err)
	}
	if clicked != "https://example.com/releases" {
		t.Fatalf("48 DIP LinkActions clicked = %q, want %q", clicked, "https://example.com/releases")
	}
}
