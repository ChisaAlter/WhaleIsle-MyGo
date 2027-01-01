package markdown

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/theme"
)

func TestLinkActionsRenderVisibleCaptionAndInvokeCallback(t *testing.T) {
	var opened string
	links := []Link{
		{Label: "Project Docs", URL: "https://example.com/docs"},
	}
	st := Style{
		FontSize: 13,
		Accent:   ui.Hex("#2563eb"),
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			LinkActions(c, links, st, func(u string) { opened = u })
		})
	}, 480, 200)

	want := "↗ Project Docs"
	if !tt.HasText(want) {
		t.Fatalf("link button rendered without visible caption %q: %v", want, tt.Texts())
	}
	if err := tt.Click(want); err != nil {
		t.Fatalf("click link button: %v", err)
	}
	if opened != "https://example.com/docs" {
		t.Fatalf("opened = %q, want %q", opened, "https://example.com/docs")
	}
}

func TestLinkActionsFontSizeFallbackAndClamping(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	links := []Link{{Label: "Fallback Link", URL: "https://example.com/fallback"}}
	caption := "↗ Fallback Link"

	measure := func(ifaceSize, chatSize, fontSize float32) (host, btn ui.Rect) {
		p := theme.Defaults()
		p.Interface.Size = ifaceSize
		p.Chat.Size = chatSize
		theme.SetPreferences(p)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).FillWidth().AlignItems(ui.Start).Children(func() {
				ui.Column(c).Label("link-host").Children(func() {
					LinkActions(c, links, Style{FontSize: fontSize, Accent: ui.Hex("#2563eb")}, func(string) {})
				})
			})
		}, 600, 200)
		tt.Frame()
		host, _ = tt.Find("link-host")
		btn, _ = tt.Find(caption)
		return host, btn
	}

	// Default Chat.Size=14 with FontSize<=0 keeps 24 DIP button height.
	zeroDefHost, zeroDefBtn := measure(16, 14, 0)
	negDefHost, negDefBtn := measure(16, 14, -4)
	expDefHost, expDefBtn := measure(16, 14, 14)
	if math.Abs(float64(zeroDefHost.H-24)) > 0.5 {
		t.Fatalf("FontSize=0 at default Chat.Size=14: host.H=%g, want 24", zeroDefHost.H)
	}
	if math.Abs(float64(zeroDefBtn.W-expDefBtn.W)) > 0.5 || math.Abs(float64(zeroDefBtn.H-expDefBtn.H)) > 0.5 {
		t.Fatalf("FontSize=0 did not match explicit Chat.Size=14: zero=%+v explicit=%+v", zeroDefBtn, expDefBtn)
	}
	if math.Abs(float64(negDefHost.H-expDefHost.H)) > 0.5 || math.Abs(float64(negDefBtn.W-expDefBtn.W)) > 0.5 {
		t.Fatalf("FontSize=-4 did not match explicit Chat.Size=14: neg=%+v explicit=%+v", negDefBtn, expDefBtn)
	}

	// FontSize<=0 falls back to updated Chat.Size (24 DIP) and expands past 24 DIP.
	zero24Host, zero24Btn := measure(24, 24, 0)
	exp24Host, exp24Btn := measure(24, 24, 24)
	if zero24Host.H <= 24 {
		t.Fatalf("FontSize=0 at Chat.Size=24 did not expand past 24 DIP: host.H=%g", zero24Host.H)
	}
	if math.Abs(float64(zero24Btn.W-exp24Btn.W)) > 0.5 || math.Abs(float64(zero24Host.H-exp24Host.H)) > 0.5 {
		t.Fatalf("FontSize=0 at Chat.Size=24 mismatch: zero=(%g,%g) explicit=(%g,%g)", zero24Btn.W, zero24Host.H, exp24Btn.W, exp24Host.H)
	}

	// Very small explicit FontSize clamps link text size to 8 DIP (same as FontSize=9 -> 9-1=8).
	tinyHost, tinyBtn := measure(16, 14, 4)
	minHost, minBtn := measure(16, 14, 9)
	if math.Abs(float64(tinyHost.H-24)) > 0.5 {
		t.Fatalf("tiny FontSize=4: host.H=%g, want 24", tinyHost.H)
	}
	if math.Abs(float64(tinyBtn.W-minBtn.W)) > 0.5 || math.Abs(float64(tinyHost.H-minHost.H)) > 0.5 {
		t.Fatalf("tiny FontSize=4 did not clamp to 8 DIP: tiny=%+v min=%+v", tinyBtn, minBtn)
	}
}

func TestLinkActionsLongLabelEllipsisAndClick(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	longLabel := "Documentation " + strings.Repeat("verylongpathsegment/", 12) + "index.html"
	wantURL := "https://example.com/very/long/documentation/path"
	links := []Link{{Label: longLabel, URL: wantURL}}
	caption := "↗ " + longLabel

	for _, tc := range []struct {
		name     string
		fontSize float32
	}{
		{name: "default-14", fontSize: 14},
		{name: "large-24", fontSize: 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := theme.Defaults()
			p.Interface.Size = max(float32(16), tc.fontSize)
			p.Chat.Size = tc.fontSize
			theme.SetPreferences(p)

			var opened string
			const containerW float32 = 180
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Width(containerW).Children(func() {
					LinkActions(c, links, Style{FontSize: tc.fontSize, Accent: ui.Hex("#2563eb")}, func(u string) {
						opened = u
					})
				})
			}, 300, 200)
			tt.Frame()

			btn, ok := tt.Find(caption)
			if !ok {
				t.Fatalf("long link button not found")
			}
			if btn.W > containerW+0.5 {
				t.Fatalf("long link button overflowed container: btn.W=%g containerW=%g", btn.W, containerW)
			}
			if err := tt.Click(caption); err != nil {
				t.Fatalf("click truncated link button: %v", err)
			}
			if opened != wantURL {
				t.Fatalf("opened = %q, want %q", opened, wantURL)
			}
		})
	}
}
