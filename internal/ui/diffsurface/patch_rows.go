package diffsurface

import (
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"golang.org/x/text/width"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/widgets/diff"
)

// diffLineKind is the visual role of one rendered patch line.
type diffLineKind int

const (
	diffLineContext diffLineKind = iota
	diffLineAdd
	diffLineDel
	diffLineHunk
	diffLineMeta
	diffLineConflictMarker
	diffLineConflictOurs
	diffLineConflictBase
	diffLineConflictTheirs
)

// diffLine is one single-column line of a unified view.
type diffLine struct {
	Text string
	// OldNumber and NewNumber fill the two number columns ReviewDiff lays
	// out; a zero column paints empty, like a del line's new side.
	OldNumber, NewNumber int
	Kind                 diffLineKind
	// Hunk is the line's hunk ordinal, set on headers so a folded header can
	// name the hunk it hides.
	Hunk int
	// Conflict is the 0-based conflict block ordinal when the line belongs to a
	// parsed conflict block, or -1 otherwise. ConflictStart is true on the
	// opening <<<<<<< marker line.
	Conflict      int
	ConflictStart bool
}

// ReviewDiff.module.css `.line` gives every add, del and context row the same
// 22px band (min-height + line-height 22) at the 11px code baseline, so changes
// read as blocks rather than as differently sized text.
const diffRowHeight float32 = 22

// ReviewDiff.module.css `.hunkHeader` pads 4px around the 11px/19px code font.
const diffHunkHeaderHeight float32 = 27

// ReviewDiff.module.css `.hunks` indents the hunk block 20px under its file
// header, so every hunk-section row shifts right by that margin.
const diffHunksIndent float32 = 20

// diffBaseFontSize and diffBaseColumnAdvance anchor the 11px code baseline
// (`--dsw-font-markdown-code-block`) used to scale row metrics and horizontal
// scroll estimates proportionally when the user changes Code.Size.
const (
	diffBaseFontSize          float32 = 11
	diffBaseColumnAdvance     float32 = 7.5
	diffBaseHunkHeaderLineH   float32 = 19
	diffHunkHeaderVerticalPad float32 = 8
)

func diffEffectiveFontSize(fontSize float32) float32 {
	if fontSize <= 0 {
		return diffBaseFontSize
	}
	return fontSize
}

// diffFontSizeKey quantizes a code font size to tenths of a DIP so cache and
// virtual-list row keys invalidate deterministically on font size changes.
func diffFontSizeKey(fontSize float32) int {
	return int(math.Round(float64(diffEffectiveFontSize(fontSize) * 10)))
}

// diffRowHeightFor returns the single-line band height (and wrapped fixed line
// height) for fontSize, preserving the 22px baseline at 11px.
func diffRowHeightFor(fontSize float32) float32 {
	fs := diffEffectiveFontSize(fontSize)
	return max(diffRowHeight, float32(math.Ceil(float64(fs*1.6))))
}

// diffHunkHeaderLineHeightFor returns the hunk header text line height for
// fontSize, preserving the 19px baseline at 11px.
func diffHunkHeaderLineHeightFor(fontSize float32) float32 {
	fs := diffEffectiveFontSize(fontSize)
	return max(diffBaseHunkHeaderLineH, float32(math.Ceil(float64(fs*1.5))))
}

// diffHunkHeaderHeightFor returns the hunk header row minimum height for
// fontSize, preserving the 27px baseline at 11px.
func diffHunkHeaderHeightFor(fontSize float32) float32 {
	return diffHunkHeaderLineHeightFor(fontSize) + diffHunkHeaderVerticalPad
}

// diffColumnAdvance scales the monospace per-column width estimate from the
// 7.5 DIP/column baseline at 11px.
func diffColumnAdvance(fontSize float32) float32 {
	return diffBaseColumnAdvance * (diffEffectiveFontSize(fontSize) / diffBaseFontSize)
}

// The original's `.line` grid lays out two 3.5em number columns and a 1.2em
// sign column against the code font.
func diffNumberWidth(st diff.Style) float32 { return 3.5 * diffEffectiveFontSize(st.FontSize) }
func diffSignWidth(st diff.Style) float32   { return 1.2 * diffEffectiveFontSize(st.FontSize) }

// unifiedLines flattens the paired rows the patch parser produces into the
// single column the unified view paints: a removed line and the added line that
// replaced it become two rows.
func unifiedLines(rows []patchRow) []diffLine {
	lines := make([]diffLine, 0, len(rows))
	for _, row := range rows {
		if row.Meta != "" {
			kind := diffLineMeta
			if strings.HasPrefix(row.Meta, "@@") {
				kind = diffLineHunk
			} else if diffNoiseMeta(row.Meta) {
				continue
			}
			lines = append(lines, diffLine{Kind: kind, Text: row.Meta})
			continue
		}
		removed := strings.HasPrefix(row.Old, "-")
		added := strings.HasPrefix(row.New, "+")
		switch {
		case removed && added:
			lines = append(lines,
				diffLine{Kind: diffLineDel, OldNumber: row.OldNumber, Text: strings.TrimPrefix(row.Old, "-")},
				diffLine{Kind: diffLineAdd, NewNumber: row.NewNumber, Text: strings.TrimPrefix(row.New, "+")})
		case removed:
			lines = append(lines, diffLine{Kind: diffLineDel, OldNumber: row.OldNumber, Text: strings.TrimPrefix(row.Old, "-")})
		case added:
			lines = append(lines, diffLine{Kind: diffLineAdd, NewNumber: row.NewNumber, Text: strings.TrimPrefix(row.New, "+")})
		default:
			text := row.Old
			if text == "" {
				text = row.New
			}
			lines = append(lines, diffLine{Kind: diffLineContext, OldNumber: row.OldNumber, NewNumber: row.NewNumber, Text: strings.TrimPrefix(text, " ")})
		}
	}
	annotateConflictLines(lines)
	return lines
}

func isConflictStartText(text string) bool {
	return text == "<<<<<<<" || strings.HasPrefix(text, "<<<<<<< ")
}

func isConflictBaseText(text string) bool {
	return text == "|||||||" || strings.HasPrefix(text, "||||||| ")
}

func isConflictSepText(text string) bool {
	return text == "======="
}

func isConflictEndText(text string) bool {
	return text == ">>>>>>>" || strings.HasPrefix(text, ">>>>>>> ")
}

// annotateConflictLines classifies standard 2-way (<<<<<<< / ======= / >>>>>>>)
// and diff3 3-way (<<<<<<< / ||||||| / ======= / >>>>>>>) conflict blocks in a
// unified diff line sequence. Only complete, well-formed blocks are annotated.
func annotateConflictLines(lines []diffLine) {
	for i := range lines {
		lines[i].Conflict = -1
	}
	conflictIdx := 0
	for i := 0; i < len(lines); {
		if lines[i].Kind == diffLineDel || lines[i].Kind == diffLineHunk || lines[i].Kind == diffLineMeta {
			i++
			continue
		}
		if !isConflictStartText(lines[i].Text) {
			i++
			continue
		}
		startIdx := i
		baseIdx := -1
		sepIdx := -1
		endIdx := -1
		for j := i + 1; j < len(lines); j++ {
			if lines[j].Kind == diffLineDel || lines[j].Kind == diffLineHunk || lines[j].Kind == diffLineMeta {
				continue
			}
			t := lines[j].Text
			switch {
			case isConflictStartText(t):
				j = len(lines)
			case isConflictBaseText(t) && sepIdx < 0 && baseIdx < 0:
				baseIdx = j
			case isConflictSepText(t) && sepIdx < 0:
				sepIdx = j
			case isConflictEndText(t) && sepIdx >= 0:
				endIdx = j
				j = len(lines)
			}
		}
		if sepIdx < 0 || endIdx < 0 {
			i++
			continue
		}
		lines[startIdx].Kind = diffLineConflictMarker
		lines[startIdx].Conflict = conflictIdx
		lines[startIdx].ConflictStart = true
		for j := startIdx + 1; j < endIdx; j++ {
			if lines[j].Kind == diffLineDel || lines[j].Kind == diffLineHunk || lines[j].Kind == diffLineMeta {
				continue
			}
			lines[j].Conflict = conflictIdx
			switch {
			case j == baseIdx || j == sepIdx:
				lines[j].Kind = diffLineConflictMarker
			case baseIdx >= 0 && j > baseIdx && j < sepIdx:
				lines[j].Kind = diffLineConflictBase
			case j < sepIdx:
				lines[j].Kind = diffLineConflictOurs
			default:
				lines[j].Kind = diffLineConflictTheirs
			}
		}
		lines[endIdx].Kind = diffLineConflictMarker
		lines[endIdx].Conflict = conflictIdx
		conflictIdx++
		i = endIdx + 1
	}
}

// diffDisplayColumns counts monospace display columns for a diff line,
// expanding tabs to 4 columns and counting East Asian wide/fullwidth runes as 2.
func diffDisplayColumns(text string) int {
	cols := 0
	for _, r := range text {
		switch {
		case r == '\t':
			cols += 4
		case diffWideRune(r):
			cols += 2
		default:
			cols++
		}
	}
	return cols
}

func diffWideRune(r rune) bool {
	kind := width.LookupRune(r).Kind()
	return kind == width.EastAsianWide || kind == width.EastAsianFullwidth ||
		unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// unifiedMaxColumnsFromLines returns the font-size-independent maximum display
// column count across unified diff lines.
func unifiedMaxColumnsFromLines(lines []diffLine) int {
	longest := 20
	for _, line := range lines {
		if n := diffDisplayColumns(line.Text); n > longest {
			longest = n
		}
	}
	return longest
}

func unifiedTextWidthForColumns(maxCols int, fontSize float32) float32 {
	return float32(maxCols+10) * diffColumnAdvance(fontSize)
}

func unifiedRowMinWidthForColumns(maxCols int, fontSize float32) float32 {
	fs := diffEffectiveFontSize(fontSize)
	return unifiedTextWidthForColumns(maxCols, fs) + (2*3.5+1.2)*fs + diffDraftRefWidth + 16
}

// unifiedMinWidth is the widest rendered line in DIPs at the 11px baseline, so
// every band can span the same width inside a horizontal scroller.
func unifiedMinWidth(rows []patchRow) float32 {
	return unifiedMinWidthFor(rows, diffBaseFontSize)
}

func unifiedMinWidthFor(rows []patchRow, fontSize float32) float32 {
	return unifiedMinWidthFromLinesFor(unifiedLines(rows), fontSize)
}

func unifiedMinWidthFromLines(lines []diffLine) float32 {
	return unifiedMinWidthFromLinesFor(lines, diffBaseFontSize)
}

func unifiedMinWidthFromLinesFor(lines []diffLine, fontSize float32) float32 {
	return unifiedTextWidthForColumns(unifiedMaxColumnsFromLines(lines), fontSize)
}

// visibleUnifiedLines is the unified view's line list after folding: a folded
// hunk keeps its header and loses its lines, and every header learns its index.
func visibleUnifiedLines(rows []patchRow, fold hunkFold) []diffLine {
	lines := unifiedLines(rows)
	visible := make([]diffLine, 0, len(lines))
	hunk, hidden := -1, false
	for _, line := range lines {
		if line.Kind == diffLineHunk {
			hunk++
			hidden = fold.collapsed[hunk]
			line.Hunk = hunk
			visible = append(visible, line)
			continue
		}
		if hidden {
			continue
		}
		visible = append(visible, line)
	}
	return visible
}

// diffLineBox is the height one line occupies in both the gutter and the text
// column; keeping the two columns on the same sequence of heights is what aligns
// them.
func diffLineBox(kind diffLineKind, fontSize float32) float32 {
	if kind == diffLineHunk {
		return diffHunkHeaderHeightFor(fontSize)
	}
	return diffRowHeightFor(fontSize)
}

type diffLineJump struct {
	line   int
	side   string
	onJump func()
}

// paintUnifiedRows paints one file change as a single column of line bands.
//
// Without wrapping the text scrolls sideways inside its own scroller while the
// number gutter stays put, so the end of a long line is reachable and the line
// still shows its own number. With wrapping there is nothing to scroll and the
// rows paint as one column.
func paintUnifiedRows(c *ui.Context, rows []patchRow, st diff.Style, wrap bool, fold hunkFold) {
	lines := visibleUnifiedLines(rows, fold)
	if wrap {
		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(0.25)).Selectable().Children(func() {
			for _, line := range lines {
				if line.Kind == diffLineHunk {
					paintHunkHeader(c, line.Text, line.Hunk, st, fold)
					continue
				}
				paintDiffLine(c, line, st, 0, true, nil, diffLineJump{})
			}
		})
		return
	}
	minWidth := unifiedMinWidthFor(rows, st.FontSize)
	ui.Row(c).FillWidth().MinWidth(0).Gap(0).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Width(2*diffNumberWidth(st) + diffSignWidth(st)).Shrink(0).Gap(design.Sp(0.25)).Unselectable().Children(func() {
			for _, line := range lines {
				paintDiffGutter(c, line, st)
			}
		})
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
			ui.Column(c).MinWidth(minWidth).Gap(design.Sp(0.25)).Selectable().Children(func() {
				for _, line := range lines {
					paintDiffText(c, line, st, fold)
				}
			})
		})
	})
}

// diffNoiseMeta names the git file-header lines the original's ReviewDiff
// drops: the file pair, index and ---/+++ markers, and the extended git
// headers. `\` markers (no newline at EOF) stay, as do real notes.
func diffNoiseMeta(text string) bool {
	for _, prefix := range []string{
		"diff --git ", "index ", "--- ", "+++ ",
		"old mode", "new mode", "new file mode", "deleted file mode",
		"similarity index", "dissimilarity index", "rename from", "rename to",
		"copy from", "copy to", "GIT binary patch", "Binary files ", "literal ",
	} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

// diffLineKindLabel is the accessible name a rendered patch row reports,
// matching the original's data-diff-line values.
func diffLineKindLabel(kind diffLineKind) string {
	switch kind {
	case diffLineAdd:
		return "add"
	case diffLineDel:
		return "del"
	case diffLineHunk:
		return "hunk"
	case diffLineMeta:
		return "meta"
	case diffLineConflictMarker:
		return "conflict-marker"
	case diffLineConflictOurs:
		return "conflict-ours"
	case diffLineConflictBase:
		return "conflict-base"
	case diffLineConflictTheirs:
		return "conflict-theirs"
	}
	return "context"
}

func conflictLineStyle(c *ui.Context, kind diffLineKind, fallbackFG ui.Color) (color, tint, numberTint ui.Color, sign string, ok bool) {
	tokens := design.For(c)
	switch kind {
	case diffLineConflictMarker:
		return tokens.WarningForeground, tokens.Warning.Alpha(.16), tokens.Warning.Alpha(.24), "!", true
	case diffLineConflictOurs:
		return tokens.InfoForeground, tokens.Info.Alpha(.10), tokens.Info.Alpha(.18), "<", true
	case diffLineConflictBase:
		return tokens.MutedForeground, tokens.Muted.Alpha(.20), tokens.Muted.Alpha(.28), "|", true
	case diffLineConflictTheirs:
		return tokens.SuccessForeground, tokens.Success.Alpha(.10), tokens.Success.Alpha(.18), ">", true
	default:
		return fallbackFG, ui.Color{}, ui.Color{}, " ", false
	}
}

// paintDiffGutter paints one line's number and change marker outside the
// horizontal scroller.
func paintDiffGutter(c *ui.Context, line diffLine, st diff.Style) {
	fs := diffEffectiveFontSize(st.FontSize)
	color := st.FG
	sign := " "
	var tint, numberTint ui.Color
	switch line.Kind {
	case diffLineAdd:
		color, tint, numberTint, sign = st.Add, st.Add.Alpha(.08), st.Add.Alpha(.16), "+"
	case diffLineDel:
		color, tint, numberTint, sign = st.Del, st.Del.Alpha(.08), st.Del.Alpha(.16), "-"
	default:
		if cc, ct, cnt, cs, ok := conflictLineStyle(c, line.Kind, st.FG); ok {
			color, tint, numberTint, sign = cc, ct, cnt, cs
		}
	}
	row := ui.Row(c).Width(2*diffNumberWidth(st) + diffSignWidth(st)).Height(diffLineBox(line.Kind, fs)).Gap(0).AlignItems(ui.Center).Label(word("差异行号栏 ", "Diff gutter ") + diffLineKindLabel(line.Kind))
	if tint.A > 0 {
		row.Background(tint)
	}
	row.Children(func() {
		if line.Kind == diffLineHunk || line.Kind == diffLineMeta {
			return
		}
		paintDiffNumberCell(c, line.OldNumber, st, numberTint, true, false, diffLineJump{})
		paintDiffNumberCell(c, line.NewNumber, st, numberTint, false, false, diffLineJump{})
		ui.Text(c, sign).Width(diffSignWidth(st)).Shrink(0).Font("monospace").FontSize(fs).TextColor(color).TextAlign(ui.Center)
	})
}

// paintDiffNumberCell paints one `.number` grid cell: 3.5em wide, right aligned
// with the original's 8px right padding, tertiary ink, and the gutter fill the
// original gives numbers on changed rows.
func paintDiffNumberCell(c *ui.Context, number int, st diff.Style, tint ui.Color, landmark, wrap bool, jump diffLineJump) {
	fs := diffEffectiveFontSize(st.FontSize)
	rowH := diffRowHeightFor(fs)
	cell := ui.Row(c).Width(diffNumberWidth(st)).Shrink(0).FillHeight()
	if wrap {
		cell.AlignItems(ui.Start)
	} else {
		cell.AlignItems(ui.Center)
	}
	if tint.A > 0 {
		cell.Background(tint)
	}
	if landmark {
		cell.Label(word("差异行号栏", "Diff gutter"))
	}
	cell.Children(func() {
		text := ""
		if number > 0 {
			text = strconv.Itoa(number)
		}
		if number > 0 && jump.onJump != nil && jump.line > 0 {
			tip := DiffLocaleFormat("hunk.jumpToLine", map[string]string{"line": strconv.Itoa(jump.line)})
			btn := coss.Button(c, "", coss.ButtonOptions{
				Variant:        coss.ButtonGhost,
				Size:           coss.ButtonXS,
				Label:          tip,
				FlexibleHeight: true,
				Key: struct {
					Side   string
					Number int
				}{jump.side, number},
				Content: func() {
					numText := ui.Text(c, text).Grow(1).Font("monospace").FontSize(max(float32(1), fs-1)).TextColor(st.Muted).TextAlign(ui.End).Padding(0, design.Sp(2), 0, 0).Unselectable()
					if wrap {
						numText.FixedLineHeight(rowH)
					}
				},
			}).FillWidth().Padding(0).Radius(design.RadiusXS).Tooltip(tip).Unselectable()
			if wrap {
				btn.MinHeight(rowH)
			} else {
				btn.Height(rowH)
			}
			if btn.Clicked() {
				jump.onJump()
			}
			return
		}
		numText := ui.Text(c, text).Grow(1).Font("monospace").FontSize(max(float32(1), fs-1)).TextColor(st.Muted).TextAlign(ui.End).Padding(0, design.Sp(2), 0, 0).Unselectable()
		if wrap {
			numText.FixedLineHeight(rowH)
		}
	})
}

// paintDiffText paints one line's text inside the scroller, at the same height
// its gutter cell used.
func paintDiffText(c *ui.Context, line diffLine, st diff.Style, fold hunkFold) {
	if line.Kind == diffLineHunk {
		paintHunkHeader(c, line.Text, line.Hunk, st, fold)
		return
	}
	fs := diffEffectiveFontSize(st.FontSize)
	color := st.FG
	var tint ui.Color
	switch line.Kind {
	case diffLineAdd:
		color, tint = st.Add, st.Add.Alpha(.08)
	case diffLineDel:
		color, tint = st.Del, st.Del.Alpha(.08)
	case diffLineMeta:
		color = st.File
	default:
		if cc, ct, _, _, ok := conflictLineStyle(c, line.Kind, st.FG); ok {
			color, tint = cc, ct
		}
	}
	row := ui.Row(c).FillWidth().Height(diffLineBox(line.Kind, fs)).MinWidth(0).Padding(0, design.Sp(2)).AlignItems(ui.Center).Label(word("差异行 ", "Diff line ") + diffLineKindLabel(line.Kind))
	if tint.A > 0 {
		row.Background(tint)
	}
	row.Children(func() {
		ui.Text(c, line.Text).Font("monospace").FontSize(fs).TextColor(color).NoWrap()
	})
}

// hunkFold is one file's per-hunk collapse state. A zero fold paints every hunk
// expanded and leaves the headers inert.
type hunkFold struct {
	collapsed map[int]bool
	onToggle  func(index int)
}

// paintHunkHeader paints one hunk header. A bound fold turns it into a control
// that hides the hunk's lines; an unbound one stays a static label.
func paintHunkHeader(c *ui.Context, text string, index int, st diff.Style, fold hunkFold) {
	fs := diffEffectiveFontSize(st.FontSize)
	rowH := diffRowHeightFor(fs)
	hunkH := diffHunkHeaderHeightFor(fs)
	hunkLineH := diffHunkHeaderLineHeightFor(fs)
	folded := fold.collapsed[index]
	if fold.onToggle == nil {
		// ReviewDiff.module.css `.hunkHeader`: plain tertiary code text with
		// 4px/16px padding — no band, no radius.
		ui.Row(c).FillWidth().MinWidth(0).Padding(design.Sp(1), design.Sp(4)).Children(func() {
			ui.Text(c, text).Font("monospace").FontSize(fs).FixedLineHeight(hunkLineH).TextColor(st.Hunk).NoWrap()
		})
		return
	}
	row := ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).MinHeight(hunkH).Padding(0, design.Sp(4)).AlignItems(ui.Center)
	row.Children(func() {
		caption := text
		if folded {
			caption = text + "  …"
		}
		toggle := coss.Button(c, "", coss.ButtonOptions{
			Variant:        coss.ButtonGhost,
			Label:          text,
			FlexibleHeight: true,
			Content: func() {
				if folded {
					ui.Icon(c, diffChevronRightIcon).Size(9, 9).TextColor(st.Muted).PassThrough()
				} else {
					ui.Icon(c, diffChevronDownIcon).Size(9, 9).TextColor(st.Muted).PassThrough()
				}
				ui.Text(c, " "+caption).Font("monospace").FontSize(fs).FixedLineHeight(hunkLineH).TextColor(st.Hunk).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			},
		}).FillWidth().MinHeight(rowH).Padding(0).AlignItems(ui.Start).Tooltip(text)
		if toggle.Clicked() {
			fold.onToggle(index)
		}
	})
}

// paintDiffLine paints one line band: number gutter, +/- marker, then the text.
func paintDiffLine(c *ui.Context, line diffLine, st diff.Style, minWidth float32, wrap bool, reference func(), jump diffLineJump) {
	if line.Kind == diffLineHunk {
		paintHunkHeader(c, line.Text, line.Hunk, st, hunkFold{})
		return
	}
	fs := diffEffectiveFontSize(st.FontSize)
	rowH := diffRowHeightFor(fs)
	if line.Kind == diffLineMeta {
		meta := ui.Text(c, line.Text).FillWidth().MinWidth(0).Font("monospace").FontSize(fs).TextColor(st.File).Padding(design.Sp(0.5), design.Sp(2))
		if wrap {
			meta.FixedLineHeight(rowH)
		} else {
			meta.NoWrap()
		}
		return
	}
	color := st.FG
	sign := " "
	var tint ui.Color
	switch line.Kind {
	case diffLineAdd:
		color, tint, sign = st.Add, st.Add.Alpha(.08), "+"
	case diffLineDel:
		color, tint, sign = st.Del, st.Del.Alpha(.08), "-"
	default:
		if cc, ct, _, cs, ok := conflictLineStyle(c, line.Kind, st.FG); ok {
			color, tint, sign = cc, ct, cs
		}
	}
	row := ui.Row(c).MinWidth(minWidth).Gap(0).Margin(0, 0, 0, diffHunksIndent).Padding(0, design.Sp(4), 0, 0).Label(word("差异行 ", "Diff line ") + diffLineKindLabel(line.Kind))
	if wrap {
		row.FillWidth().MinHeight(rowH).AlignItems(ui.Start)
	} else {
		row.Height(rowH).AlignItems(ui.Center)
	}
	if tint.A > 0 {
		row.Background(tint)
	}
	row.Children(func() {
		if reference != nil {
			reference()
		}
		oldJump, newJump := jump, jump
		oldJump.side, newJump.side = "old", "new"
		paintDiffNumberCell(c, line.OldNumber, st, tint, true, wrap, oldJump)
		paintDiffNumberCell(c, line.NewNumber, st, tint, false, wrap, newJump)
		signText := ui.Text(c, sign).Width(diffSignWidth(st)).Shrink(0).Font("monospace").FontSize(fs).TextColor(color).TextAlign(ui.Center).Unselectable()
		text := ui.Text(c, line.Text).Font("monospace").FontSize(fs).TextColor(color).Grow(1).MinWidth(0)
		if wrap {
			signText.FixedLineHeight(rowH)
			text.FixedLineHeight(rowH)
		} else {
			text.NoWrap()
		}
	})
}

// paintSplitCell paints one side of the split view with the same band height and
// change tint as the unified view.
func paintSplitCell(c *ui.Context, line string, number int, wrap bool, minWidth float32, st diff.Style, reference func(), jump diffLineJump) {
	fs := diffEffectiveFontSize(st.FontSize)
	rowH := diffRowHeightFor(fs)
	color := st.FG
	sign := " "
	var tint ui.Color
	switch {
	case strings.HasPrefix(line, "+"):
		color, tint, sign = st.Add, st.Add.Alpha(.08), "+"
	case strings.HasPrefix(line, "-"):
		color, tint, sign = st.Del, st.Del.Alpha(.08), "-"
	}
	text := splitCellText(line)
	row := ui.Row(c).FillWidth().MinWidth(minWidth).Gap(design.Sp(1.5)).Padding(0, design.Sp(1))
	if wrap {
		row.MinHeight(rowH).AlignItems(ui.Start)
	} else {
		row.Height(rowH).AlignItems(ui.Center)
	}
	if tint.A > 0 {
		row.Background(tint)
	}
	row.Children(func() {
		if reference != nil {
			reference()
		}
		label := ""
		if number > 0 {
			label = strconv.Itoa(number)
		}
		if number > 0 && jump.onJump != nil && jump.line > 0 {
			tip := DiffLocaleFormat("hunk.jumpToLine", map[string]string{"line": strconv.Itoa(jump.line)})
			btn := coss.Button(c, "", coss.ButtonOptions{
				Variant:        coss.ButtonGhost,
				Size:           coss.ButtonXS,
				Label:          tip,
				FlexibleHeight: true,
				Key: struct {
					Side   string
					Number int
				}{jump.side, number},
				Content: func() {
					numText := ui.Text(c, label).Grow(1).Font("monospace").FontSize(max(float32(1), fs-1)).TextColor(st.Muted).TextAlign(ui.End).Unselectable()
					if wrap {
						numText.FixedLineHeight(rowH)
					}
				},
			}).Width(diffNumberWidth(st) - 6).Shrink(0).Padding(0).Radius(design.RadiusXS).Tooltip(tip).Unselectable()
			if wrap {
				btn.MinHeight(rowH)
			} else {
				btn.Height(rowH)
			}
			if btn.Clicked() {
				jump.onJump()
			}
		} else {
			numText := ui.Text(c, label).Width(diffNumberWidth(st) - 6).Shrink(0).Font("monospace").FontSize(max(float32(1), fs-1)).TextColor(st.Muted).TextAlign(ui.End).Unselectable()
			if wrap {
				numText.FixedLineHeight(rowH)
			}
		}
		signText := ui.Text(c, sign).Width(diffSignWidth(st)).Shrink(0).Font("monospace").FontSize(fs).TextColor(color).TextAlign(ui.Center).Unselectable()
		body := ui.Text(c, text).Font("monospace").FontSize(fs).TextColor(color).Grow(1).MinWidth(0)
		if wrap {
			signText.FixedLineHeight(rowH)
			body.FixedLineHeight(rowH)
		} else {
			body.NoWrap()
		}
	})
}
