package design

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPalettesMatchSpec(t *testing.T) {
	l, d := Base(Light), Base(Dark)
	if l.Background != (ui.Color{R: 255, G: 255, B: 255, A: 255}) || d.Background != (ui.Color{R: 0x14, G: 0x14, B: 0x14, A: 255}) {
		t.Fatalf("background light %v dark %v", l.Background, d.Background)
	}
	if l.Border != (ui.Color{A: 0x14}) || l.Input != (ui.Color{A: 0x1a}) {
		t.Fatalf("translucent tokens lost alpha: border %v input %v", l.Border, l.Input)
	}
	if d.Ring != (ui.Color{R: 0x73, G: 0x73, B: 0x73, A: 255}) {
		t.Fatalf("dark ring %v", d.Ring)
	}
}

func TestMonochromeSwitchAndFocusTokens(t *testing.T) {
	accent := ui.Hex("#7aaaff")
	for _, s := range []Scheme{Light, Dark} {
		tk := Resolve(s, accent, ui.Color{})
		sw := tk.SwitchColors()
		bg := Base(s).Background
		if c := Contrast(sw.OnThumb, sw.OnTrack); c < 3.5 {
			t.Fatalf("scheme %d switch ON contrast %.2f < 3.5 (thumb=%+v track=%+v)", s, c, sw.OnThumb, sw.OnTrack)
		}
		if s == Dark {
			if sw.OnTrack != Base(Dark).Primary {
				t.Fatalf("dark switch ON track = %+v, want neutral white %+v", sw.OnTrack, Base(Dark).Primary)
			}
			if sw.OffTrack == (ui.Color{}) || sw.OffThumb != DarkSwitchOffThumb {
				t.Fatalf("dark switch OFF = (%+v, %+v), want visible track + %+v", sw.OffTrack, sw.OffThumb, DarkSwitchOffThumb)
			}
		}
		if tk.Primary != accent {
			t.Fatalf("scheme %d Primary = %+v, want Host accent %+v", s, tk.Primary, accent)
		}
		if tk.Ring != FocusRing(s) || tk.SidebarRing != FocusRing(s) {
			t.Fatalf("scheme %d Ring=%+v SidebarRing=%+v, want FocusRing %+v", s, tk.Ring, tk.SidebarRing, FocusRing(s))
		}
		if c := Contrast(tk.Ring.Over(bg), bg); c < 3.0 {
			t.Fatalf("scheme %d FocusRing %+v on %+v contrast %.2f < 3.0", s, tk.Ring, bg, c)
		}
		border := tk.InputFocusBorder()
		cardBg := Base(s).Card
		if c := Contrast(border.Over(cardBg), cardBg); c < 3.0 {
			t.Fatalf("scheme %d InputFocusBorder %+v on %+v contrast %.2f < 3.0", s, border, cardBg, c)
		}
	}
}

func TestAccentOverrideIsReadable(t *testing.T) {
	for _, accent := range []ui.Color{
		ui.Hex("#4176e6"), ui.Hex("#4d6bfe"), ui.Hex("#7aaaff"), ui.Hex("#52525b"), ui.Hex("#ffff00"), ui.Hex("#777777"), ui.Hex("#000000"), ui.Hex("#ffffff"), ui.Hex("#e11d48"),
	} {
		for _, s := range []Scheme{Light, Dark} {
			tk := Resolve(s, accent, ui.Color{})
			wantRing := FocusRing(s)
			if tk.Primary != accent || tk.Ring != wantRing || tk.SidebarRing != wantRing {
				t.Fatalf("scheme %d accent %v: primary=%v ring=%v sidebarRing=%v wantRing=%v", s, accent, tk.Primary, tk.Ring, tk.SidebarRing, wantRing)
			}
			if c := Contrast(tk.PrimaryForeground, tk.Primary); c < 4.5 {
				t.Fatalf("accent %v foreground %v contrast %.2f", accent, tk.PrimaryForeground, c)
			}
			bg := Base(s).Background
			glassBg := ui.Color{R: 208, G: 220, B: 229, A: 255}
			if s == Dark {
				glassBg = ui.Color{R: 32, G: 34, B: 40, A: 255}
			}
			if c := Contrast(tk.Ring.Over(bg), bg); c < 3.0 {
				t.Fatalf("scheme %d accent %v ring %v on solid bg %v contrast %.2f < 3.0", s, accent, tk.Ring, bg, c)
			}
			if c := Contrast(tk.Ring.Over(glassBg), glassBg); c < 3.0 {
				t.Fatalf("scheme %d accent %v ring %v on glass bg %v contrast %.2f < 3.0", s, accent, tk.Ring, glassBg, c)
			}
		}
	}
	for _, s := range []Scheme{Light, Dark} {
		tk := Resolve(s, ui.Transparent, ui.Color{})
		if tk.Primary != Base(s).Primary {
			t.Fatalf("scheme %d transparent accent should keep coss primary", s)
		}
		bg := Base(s).Background
		if c := Contrast(tk.Ring.Over(bg), bg); c < 3.0 {
			t.Fatalf("scheme %d neutral default ring %v on %v contrast %.2f < 3.0", s, tk.Ring, bg, c)
		}
		if c := Contrast(tk.SidebarRing.Over(bg), bg); c < 3.0 {
			t.Fatalf("scheme %d neutral default sidebar ring %v on %v contrast %.2f < 3.0", s, tk.SidebarRing, bg, c)
		}
	}
}

func TestResolveOnAccentContrastGuard(t *testing.T) {
	// Accessible onAccent (>= 4.5:1) is preserved verbatim.
	accent := ui.Hex("#2f63d4")
	goodFG := ui.Hex("#f5f5f5")
	tk := Resolve(Light, accent, goodFG)
	if tk.PrimaryForeground != goodFG || tk.SidebarPrimaryForeground != goodFG {
		t.Fatalf("accessible onAccent %v was replaced with %v / %v", goodFG, tk.PrimaryForeground, tk.SidebarPrimaryForeground)
	}

	// Low-contrast opaque and translucent onAccent (< 4.5:1) fall back to ReadableOn(accent).
	for _, tc := range []struct {
		name     string
		scheme   Scheme
		accent   ui.Color
		onAccent ui.Color
	}{
		{"white on light blue", Dark, ui.Hex("#7aaaff"), ui.RGB(255, 255, 255)},
		{"white on yellow", Light, ui.Hex("#facc15"), ui.RGB(255, 255, 255)},
		{"dark on dark blue", Light, ui.Hex("#1d4ed8"), ui.Hex("#111827")},
		{"translucent white on blue", Light, ui.Hex("#2f63d4"), ui.RGBA(255, 255, 255, 0.35)},
	} {
		got := Resolve(tc.scheme, tc.accent, tc.onAccent)
		want := ReadableOn(tc.accent)
		if got.PrimaryForeground != want || got.SidebarPrimaryForeground != want {
			t.Errorf("%s: got primaryFG=%v sidebarFG=%v, want ReadableOn %v", tc.name, got.PrimaryForeground, got.SidebarPrimaryForeground, want)
		}
		if ratio := Contrast(got.PrimaryForeground, got.Primary); ratio < 4.5 {
			t.Errorf("%s: fallback contrast %.2f < 4.5", tc.name, ratio)
		}
	}
}

func TestGlassSwitchDefaultsOff(t *testing.T) {
	if GlassEnabled() {
		t.Fatal("glass must default off")
	}
	tk := Lookup(Light, ui.Hex("#4176e6"), ui.Color{})
	if tk.Glass || tk.Card.A != 255 {
		t.Fatalf("opaque surfaces expected, got %+v", tk.Card)
	}
	SetGlass(true, func(_ Scheme, p *Palette) { p.Card = p.Card.Alpha(0.5) })
	defer SetGlass(false, nil)
	if tk := Lookup(Light, ui.Hex("#4176e6"), ui.Color{}); !tk.Glass || tk.Card.A == 255 {
		t.Fatalf("glass filter not applied")
	}
}

func TestBezier(t *testing.T) {
	for _, x := range []float32{0, 0.25, 0.5, 0.75, 1} {
		if v := CurveLinear.At(x); v != x {
			t.Fatalf("linear %v → %v", x, v)
		}
	}
	// CSS `ease` (0.25, 0.1, 0.25, 1) is 0.8024 at its midpoint.
	if v := (CubicBezier{0.25, 0.1, 0.25, 1}).At(0.5); v < 0.80 || v > 0.805 {
		t.Fatalf("ease(0.5) = %v", v)
	}
	if v := CurveDrawer.At(0.2); v < 0.5 {
		t.Fatalf("drawer curve should be front-loaded, got %v", v)
	}
}

func TestMotionTables(t *testing.T) {
	if tr := TransitionFor("button/button"); tr.Props != "box-shadow" || tr.Duration != DurationDefault {
		t.Fatalf("button transition %+v", tr)
	}
	if d := EnterOf("dialog/dialog-popup"); !d.HasOpacity || d.Scale != 0.98 {
		t.Fatalf("dialog enter %+v", d)
	}
	if d := EnterOf("sheet/sheet-popup[when:side === \"right\"]"); d.TranslateX != 32 {
		t.Fatalf("sheet right enter %+v", d)
	}
}

func TestForReadsTheme(t *testing.T) {
	var got *Tokens
	tt := ui.NewTester(func(c *ui.Context) {
		th := *c.Theme()
		th.Dark, th.Accent = true, ui.Hex("#7aaaff")
		c.SetTheme(&th)
		got = For(c)
	}, 50, 50)
	_ = tt
	if got == nil || !got.IsDark() || got.Primary != ui.Hex("#7aaaff") {
		t.Fatalf("For: %+v", got)
	}
}

func TestCodeAndTerminalTokens(t *testing.T) {
	if TerminalANSIPalette[0] != ui.Hex("#1d1f21") || TerminalANSIPalette[15] != ui.Hex("#eaeaea") {
		t.Fatalf("terminal ANSI endpoints mismatch: %v %v", TerminalANSIPalette[0], TerminalANSIPalette[15])
	}
	if TerminalCursor(false) != ui.RGB(38, 56, 78) || TerminalCursor(true) != ui.RGB(180, 203, 255) {
		t.Fatalf("terminal cursor mismatch: light=%v dark=%v", TerminalCursor(false), TerminalCursor(true))
	}
	if TerminalSelection(false) != ui.RGBA(37, 63, 99, .2) || TerminalSelection(true) != ui.RGBA(180, 203, 255, .25) {
		t.Fatalf("terminal selection mismatch: light=%v dark=%v", TerminalSelection(false), TerminalSelection(true))
	}
	light, dark := SyntaxColors(false), SyntaxColors(true)
	if light.Keyword != ui.Hex("#d6336c") || dark.Keyword != ui.Hex("#faa2c1") {
		t.Fatalf("syntax keyword mismatch: light=%v dark=%v", light.Keyword, dark.Keyword)
	}
	if InlineCodeFill(false).A == 0 || InlineCodeFill(true).A == 0 || InlineCodeBorder(false).A == 0 || InlineCodeBorder(true).A == 0 {
		t.Fatalf("inline code fallback tokens must remain visible")
	}
	if MarkdownLink(false) != ui.Hex("#4176e6") || MarkdownLink(true) != ui.Hex("#6ea8ff") {
		t.Fatalf("markdown link mismatch: light=%v dark=%v", MarkdownLink(false), MarkdownLink(true))
	}
}
