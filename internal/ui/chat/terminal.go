package chat

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/ansi"
)

const (
	terminalLineHeight      = 18
	terminalHeaderMaxHeight = 168 // CSS max-height150 + padding9 on each edge.
	terminalMaxHeight       = 248 // CSS max-height224 + padding12 on each edge.
)

func terminalDescription(m *toolTerminalModel) string {
	if m.SessionID != "" {
		return fmt.Sprintf(i18n.T(i18n.KeyToolTerminalSession), m.SessionID)
	}
	return m.Description
}

func terminalCommand(m *toolTerminalModel) string {
	if m.SessionID != "" && m.Command == "" {
		return i18n.T(i18n.KeyToolTerminalSend)
	}
	return m.Command
}

func terminalExitText(m *toolTerminalModel) string {
	if m == nil || m.Background || m.Running {
		return ""
	}
	if m.HasSignal {
		return fmt.Sprintf(i18n.T(i18n.KeyToolTerminalSignal), m.Signal)
	}
	if m.MissingExit {
		return i18n.T(i18n.KeyToolTerminalNoExit)
	}
	if m.HasExit && m.ExitCode != 0 {
		return fmt.Sprintf(i18n.T(i18n.KeyToolTerminalExit), strconv.FormatFloat(m.ExitCode, 'f', -1, 64))
	}
	return ""
}

func terminalExpandRestLabel(n int) string {
	return fmt.Sprintf(referenceCopy("… %d more lines", "… 其余 %d 行"), n)
}

func terminalExpandAriaLabel(n int) string {
	return fmt.Sprintf(referenceCopy("Expand the remaining %d output lines", "展开其余 %d 行输出"), n)
}

func terminalCollapseAriaLabel() string {
	return referenceCopy("Collapse output", "收起输出")
}

func terminalPrompt(cwd, home string) string {
	if cwd == "" {
		return "$"
	}
	trimmed := strings.TrimRight(cwd, `/\`)
	if home != "" && trimmed == strings.TrimRight(home, `/\`) {
		return "~"
	}
	if n := strings.LastIndexAny(trimmed, `/\`); n >= 0 {
		trimmed = trimmed[n+1:]
	}
	if trimmed == "" {
		return cwd
	}
	return trimmed
}

func terminalPalette(c *ui.Context) ansi.Palette {
	t := design.For(c)
	magenta, brightMagenta := design.TW.Fuchsia700, design.TW.Fuchsia800
	if t.IsDark() {
		magenta, brightMagenta = design.TW.Fuchsia400, design.TW.Fuchsia300
	}
	return ansi.Palette{
		Primary:          t.CodeForeground,
		Tertiary:         t.MutedForeground,
		Background:       t.Code,
		DimBase:          t.CodeForeground,
		Error:            t.DestructiveForeground,
		ErrorSecondary:   t.Destructive,
		Success:          t.SuccessForeground,
		SuccessSecondary: t.Success,
		Warning:          t.WarningForeground,
		WarningSecondary: t.Warning,
		Business:         t.Primary,
		BrightBlue:       t.InfoForeground,
		Cyan:             t.InfoForeground,
		BrightCyan:       t.Info,
		Magenta:          magenta,
		BrightMagenta:    brightMagenta,
	}
}

func terminalVisible(lines [][]ui.Span) bool {
	for _, line := range lines {
		for _, span := range line {
			if strings.TrimSpace(span.Text) != "" {
				return true
			}
		}
	}
	return false
}

// terminalCard draws only validated shell/terminal_send data. The command and
// output scroll independently; clipboard payload is the exact parsed output.
func terminalCard(c *ui.Context, st ToolCardStyle, key string, m *toolTerminalModel, home string, readOnly bool) {
	t := design.For(c)
	palette := terminalPalette(c)
	background, stroke, secondary := t.Code, t.Border, t.Foreground
	border := float32(max(1, math.Floor(.5*float64(c.DeviceScale()))) / float64(c.DeviceScale()))
	lines := ansi.Parse(m.Output, palette)
	visible := terminalVisible(lines)
	hasBody := !m.Background && (!m.Running || visible)
	showCopy := !m.Background && !m.Running && visible
	command := terminalCommand(m)
	command = strings.TrimSuffix(command, "\n")
	commandLines := strings.Split(command, "\n")
	font := theme.RenderPreferences().Code.Family
	card := ui.Column(c.Key("terminal:"+key)).MinWidth(0).Shrink(0).Margin(design.Sp(1), 0, design.Sp(1), design.Sp(1)).
		Border(border, stroke).Radius(design.RadiusXL2).Background(background).Clip().Label(i18n.T(i18n.KeyToolTerminalOutput))
	copied := ui.Local(card, "copied-until", func() time.Time { return time.Time{} })
	copying := c.Now().Before(*copied)
	if copying {
		c.After(copied.Sub(c.Now()))
	}
	card.Children(func() {
		banner := ui.Box(c.Key("banner")).FillWidth().MinWidth(0).Shrink(0).Clip().Label(i18n.T(i18n.KeyToolTerminalBanner))
		position := ui.Local(banner, "position", func() ui.ScrollState { return ui.ScrollState{} })
		status, copyText := terminalExitText(m), i18n.T(i18n.KeyChatToolCopy)
		if copying {
			copyText = i18n.T(i18n.KeyMarkdownCopied)
		}
		controlsWidth := float32(0)
		if status != "" {
			width, _ := c.MeasureText(0, ui.Span{Text: status, Font: theme.RenderPreferences().Chat.Family, Size: 12})
			controlsWidth += width + 16
		}
		if showCopy {
			width, _ := c.MeasureText(0, ui.Span{Text: copyText, Font: theme.RenderPreferences().Chat.Family, Size: 13})
			if controlsWidth > 0 {
				controlsWidth += 12
			}
			controlsWidth += width
		}
		rightPadding := design.Sp(3.5)
		if controlsWidth > 0 {
			rightPadding += controlsWidth + design.Sp(3)
		}
		banner.Children(func() {
			ui.Scroll(c.Key("header")).TrackScroll(position).FillWidth().MinWidth(0).MaxHeight(terminalHeaderMaxHeight).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).Padding(design.Sp(2.25), rightPadding, design.Sp(2.25), design.Sp(7.5)).AlignItems(ui.Start).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(0).Selectable().Children(func() {
						for index, line := range commandLines {
							ui.Row(c.Key(strconv.Itoa(index))).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Start).Children(func() {
								if index == 0 && (!m.Background || m.Running) {
									terminalRunState(c, m, palette).Absolute().Left(-22).Top((terminalLineHeight - terminalRunStateSize(m)) / 2)
								}
								prompt := "$"
								if index == 0 {
									prompt = terminalPrompt(m.Cwd, home)
								}
								ui.Text(c, prompt).Font(font).FontSize(11).FixedLineHeight(terminalLineHeight).TextColor(t.MutedForeground).NoWrap().Shrink(0).Unselectable()
								ui.Text(c, line).Font(font).FontSize(11).FixedLineHeight(terminalLineHeight).TextColor(t.CodeForeground).
									Grow(1).MinWidth(0).Selectable().Description(fmt.Sprintf(i18n.T(i18n.KeyToolTerminalLine), index+1))
							})
						}
					})
				})
			})
			if controlsWidth > 0 {
				// CSS sticky: reserve the normal header width and retain its 9px
				// inset until scrolling passes it, then clamp controls to top0.
				ui.Row(c.Key("controls")).Absolute().Top(max(float32(0), 9-position.Y)).Right(14).Height(18).Gap(design.Sp(3)).AlignItems(ui.Start).Children(func() {
					if status != "" {
						ui.Box(c).Shrink(0).Padding(0, design.Sp(2), 0, design.Sp(2)).Radius(design.RadiusFull).Background(t.Muted).Label(i18n.T(i18n.KeyToolTerminalStatus)).Children(func() {
							ui.Text(c, status).Font(theme.RenderPreferences().Chat.Family).FontSize(design.TextXS.Size).FixedLineHeight(18).NoWrap().TextColor(palette.Error)
						})
					}
					if showCopy {
						text := i18n.T(i18n.KeyChatToolCopy)
						if copying {
							text = i18n.T(i18n.KeyMarkdownCopied)
						}
						button := ui.ButtonBase(c.Key("copy")).Label(text).Tooltip(text).Background(ui.Transparent).TextColor(secondary).
							Height(18).Shrink(0).MinWidth(0).Padding(0).Font(theme.RenderPreferences().Chat.Family).FontSize(13).Cursor(ui.CursorPointer)
						button.Children(func() { ui.Text(c, text).FontSize(13).FixedLineHeight(18).NoWrap().TextColor(secondary) })
						if button.Clicked() && !copying {
							if readOnly {
								c.Services().WriteClipboard(m.Output)
							} else {
								c.WriteClipboard(m.Output)
							}
							*copied = c.Now().Add(time.Second)
							c.Invalidate()
						}
					}
				})
			}
		})
		if hasBody {
			ui.Box(c).FillWidth().Height(border).Shrink(0).Background(t.Border)
			if !visible {
				ui.Box(c).MinWidth(0).Margin(0, 0, 0, design.Sp(7.5)).Padding(design.Sp(3), design.Sp(3.5), design.Sp(3), 0).Label(i18n.T(i18n.KeyToolTerminalNoOutput)).Children(func() {
					ui.Text(c, i18n.T(i18n.KeyToolTerminalNoOutput)).Font(font).FontSize(11).FixedLineHeight(16).TextColor(t.MutedForeground)
				})
			} else if m.FoldLines > 0 && len(lines) > m.FoldLines {
				expanded := ui.Local(card, "expanded-output", func() bool { return false })
				visibleLines := lines
				remaining := len(lines) - m.FoldLines
				if !*expanded {
					visibleLines = lines[:m.FoldLines]
				}
				ui.Column(c.Key("output-folded")).MinWidth(0).Margin(0, 0, 0, design.Sp(7.5)).Label(i18n.T(i18n.KeyChatToolOutput)).Children(func() {
					spans := []ui.Span{}
					for index, line := range visibleLines {
						spans = append(spans, line...)
						if index+1 < len(visibleLines) {
							spans = append(spans, ui.Span{Text: "\n"})
						}
					}
					ui.RichText(c, spans...).Font(font).FontSize(11).FixedLineHeight(18).TextColor(t.CodeForeground).NoWrap().Selectable().
						Padding(design.Sp(3), design.Sp(3.5), design.Sp(1.5), 0).MinWidth(0).Shrink(0)
					if !*expanded {
						restText := terminalExpandRestLabel(remaining)
						restAria := terminalExpandAriaLabel(remaining)
						btn := coss.Button(c, "", coss.ButtonOptions{
							Variant: coss.ButtonGhost,
							Size:    coss.ButtonXS,
							Label:   restAria,
							Key:     "expand-rest",
							Content: func() { ui.Text(c, restText).FontSize(11).TextColor(t.MutedForeground) },
						}).Tooltip(restAria).Padding(0, design.Sp(3.5), design.Sp(2.5), 0)
						if btn.Clicked() {
							*expanded = true
						}
					} else {
						collapseText := i18n.T(i18n.KeyChatRowCollapse)
						collapseAria := terminalCollapseAriaLabel()
						btn := coss.Button(c, "", coss.ButtonOptions{
							Variant: coss.ButtonGhost,
							Size:    coss.ButtonXS,
							Label:   collapseAria,
							Key:     "collapse-rest",
							Content: func() { ui.Text(c, collapseText).FontSize(11).TextColor(t.MutedForeground) },
						}).Tooltip(collapseAria).Padding(0, design.Sp(3.5), design.Sp(2.5), 0)
						if btn.Clicked() {
							*expanded = false
						}
					}
				})
			} else {
				ui.ScrollBoth(c.Key("output")).MinWidth(0).Margin(0, 0, 0, design.Sp(7.5)).MaxHeight(terminalMaxHeight).Label(i18n.T(i18n.KeyChatToolOutput)).Children(func() {
					spans := []ui.Span{}
					for index, line := range lines {
						spans = append(spans, line...)
						if index+1 < len(lines) {
							spans = append(spans, ui.Span{Text: "\n"})
						}
					}
					ui.RichText(c, spans...).Font(font).FontSize(11).FixedLineHeight(18).TextColor(t.CodeForeground).NoWrap().Selectable().
						Padding(design.Sp(3), design.Sp(3.5), design.Sp(3), 0).MinWidth(0).Shrink(0)
				})
			}
		}
	})
}

func terminalRunStateSize(m *toolTerminalModel) float32 {
	if m.Running {
		return 14
	}
	return 10
}

// The loading arc is synchronized to UI time, like the installed spinner's
// document-time origin. Reduced motion draws its static 18/150 dash.
func terminalRunState(c *ui.Context, m *toolTerminalModel, p ansi.Palette) ui.Element {
	size := terminalRunStateSize(m)
	state := i18n.T(i18n.KeyToolTerminalDone)
	ink := p.Success
	if terminalExitText(m) != "" {
		state, ink = toolRowStatusLabel("error"), p.Error
	}
	if m.Running {
		state, ink = toolRowStatusLabel("running"), p.Tertiary
	}
	el := ui.Box(c).Size(size, size).Shrink(0).Role(ui.RoleStatus).Label(state)
	reduced := c.Preferences().ReduceMotion
	el.Draw(func(painter *ui.Painter, r ui.Rect) {
		if !m.Running {
			painter.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 2, W: 6, H: 6}, ink, 3)
			return
		}
		radius := r.W * 9.5 / 24
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		var ring ui.Path
		ring.Circle(cx, cy, radius)
		painter.StrokePath(&ring, r.W*2/24, ink.Alpha(.25))
		turn, dash, offset := float64(0), float64(18), float64(-3)
		if !reduced {
			phase := float64(painter.Now().UnixMilli()%1500) / 1500
			turn = phase * 2 * math.Pi
			bounce := 1 - math.Abs(phase*2-1)
			dash, offset = 12+12*bounce, -6*bounce
			painter.AnimationFrame()
		}
		start := turn - offset/9.5
		var arc ui.Path
		for n := 0; n <= 18; n++ {
			a := start + (dash/9.5)*float64(n)/18
			x, y := cx+radius*float32(math.Cos(a)), cy+radius*float32(math.Sin(a))
			if n == 0 {
				arc.MoveTo(x, y)
			} else {
				arc.LineTo(x, y)
			}
		}
		painter.StrokePath(&arc, r.W*2/24, ink)
	})
	return el
}
