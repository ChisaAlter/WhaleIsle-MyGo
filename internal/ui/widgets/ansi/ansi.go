// Package ansi projects terminal output into inert styled text. It never
// executes escape commands, follows links or changes the host terminal.
package ansi

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"golang.org/x/text/width"

	"whaleisle/internal/ui/design"
)

// Palette resolves basic foreground colors to the surface's semantic tokens.
// Runs with explicit backgrounds keep their literal foreground/background pair.
type Palette struct {
	Primary, Tertiary, Background, DimBase ui.Color
	Error, ErrorSecondary                  ui.Color
	Success, SuccessSecondary              ui.Color
	Warning, WarningSecondary              ui.Color
	Business                               ui.Color
	BrightBlue, Cyan, BrightCyan           ui.Color
	Magenta, BrightMagenta                 ui.Color
}

type sgr struct {
	fg, bg                             ui.Color
	bold, dim, italic, reverse, hidden bool
	decorations                        string
}

type cell struct {
	text         string
	state        sgr
	wide, spacer bool
}

var osc = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?`)

// Parse replays carriage return, backspace and erase-in-line, then returns the
// visible styled lines. One final newline is a terminator rather than a row.
// The original raw output remains the caller's clipboard payload.
func Parse(raw string, palette Palette) [][]ui.Span {
	raw = osc.ReplaceAllString(raw, "")
	state := sgr{}
	lines := [][]ui.Span{}
	for _, line := range strings.Split(raw, "\n") {
		text := []rune(strings.TrimRight(line, "\r"))
		columns := []cell{}
		cursor := 0
		ensure := func(index int) {
			for len(columns) <= index {
				columns = append(columns, cell{text: " "})
			}
		}
		clear := func(index int) {
			ensure(index)
			if columns[index].spacer && index > 0 {
				columns[index-1] = cell{text: " ", state: state}
			} else if columns[index].wide && index+1 < len(columns) && columns[index+1].spacer {
				columns[index+1] = cell{text: " ", state: state}
			}
			columns[index] = cell{text: " ", state: state}
		}
		for at := 0; at < len(text); at++ {
			char := text[at]
			if char == 27 {
				if at+1 >= len(text) {
					continue
				}
				if text[at+1] == ']' {
					at += 2
					for at < len(text) && text[at] != 7 && text[at] != 27 {
						at++
					}
					if at < len(text) && text[at] == 27 && at+1 < len(text) && text[at+1] == '\\' {
						at++
					}
					continue
				}
				if text[at+1] == '[' {
					end := at + 2
					for end < len(text) && text[end] >= 0x30 && text[end] <= 0x3f {
						end++
					}
					params := string(text[at+2 : end])
					for end < len(text) && text[end] >= 0x20 && text[end] <= 0x2f {
						end++
					}
					if end < len(text) && text[end] >= 0x40 && text[end] <= 0x7e {
						switch text[end] {
						case 'm':
							state = foldSGR(state, params)
						case 'K':
							mode := strings.Split(params, ";")[0]
							if mode == "1" {
								for n := 0; n <= cursor; n++ {
									clear(n)
								}
							} else if mode == "2" {
								columns = nil
							} else if cursor < len(columns) {
								columns = columns[:cursor]
							}
						}
						at = end
					} else {
						at = end - 1
					}
					continue
				}
				at++
				for at < len(text) && text[at] >= 0x20 && text[at] <= 0x2f {
					at++
				}
				if at < len(text) && (text[at] < 0x30 || text[at] > 0x7e) {
					at--
				}
				continue
			}
			switch char {
			case '\r':
				cursor = 0
				continue
			case '\b':
				cursor = max(0, cursor-1)
				continue
			case '\t':
				stop := cursor + 8 - cursor%8
				for ; cursor < stop; cursor++ {
					ensure(cursor)
				}
				continue
			}
			if char < 32 || char == 127 {
				continue
			}
			if unicode.Is(unicode.Mn, char) || unicode.Is(unicode.Me, char) || unicode.Is(unicode.Cf, char) {
				if cursor > 0 && cursor-1 < len(columns) {
					columns[cursor-1].text += string(char)
				}
				continue
			}
			clear(cursor)
			wide := wideRune(char)
			columns[cursor] = cell{text: string(char), state: state, wide: wide}
			cursor++
			if wide {
				ensure(cursor)
				columns[cursor] = cell{state: state, spacer: true}
				cursor++
			}
		}
		spans := []ui.Span{}
		var previous sgr
		for index, cell := range columns {
			if cell.spacer && (index == 0 || !columns[index-1].wide) {
				cell.text = " "
			}
			if len(spans) > 0 && cell.state == previous {
				spans[len(spans)-1].Text += cell.text
			} else {
				span := styledSpan(cell.state, palette)
				span.Text = cell.text
				spans = append(spans, span)
				previous = cell.state
			}
		}
		lines = append(lines, spans)
	}
	if len(lines) > 1 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func wideRune(char rune) bool {
	kind := width.LookupRune(char).Kind()
	return kind == width.EastAsianWide || kind == width.EastAsianFullwidth || unicode.Is(unicode.Han, char) || unicode.Is(unicode.Hiragana, char) || unicode.Is(unicode.Katakana, char) || unicode.Is(unicode.Hangul, char)
}

func foldSGR(state sgr, params string) sgr {
	codes := strings.Split(params, ";")
	for n := 0; n < len(codes); n++ {
		code, _ := strconv.Atoi(codes[n])
		switch {
		case code == 0:
			state = sgr{}
		case code == 1:
			state.bold = true
		case code == 2:
			state.dim = true
		case code == 3:
			state.italic = true
		case code == 4 || code == 9:
			marker := string(rune('0' + code))
			if !strings.Contains(state.decorations, marker) {
				state.decorations += marker
			}
		case code == 7:
			state.reverse = true
		case code == 8:
			state.hidden = true
		case code == 22:
			state.bold, state.dim = false, false
		case code == 23:
			state.italic = false
		case code == 24:
			state.decorations = strings.ReplaceAll(state.decorations, "4", "")
		case code == 27:
			state.reverse = false
		case code == 28:
			state.hidden = false
		case code == 29:
			state.decorations = strings.ReplaceAll(state.decorations, "9", "")
		case code == 39:
			state.fg = ui.Color{}
		case code == 49:
			state.bg = ui.Color{}
		case code >= 30 && code <= 37:
			state.fg = color256(code - 30)
		case code >= 40 && code <= 47:
			state.bg = color256(code - 40)
		case code >= 90 && code <= 97:
			state.fg = color256(code - 90 + 8)
		case code >= 100 && code <= 107:
			state.bg = color256(code - 100 + 8)
		case code == 38 || code == 48:
			color := ui.Color{}
			if n+2 < len(codes) && codes[n+1] == "5" {
				value, err := strconv.Atoi(codes[n+2])
				if err == nil && value >= 0 && value <= 255 {
					color = color256(value)
				}
				n += 2
			} else if n+4 < len(codes) && codes[n+1] == "2" {
				r, _ := strconv.Atoi(codes[n+2])
				g, _ := strconv.Atoi(codes[n+3])
				b, _ := strconv.Atoi(codes[n+4])
				color = design.OpaqueRGB(uint8(max(0, min(255, r))), uint8(max(0, min(255, g))), uint8(max(0, min(255, b))))
				n += 4
			}
			if code == 38 {
				state.fg = color
			} else {
				state.bg = color
			}
		}
	}
	return state
}

func color256(index int) ui.Color {
	if index < 16 {
		return design.ANSIBasicPalette[index]
	}
	if index >= 232 {
		v := uint8(8 + 10*(index-232))
		return design.OpaqueRGB(v, v, v)
	}
	cube := [6]uint8{0, 95, 135, 175, 215, 255}
	index -= 16
	return design.OpaqueRGB(cube[index/36], cube[index/6%6], cube[index%6])
}

func styledSpan(state sgr, p Palette) ui.Span {
	fg, bg := state.fg, state.bg
	if state.reverse {
		if fg.A == 0 {
			fg = p.Primary
		}
		if bg.A == 0 {
			bg = p.Background
		}
		fg, bg = bg, fg
	}
	if bg.A == 0 {
		switch fg {
		case color256(0), color256(7), color256(15):
			fg = p.Primary
		case color256(8):
			fg = p.Tertiary
		case color256(1):
			fg = p.Error
		case color256(9):
			fg = p.ErrorSecondary
		case color256(2):
			fg = p.Success
		case color256(10):
			fg = p.SuccessSecondary
		case color256(3):
			fg = p.Warning
		case color256(11):
			fg = p.WarningSecondary
		case color256(4):
			fg = p.Business
		case color256(5):
			fg = contrastSafeANSI(p.Background, p.Primary, p.Magenta, design.TW.Fuchsia700, design.TW.Fuchsia800, design.TW.Fuchsia400, design.TW.Fuchsia300, p.Primary)
		case color256(12):
			fg = contrastSafeANSI(p.Background, p.Primary, p.BrightBlue, p.Business, p.Primary)
		case color256(13):
			fg = contrastSafeANSI(p.Background, p.Primary, p.BrightMagenta, p.Magenta, design.TW.Fuchsia800, design.TW.Fuchsia700, design.TW.Fuchsia300, design.TW.Fuchsia400, p.Primary)
		case color256(6):
			fg = contrastSafeANSI(p.Background, p.Primary, p.Cyan, p.Business, p.Primary)
		case color256(14):
			fg = contrastSafeANSI(p.Background, p.Primary, p.BrightCyan, p.Cyan, p.BrightBlue, p.Business, p.Primary)
		}
	}
	if state.hidden {
		if bg.A == 0 {
			fg = p.Background
		} else {
			fg = bg
		}
	}
	if state.dim {
		if fg.A == 0 {
			fg = p.DimBase
		}
		fg.A = uint8(float32(fg.A) * .7)
	}
	span := ui.Span{Color: fg, Background: bg, Italic: state.italic}
	if state.bold {
		span.Weight = 700
	}
	if strings.HasSuffix(state.decorations, "4") {
		span.Underline = true
	} else if strings.HasSuffix(state.decorations, "9") {
		span.Strikethrough = true
	}
	return span
}

func contrastSafeANSI(bg, primary ui.Color, candidates ...ui.Color) ui.Color {
	effBG := effectiveANSIBackground(bg, primary)
	for _, cand := range candidates {
		if cand.A == 0 {
			continue
		}
		if effBG.A == 0 || design.Contrast(cand, effBG) >= 4.5 {
			return cand
		}
	}
	if effBG.A != 0 {
		return design.ReadableOn(effBG)
	}
	return primary
}

func effectiveANSIBackground(bg, primary ui.Color) ui.Color {
	if bg.A == 0 || bg.A == 255 {
		return bg
	}
	white := design.OpaqueRGB(255, 255, 255)
	black := design.OpaqueRGB(0, 0, 0)
	base := black
	if primary.A != 0 && design.Contrast(primary, white) >= design.Contrast(primary, black) {
		base = white
	}
	alpha := float64(bg.A) / 255
	blend := func(fg, under uint8) uint8 {
		return uint8(float64(fg)*alpha + float64(under)*(1-alpha) + 0.5)
	}
	return design.OpaqueRGB(blend(bg.R, base.R), blend(bg.G, base.G), blend(bg.B, base.B))
}
