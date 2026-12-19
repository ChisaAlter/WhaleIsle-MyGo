package ansi

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
)

func plain(lines [][]ui.Span) string {
	parts := []string{}
	for _, line := range lines {
		var text strings.Builder
		for _, span := range line {
			text.WriteString(span.Text)
		}
		parts = append(parts, text.String())
	}
	return strings.Join(parts, "\n")
}

func TestReplayControlsWideColumnsAndTerminator(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"100%\rOK", "OK0%"}, {"abc\bX", "abX"}, {"abc\r\x1b[Kxy", "xy"}, {"界x\rA", "A x"},
		{"e\u0301x\rA", "Ax"}, {"a\tb", "a       b"}, {"\x1b]8;;https://inert.invalid\x07text\x1b]8;;\x1b\\", "text"},
		{"line\n\x1b[0m", "line"}, {"line\n\n", "line\n"}, {"\x1b[0m\x1b]0;title\x07", ""},
	} {
		if got := plain(Parse(tc.raw, Palette{})); got != tc.want {
			t.Fatalf("%q→%q want %q", tc.raw, got, tc.want)
		}
	}
}

func TestForegroundTokensAndExplicitBackgroundLiteralPair(t *testing.T) {
	p := Palette{Primary: ui.RGB(1, 2, 3), Error: ui.RGB(4, 5, 6), ErrorSecondary: ui.RGB(7, 8, 9), Background: ui.RGB(10, 11, 12), DimBase: ui.RGB(13, 14, 15)}
	line := Parse("\x1b[31mred\x1b[91mbright\x1b[39mplain\x1b[31;47mpair\x1b[0m", p)[0]
	if len(line) != 4 || line[0].Color != p.Error || line[1].Color != p.ErrorSecondary || line[2].Color.A != 0 || line[3].Color != ui.RGB(187, 0, 0) || line[3].Background != ui.RGB(187, 187, 187) {
		t.Fatalf("colors: %+v", line)
	}
	line = Parse("\x1b[1;3;4;9mboth\x1b[29munderline\x1b[22;23;24mplain", p)[0]
	if len(line) != 3 || line[0].Weight != 700 || !line[0].Italic || !line[0].Strikethrough || line[0].Underline || !line[1].Underline || line[2].Weight != 0 || line[2].Italic || line[2].Underline {
		t.Fatalf("decorations: %+v", line)
	}
	line = Parse("\x1b[38;2;10;20;30mtruecolor\x1b[39;2mdim\x1b[22;8mhidden", p)[0]
	if len(line) != 3 || line[0].Color != ui.RGB(10, 20, 30) || line[1].Color.A != 178 || line[2].Color != p.Background {
		t.Fatalf("color/dim/hidden: %+v", line)
	}
}

func TestReverseVideoSwapsDefaultPrimaryAndBackground(t *testing.T) {
	p := Palette{
		Primary:    ui.RGB(20, 22, 26),
		Background: ui.RGB(248, 249, 250),
	}
	line := Parse("\x1b[7mreversed\x1b[27mnormal", p)[0]
	if len(line) != 2 {
		t.Fatalf("expected 2 spans, got %+v", line)
	}
	if line[0].Color != p.Background || line[0].Background != p.Primary {
		t.Fatalf("SGR 7 on default text = (fg=%+v bg=%+v), want (fg=%+v bg=%+v)", line[0].Color, line[0].Background, p.Background, p.Primary)
	}
	if line[1].Color.A != 0 || line[1].Background.A != 0 {
		t.Fatalf("SGR 27 did not restore default unset colors: %+v", line[1])
	}
}

func TestAdaptiveBlueCyanContrastOnLightAndDarkDesignTokens(t *testing.T) {
	for _, scheme := range []struct {
		name   string
		scheme design.Scheme
	}{
		{name: "light", scheme: design.Light},
		{name: "dark", scheme: design.Dark},
	} {
		t.Run(scheme.name, func(t *testing.T) {
			tok := design.Resolve(scheme.scheme, ui.Color{}, ui.Color{})
			magenta, brightMagenta := design.TW.Fuchsia700, design.TW.Fuchsia800
			if tok.IsDark() {
				magenta, brightMagenta = design.TW.Fuchsia400, design.TW.Fuchsia300
			}
			surfaces := []struct {
				name    string
				bg      ui.Color
				primary ui.Color
			}{
				{name: "code", bg: tok.Code, primary: tok.CodeForeground},
				{name: "muted", bg: tok.Muted, primary: tok.Foreground},
			}
			cases := []struct {
				name string
				raw  string
			}{
				{name: "sgr5_magenta", raw: "\x1b[35mmagenta\x1b[0m"},
				{name: "sgr6_cyan", raw: "\x1b[36mcyan\x1b[0m"},
				{name: "sgr7_white", raw: "\x1b[37mwhite\x1b[0m"},
				{name: "sgr12_bright_blue", raw: "\x1b[94mblue\x1b[0m"},
				{name: "sgr13_bright_magenta", raw: "\x1b[95mbright-magenta\x1b[0m"},
				{name: "sgr14_bright_cyan", raw: "\x1b[96mbright-cyan\x1b[0m"},
			}
			for _, surface := range surfaces {
				effBG := effectiveANSIBackground(surface.bg, surface.primary)
				p := Palette{
					Primary:       surface.primary,
					Tertiary:      tok.MutedForeground,
					Background:    surface.bg,
					DimBase:       surface.primary,
					Business:      tok.Primary,
					BrightBlue:    tok.InfoForeground,
					Cyan:          tok.InfoForeground,
					BrightCyan:    tok.Info,
					Magenta:       magenta,
					BrightMagenta: brightMagenta,
				}
				for _, tc := range cases {
					spans := Parse(tc.raw, p)[0]
					if len(spans) != 1 {
						t.Fatalf("%s on %s/%s: expected 1 span, got %+v", tc.name, scheme.name, surface.name, spans)
					}
					if tc.name == "sgr7_white" && spans[0].Color != surface.primary {
						t.Fatalf("%s on %s/%s: got fg=%+v want primary=%+v", tc.name, scheme.name, surface.name, spans[0].Color, surface.primary)
					}
					ratio := design.Contrast(spans[0].Color, effBG)
					if ratio < 4.5 {
						t.Fatalf("%s on %s/%s background %+v (eff=%+v): fg=%+v contrast=%.2f < 4.5", tc.name, scheme.name, surface.name, surface.bg, effBG, spans[0].Color, ratio)
					}
				}

				// Fallback when caller omits Magenta and BrightMagenta tokens.
				fallbackPalette := p
				fallbackPalette.Magenta = ui.Color{}
				fallbackPalette.BrightMagenta = ui.Color{}
				for _, tc := range []struct {
					name string
					raw  string
				}{
					{name: "fallback_sgr5_magenta", raw: "\x1b[35mmagenta\x1b[0m"},
					{name: "fallback_sgr13_bright_magenta", raw: "\x1b[95mbright-magenta\x1b[0m"},
				} {
					spans := Parse(tc.raw, fallbackPalette)[0]
					if len(spans) != 1 || spans[0].Color.A == 0 {
						t.Fatalf("%s on %s/%s: expected opaque fallback span, got %+v", tc.name, scheme.name, surface.name, spans)
					}
					ratio := design.Contrast(spans[0].Color, effBG)
					if ratio < 4.5 {
						t.Fatalf("%s on %s/%s background %+v (eff=%+v): fg=%+v contrast=%.2f < 4.5", tc.name, scheme.name, surface.name, surface.bg, effBG, spans[0].Color, ratio)
					}
				}
			}

			// Explicit background pair preserves literal VGA ANSI colors.
			pair := Parse("\x1b[35;47mpair\x1b[0m", Palette{
				Primary:       tok.CodeForeground,
				Background:    tok.Code,
				Magenta:       magenta,
				BrightMagenta: brightMagenta,
			})[0]
			if len(pair) != 1 || pair[0].Color != design.ANSIBasicPalette[5] || pair[0].Background != design.ANSIBasicPalette[7] {
				t.Fatalf("explicit background pair on %s = %+v, want fg=%+v bg=%+v", scheme.name, pair, design.ANSIBasicPalette[5], design.ANSIBasicPalette[7])
			}
		})
	}
}
