package markdown

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// ReadLine retains the source file's own numbering and exact returned text.
type ReadLine struct {
	Number int
	Text   string
}

// ReadLabels are localized by the conversation owner, including count labels.
type ReadLabels struct {
	Window                 func(int, int) string
	Expand, ExpandAria     func(int) string
	Collapse, CollapseAria string
}

// ToolReadBlock renders the installed read card preset. The owner supplies its
// margin. Unlike ToolCodeBlock, its banner does not stick and wrapping starts
// disabled. Clipboard content includes every returned line, including folds.
func ToolReadBlock(c *ui.Context, label, language string, lines []ReadLine, totalLines, maxLines int, st Style, labels ReadLabels) ui.Element {
	root := ui.Column(c.Key("read-card")).MinWidth(0).Shrink(0).Radius(design.RadiusXL2)
	if st.CodeSurface != nil {
		root = st.CodeSurface(root, design.RadiusXL2)
	} else {
		root = root.Background(st.CodeBG)
	}
	wrap := ui.Local(root, "wrap", func() bool { return false })
	expanded := ui.Local(root, "expanded", func() bool { return false })
	copiedUntil := ui.Local(root, "copied-until", func() time.Time { return time.Time{} })
	highlight := ui.Local(root, "read-highlight", func() toolReadHighlightCache { return toolReadHighlightCache{} })
	copied := c.Now().Before(*copiedUntil)
	if copied {
		c.After(copiedUntil.Sub(c.Now()))
	}
	digits := 3
	for _, line := range lines {
		digits = max(digits, intDigits(line.Number))
	}
	prefs := theme.RenderPreferences()
	size := max(float32(1), prefs.Code.Size-2)
	height := max(float32(1), prefs.Code.Size+6)
	gutter := highlight.gutter(c, digits, prefs.Code.Family, size)
	grammar := toolGrammarForHint(language)
	hidden := len(lines) - maxLines
	head := (maxLines + 1) / 2
	tail := maxLines - head
	capped := hidden > 0 && !*expanded
	useFull := highlight.prepare(grammar, lines, maxLines, capped, head, tail, st, prefs.Code.Family, size)
	languageLabel := language
	if grammar == "" {
		languageLabel = codeLabel(st)
	}
	languageInk := st.ToolCodeLanguage
	if languageInk.A == 0 {
		languageInk = st.Muted
	}
	codeBannerLineH := toolBannerLineHeight(height)
	ifaceSize := theme.InterfaceSize(11)
	ifaceLineH := max(float32(18), theme.InterfaceSize(18))
	bannerH := toolBannerHeight(max(codeBannerLineH, ifaceLineH))
	root.Children(func() {
		ui.Row(c.Key("banner")).MinWidth(0).MinHeight(bannerH).Shrink(0).Unselectable().Padding(design.Sp(2.5), design.Sp(4.5), design.Sp(2), design.Sp(5.5)).Gap(design.Sp(3)).AlignItems(ui.Center).Children(func() {
			ui.Row(c).MinWidth(0).Grow(1).Gap(design.Sp(3)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, languageLabel).Font(prefs.Code.Family).FontSize(size).FixedLineHeight(codeBannerLineH).TextColor(languageInk).NoWrap().Shrink(0)
				ui.Text(c, label).Font(prefs.Interface.Family).FontSize(ifaceSize).FixedLineHeight(ifaceLineH).TextColor(languageInk).SingleLine().MinWidth(0).Shrink(1).Tooltip(label)
			})
			ui.Row(c).Gap(design.Sp(1)).Shrink(0).AlignItems(ui.Center).Children(func() {
				if len(lines) < totalLines {
					ui.Text(c, labels.Window(len(lines), totalLines)).Font(prefs.Interface.Family).FontSize(ifaceSize).FixedLineHeight(ifaceLineH).TextColor(languageInk).NoWrap().Shrink(0).Margin(0, design.Sp(2), 0, 0)
				}
				wrapLabel, unwrapLabel := codeWrapLabels(st)
				icon, tooltip := codeIconWrap, wrapLabel
				if *wrap {
					icon, tooltip = codeIconNoWrap, unwrapLabel
				}
				if toolCodeButton(c.Key("wrap"), icon, wrapLabel, tooltip, st).Role(ui.RoleToggleButton).Checked(*wrap).Clicked() {
					*wrap = !*wrap
					c.Invalidate()
				}
				if len(lines) > 0 {
					icon, label := codeIconCopy, codeCopyLabel(st)
					if copied {
						icon, label = codeIconCheck, codeCopiedLabel(st)
					}
					if toolCodeButton(c.Key("copy"), icon, label, label, st).Clicked() && !copied {
						c.WriteClipboard(joinReadLines(lines))
						*copiedUntil = c.Now().Add(time.Second)
						c.Invalidate()
					}
				}
			})
		})
		paint := func() {
			ui.Column(c.Key("lines")).MinWidth(0).Shrink(0).Selectable().Padding(design.Sp(1.5), design.Sp(5.5), design.Sp(5), design.Sp(5.5)).Children(func() {
				line := func(i int) {
					ui.Row(c.Key(lines[i].Number)).MinWidth(0).Shrink(0).MinHeight(height).AlignItems(ui.Start).Children(func() {
						ui.Text(c, strconv.Itoa(lines[i].Number)).Role(ui.RoleNone).Unselectable().Font(prefs.Code.Family).FontSize(size).FixedLineHeight(height).TextColor(languageInk).Width(gutter).Margin(0, design.Sp(3), 0, 0).TextAlign(ui.End).NoWrap().Shrink(0)
						text := ui.RichText(c, highlight.row(i, len(lines), useFull)...).Font(prefs.Code.Family).FontSize(size).FixedLineHeight(height).TextColor(st.FG).MinWidth(0).MinHeight(height).Shrink(0).Selectable()
						if !*wrap {
							text.NoWrap()
						} else {
							text.Shrink(1)
						}
					})
				}
				end := len(lines)
				if capped {
					end = head
				}
				for i := 0; i < end; i++ {
					line(i)
				}
				if hidden > 0 {
					caption, aria := labels.Expand(hidden), labels.ExpandAria(hidden)
					if *expanded {
						caption, aria = labels.Collapse, labels.CollapseAria
					}
					button := ui.ButtonBase(c.Key("fold")).FillWidth().Height(height).Shrink(0).MinWidth(0).Padding(0, 0, 0, gutter+design.Sp(3)).Justify(ui.Start).Background(ui.Transparent).Label(aria).Role(ui.RoleDisclosure).Expanded(*expanded)
					if button.Clicked() {
						*expanded = !*expanded
						c.Invalidate()
					}
					ink := languageInk
					if button.Hovered() {
						ink = st.Muted
					}
					button.Children(func() {
						ui.Text(c, caption).Font(prefs.Code.Family).FontSize(size).FixedLineHeight(height).TextColor(ink).NoWrap().PassThrough()
					})
				}
				if capped {
					for i := len(lines) - tail; i < len(lines); i++ {
						line(i)
					}
				}
			})
		}
		if *wrap {
			paint()
		} else {
			ui.ScrollHorizontal(c.Key("columns")).MinWidth(0).Shrink(0).Children(paint)
		}
	})
	return root
}

func toolReadHighlightedLines(grammar, raw string, count int, st Style, size float32) [][]ui.Span {
	rows := make([][]ui.Span, count)
	if count == 0 {
		return rows
	}
	spans := []ui.Span{{Text: raw, Color: st.FG}}
	if grammar != "" {
		spans = toolCodeSpans(grammar, raw, st)
	}
	index := 0
	for _, span := range spans {
		for i, part := range strings.Split(span.Text, "\n") {
			if i > 0 {
				index++
			}
			if index >= count {
				break
			}
			if part != "" {
				copy := span
				copy.Text, copy.Size = part, size
				rows[index] = append(rows[index], copy)
			}
		}
	}
	return rows
}

type toolReadHighlightCache struct {
	grammar        string
	dark           bool
	fg             ui.Color
	muted          ui.Color
	codeBG         ui.Color
	hasCodeSurface bool
	lineNumbers    bool
	font           string
	size           float32

	fullReady bool
	fullTexts []string
	fullRows  [][]ui.Span

	foldReady     bool
	foldLineCount int
	foldMaxLines  int
	headTexts     []string
	tailTexts     []string
	headRows      [][]ui.Span
	tailRows      [][]ui.Span

	gutterReady  bool
	gutterDigits int
	gutterFont   string
	gutterSize   float32
	gutterWidth  float32
}

func (c *toolReadHighlightCache) sameStyle(grammar string, st Style, font string, size float32) bool {
	return c.grammar == grammar &&
		c.dark == st.Dark &&
		c.fg == st.FG &&
		c.muted == st.Muted &&
		c.codeBG == st.CodeBG &&
		c.hasCodeSurface == (st.CodeSurface != nil) &&
		c.lineNumbers == st.LineNumbers &&
		c.font == font &&
		c.size == size
}

func (c *toolReadHighlightCache) setStyle(grammar string, st Style, font string, size float32) {
	c.grammar = grammar
	c.dark = st.Dark
	c.fg = st.FG
	c.muted = st.Muted
	c.codeBG = st.CodeBG
	c.hasCodeSurface = st.CodeSurface != nil
	c.lineNumbers = st.LineNumbers
	c.font = font
	c.size = size
}

func (c *toolReadHighlightCache) gutter(ctx *ui.Context, digits int, font string, size float32) float32 {
	if !c.gutterReady || c.gutterDigits != digits || c.gutterFont != font || c.gutterSize != size {
		c.gutterWidth, _ = ctx.MeasureText(0, ui.Span{Text: strings.Repeat("0", digits), Font: font, Size: size})
		c.gutterDigits = digits
		c.gutterFont = font
		c.gutterSize = size
		c.gutterReady = true
	}
	return c.gutterWidth
}

func (c *toolReadHighlightCache) prepare(grammar string, lines []ReadLine, maxLines int, capped bool, head, tail int, st Style, font string, size float32) bool {
	if !c.sameStyle(grammar, st, font, size) {
		c.fullReady = false
		c.fullTexts = nil
		c.fullRows = nil
		c.foldReady = false
		c.headTexts = nil
		c.tailTexts = nil
		c.headRows = nil
		c.tailRows = nil
	}
	if c.fullReady && readLinesMatch(c.fullTexts, lines) {
		return true
	}
	if capped {
		headSlice := lines[:head]
		tailSlice := lines[len(lines)-tail:]
		if c.foldReady && c.foldLineCount == len(lines) && c.foldMaxLines == maxLines &&
			readLinesMatch(c.headTexts, headSlice) && readLinesMatch(c.tailTexts, tailSlice) {
			return false
		}
		c.fullReady = false
		c.fullTexts = nil
		c.fullRows = nil
		c.headRows = highlightReadSlice(grammar, headSlice, st, size)
		c.tailRows = highlightReadSlice(grammar, tailSlice, st, size)
		c.headTexts = copyReadLineTexts(headSlice)
		c.tailTexts = copyReadLineTexts(tailSlice)
		c.foldLineCount = len(lines)
		c.foldMaxLines = maxLines
		c.foldReady = true
		c.setStyle(grammar, st, font, size)
		return false
	}
	c.foldReady = false
	c.headTexts = nil
	c.tailTexts = nil
	c.headRows = nil
	c.tailRows = nil
	c.fullRows = highlightReadSlice(grammar, lines, st, size)
	c.fullTexts = copyReadLineTexts(lines)
	c.fullReady = true
	c.setStyle(grammar, st, font, size)
	return true
}

func (c *toolReadHighlightCache) row(i, total int, useFull bool) []ui.Span {
	if useFull {
		return c.fullRows[i]
	}
	if i < len(c.headRows) {
		return c.headRows[i]
	}
	if tailStart := total - len(c.tailRows); i >= tailStart && i < total {
		return c.tailRows[i-tailStart]
	}
	return nil
}

func highlightReadSlice(grammar string, lines []ReadLine, st Style, size float32) [][]ui.Span {
	if len(lines) == 0 {
		return nil
	}
	if grammar != "" {
		return toolReadHighlightedLines(grammar, joinReadLines(lines), len(lines), st, size)
	}
	rows := make([][]ui.Span, len(lines))
	for i, line := range lines {
		rows[i] = []ui.Span{{Text: line.Text, Color: st.FG, Size: size}}
	}
	return rows
}

func joinReadLines(lines []ReadLine) string {
	if len(lines) == 0 {
		return ""
	}
	total := len(lines) - 1
	for _, line := range lines {
		total += len(line.Text)
	}
	var b strings.Builder
	b.Grow(total)
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line.Text)
	}
	return b.String()
}

func readLinesMatch(cached []string, lines []ReadLine) bool {
	if len(cached) != len(lines) {
		return false
	}
	for i, line := range lines {
		if cached[i] != line.Text {
			return false
		}
	}
	return true
}

func copyReadLineTexts(lines []ReadLine) []string {
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = line.Text
	}
	return out
}

func intDigits(n int) int {
	if n == 0 {
		return 1
	}
	d := 0
	if n < 0 {
		d = 1
		u := uint64(-(n + 1)) + 1
		for u > 0 {
			d++
			u /= 10
		}
		return d
	}
	for n > 0 {
		d++
		n /= 10
	}
	return d
}
