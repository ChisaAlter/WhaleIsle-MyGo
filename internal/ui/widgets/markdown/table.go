package markdown

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"whaleisle/internal/ui/design"

	"github.com/egoist/mygo/ui"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
)

// Table metrics from the Original MarkdownText sheet: a 0.5px row and column
// rule, 6px cell padding, a 60 DIP column floor and a 40% ceiling of the
// message column. Widths come from measured content, not a rune guess: CJK
// cells are twice as wide as the Latin average, and a proportional split used
// to wrap them.
const (
	tableCellPadY      = 6
	tableCellPadX      = 10
	tableMinColumn     = 60
	tableColumnShare   = 0.4
	tableHeaderRowPadY = 5
	tableDefaultAxis   = 748
)

type preparedTableCell struct {
	style   Style
	spans   []ui.Span
	blocks  []richBlock
	targets map[int]string
}

type tableLayoutCache struct {
	table          *extast.Table
	rows           int
	lastRow        ast.Node
	penultimateRow ast.Node
	sourceLen      int
	sourceGen      uint64
	columns        int
	key            bodyKey
	textScale      float32
	alignments     []extast.Alignment
	prepared       [][]preparedTableCell
	natural        []float32
	prefixNatural  []float32
	hasPendingMath bool
	prefixMathPend bool
}

// viewTable lays a GFM table out from measured cell content. Every column takes
// its widest cell plus padding, clamped to [60, 40% of the available width]; the
// table only scrolls horizontally when those widths no longer fit.
func viewTable(c *ui.Context, table *extast.Table, source string, st Style) {
	var rows []ast.Node
	columns := 0
	for row := table.FirstChild(); row != nil; row = row.NextSibling() {
		count := 0
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			count++
		}
		if count > columns {
			columns = count
		}
		rows = append(rows, row)
	}
	if columns == 0 || len(rows) == 0 {
		return
	}
	root := ui.Column(c).FillWidth().MinWidth(0)
	available := tableAxis(st)
	var observed *float32
	if st.AvailableWidth <= 0 {
		observed = ui.Local(root, "table-width", func() float32 { return 0 })
		if prev := root.Bounds().W; prev > 0 && math.Abs(float64(prev-*observed)) > 0.5 {
			*observed = prev
		}
		if *observed > 0 {
			available = *observed
		}
	}
	alignments := make([]extast.Alignment, columns)
	for column := 0; column < columns; column++ {
		alignments[column] = tableAlignment(table, column)
	}
	key := makeBodyKey(st)
	textScale := c.Preferences().TextScale
	lastRow := rows[len(rows)-1]
	var penultimateRow ast.Node
	if len(rows) >= 2 {
		penultimateRow = rows[len(rows)-2]
	}
	cache := ui.Local(root, "table-layout-cache", func() tableLayoutCache { return tableLayoutCache{} })
	sameShape := cache.table == table &&
		cache.sourceGen == st.docSourceGen &&
		cache.columns == columns &&
		cache.key == key &&
		cache.textScale == textScale &&
		slices.Equal(cache.alignments, alignments)

	var natural []float32
	var prepared [][]preparedTableCell
	if sameShape && cache.rows == len(rows) && cache.lastRow == lastRow && cache.sourceLen == len(source) && !cache.hasPendingMath {
		natural = cache.natural
		prepared = cache.prepared
	} else {
		reuseRows := 0
		var hasPendingMath bool
		if sameShape && cache.rows > 0 && len(rows) >= cache.rows {
			if len(rows) > cache.rows && rows[cache.rows-1] == cache.lastRow && !cache.hasPendingMath {
				reuseRows = cache.rows
				natural = slices.Clone(cache.natural)
				prepared = make([][]preparedTableCell, len(rows))
				copy(prepared, cache.prepared[:reuseRows])
			} else if cache.rows >= 2 && rows[cache.rows-2] == cache.penultimateRow && !cache.prefixMathPend {
				reuseRows = cache.rows - 1
				natural = slices.Clone(cache.prefixNatural)
				prepared = make([][]preparedTableCell, len(rows))
				copy(prepared, cache.prepared[:reuseRows])
			}
		}
		if reuseRows == 0 {
			natural = make([]float32, columns)
			prepared = make([][]preparedTableCell, len(rows))
		}
		prefixNatural := make([]float32, columns)
		prefixMathPend := false
		for rowIndex := reuseRows; rowIndex < len(rows); rowIndex++ {
			if rowIndex == len(rows)-1 {
				copy(prefixNatural, natural)
				prefixMathPend = hasPendingMath
			}
			row := rows[rowIndex]
			_, isHeader := row.(*extast.TableHeader)
			rowCells := make([]preparedTableCell, 0, columns)
			index := 0
			for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
				if index >= columns {
					break
				}
				prep := prepareTableCell(cell, source, st, isHeader)
				rowCells = append(rowCells, prep)
				cellW, pendingMath := measurePreparedCellWidthWithPending(c, prep)
				if pendingMath {
					hasPendingMath = true
				}
				width := cellW + 2*tableCellPadX
				if width > natural[index] {
					natural[index] = width
				}
				index++
			}
			prepared[rowIndex] = rowCells
		}
		*cache = tableLayoutCache{
			table:          table,
			rows:           len(rows),
			lastRow:        lastRow,
			penultimateRow: penultimateRow,
			sourceLen:      len(source),
			sourceGen:      st.docSourceGen,
			columns:        columns,
			key:            key,
			textScale:      textScale,
			alignments:     alignments,
			prepared:       prepared,
			natural:        natural,
			prefixNatural:  prefixNatural,
			hasPendingMath: hasPendingMath,
			prefixMathPend: prefixMathPend,
		}
	}
	stretchSingle := st.AvailableWidth > 0
	widths, total, scroll := computeTableColumns(natural, available, stretchSingle)
	if st.AvailableWidth <= 0 {
		usedAvailable := available
		inv := c.Services().Invalidate
		root.ObserveLayout(func(r ui.Rect) {
			if r.W <= 0 {
				return
			}
			if math.Abs(float64(r.W-*observed)) <= 0.5 {
				return
			}
			*observed = r.W
			if inv != nil && tableLayoutDiffers(natural, usedAvailable, r.W, stretchSingle) {
				inv()
			}
		})
	}
	paint := func(ctx *ui.Context) {
		ui.Column(ctx).Width(total).MinWidth(0).Children(func() {
			for rowIndex, row := range rows {
				paintTableRow(ctx, row, source, st, prepared[rowIndex], widths, alignments, columns, total)
			}
		})
	}
	root.Children(func() {
		if scroll {
			ui.ScrollHorizontal(c).FillWidth().MinWidth(0).Children(func() { paint(c) })
			return
		}
		paint(c)
	})
}

func computeTableColumns(natural []float32, available float32, stretchSingle bool) (widths []float32, total float32, scroll bool) {
	columns := len(natural)
	share := float32(tableColumnShare)
	if available >= 640 && columns == 2 {
		share = 0.65
	}
	maxColumn := available * share
	if maxColumn < tableMinColumn {
		maxColumn = tableMinColumn
	}
	widths = make([]float32, columns)
	for index, width := range natural {
		if width <= 0 {
			widths[index] = tableMinColumn
		} else {
			widths[index] = clampf(width, tableMinColumn, maxColumn)
		}
		total += widths[index]
	}
	if total < available && total > 0 && available >= 640 && (stretchSingle || columns > 1) {
		scale := available / total
		var scaledTotal float32
		for index := range widths {
			if index == len(widths)-1 {
				widths[index] = available - scaledTotal
			} else {
				widths[index] = float32(int(widths[index] * scale))
				scaledTotal += widths[index]
			}
		}
		total = available
	}
	return widths, total, total > available
}

func tableLayoutDiffers(natural []float32, prevAvailable, nextAvailable float32, stretchSingle bool) bool {
	prevWidths, prevTotal, prevScroll := computeTableColumns(natural, prevAvailable, stretchSingle)
	nextWidths, nextTotal, nextScroll := computeTableColumns(natural, nextAvailable, stretchSingle)
	if prevScroll != nextScroll || math.Abs(float64(prevTotal-nextTotal)) > 0.5 || len(prevWidths) != len(nextWidths) {
		return true
	}
	for i := range prevWidths {
		if math.Abs(float64(prevWidths[i]-nextWidths[i])) > 0.5 {
			return true
		}
	}
	return false
}

// tableAxis is the width the table may use before it scrolls. The conversation
// passes its content axis; a document without one keeps the Original 748.
func tableAxis(st Style) float32 {
	if st.AvailableWidth > 0 {
		return st.AvailableWidth
	}
	return tableDefaultAxis
}

// tableHeaderFill resolves the header row background: explicit Style.TableHeader
// when set, else a subtle muted tint derived from the style or theme palette.
func tableHeaderFill(c *ui.Context, st Style) ui.Color {
	if st.TableHeader.A != 0 {
		return st.TableHeader
	}
	if st.Muted.A != 0 {
		return st.Muted.Alpha(0.08)
	}
	if st.FG.A != 0 {
		return st.FG.Alpha(0.06)
	}
	if c != nil {
		if muted := c.Theme().TextMuted; muted.A != 0 {
			return muted.Alpha(0.08)
		}
	}
	return design.InlineCodeFill(st.Dark)
}

// paintTableRow draws one record: a 0.5px bottom rule across the row.
func paintTableRow(c *ui.Context, row ast.Node, source string, st Style, cells []preparedTableCell, widths []float32, alignments []extast.Alignment, columns int, total float32) {
	_, isHeader := row.(*extast.TableHeader)
	padY := float32(tableCellPadY)
	bg := ui.Transparent
	if isHeader {
		padY = tableHeaderRowPadY
		bg = tableHeaderFill(c, st)
	}
	// A 0.5 DIP rule disappears on integer-pixel software rendering, so the grid
	// uses a 1px hairline at a low alpha and stays visible either way.
	rule := st.Muted.Alpha(.11)
	if isHeader {
		rule = st.Muted.Alpha(.18)
	}
	ui.Row(c).Width(total).MinWidth(0).AlignItems(ui.Center).Background(bg).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, rule, 0)
	}).Children(func() {
		for column := 0; column < len(cells) && column < columns; column++ {
			width := widths[column]
			prep := cells[column]
			align := alignments[column]
			box := ui.Box(c).Width(width).MinWidth(0).Padding(padY, tableCellPadX, padY, tableCellPadX)
			box.Children(func() {
				viewPreparedTableCell(c, source, st, prep, align)
			})
		}
	})
}

// measureCellWidth runs the cell's prepared spans through c.MeasureText with
// the same prose/code fonts, inline code padding, file-link icon prefixes, and
// resolved math widths used during rendering.
func measureCellWidth(c *ui.Context, cell ast.Node, source string, st Style, header bool) float32 {
	return measurePreparedCellWidth(c, prepareTableCell(cell, source, st, header))
}

func measurePreparedCellWidth(c *ui.Context, prep preparedTableCell) float32 {
	w, _ := measurePreparedCellWidthWithPending(c, prep)
	return w
}

func measurePreparedCellWidthWithPending(c *ui.Context, prep preparedTableCell) (float32, bool) {
	if len(prep.spans) == 0 {
		return 0, false
	}
	defaultFont := proseFont(prep.style)
	var total float32
	var pendingMath bool
	pending := make([]ui.Span, 0, len(prep.spans))
	flush := func() {
		if len(pending) == 0 {
			return
		}
		w, _ := measureMarkdownText(c, 0, pending...)
		total += w
		pending = pending[:0]
	}
	for index, span := range prep.spans {
		if formula, isMath := prep.style.maths[index]; isMath {
			if widthEm, ok := resolvedMathWidth(formula); ok {
				flush()
				total += widthEm * prep.style.FontSize
				continue
			}
			pendingMath = true
		}
		measured := span
		if measured.Font == "" {
			measured.Font = defaultFont
		}
		if measured.Size <= 0 {
			measured.Size = prep.style.FontSize
		}
		path := prep.targets[index]
		if path != "" && measured.Background.A == 0 && (index == 0 || prep.targets[index-1] != path) {
			measured.Text = "\u2003 " + measured.Text
		}
		pending = append(pending, measured)
	}
	flush()
	return total, pendingMath
}

func clampf(value, low, high float32) float32 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// tableAlignment reads the GFM alignment marker for one column.
func tableAlignment(table *extast.Table, column int) extast.Alignment {
	if table.Alignments == nil || column >= len(table.Alignments) {
		return extast.AlignNone
	}
	return table.Alignments[column]
}

func prepareTableCell(cell ast.Node, source string, st Style, header bool) preparedTableCell {
	cellStyle := st
	cellStyle.textWeight = 0
	if header {
		cellStyle.textWeight = 600
	}
	cellStyle.lineHeight = BodyLineHeight(st)
	key := makeBodyKey(cellStyle)
	var spans []ui.Span
	var blocks []richBlock
	var targets map[int]string
	if cellStyle.docInlines != nil {
		if cached, ok := cellStyle.docInlines[cell]; ok && cached.key == key && cached.sourceGen == cellStyle.docSourceGen {
			spans, blocks, targets = cached.spans, cached.blocks, cached.targets
			cellStyle.maths, cellStyle.urlTargets = cached.maths, cached.urlTargets
		} else {
			cellStyle.maths = map[int]mathFormula{}
			collectURLTargets(&cellStyle)
			cellStyle.blockAt = func(start, end int, node ast.Node) {
				blocks = append(blocks, richBlock{start: start, end: end, node: node})
			}
			targets = map[int]string{}
			collectFileTargets(&cellStyle, targets)
			walkInlines(cell, source, cellStyle, &spans)
			if header {
				for i := range spans {
					spans[i].Weight = 600
				}
			}
			cellStyle.docInlines[cell] = cachedDocumentInlines{
				sourceGen: cellStyle.docSourceGen, key: key, spans: spans, blocks: blocks,
				targets: targets, maths: cellStyle.maths, urlTargets: cellStyle.urlTargets,
			}
		}
	} else {
		cellStyle.maths = map[int]mathFormula{}
		collectURLTargets(&cellStyle)
		cellStyle.blockAt = func(start, end int, node ast.Node) {
			blocks = append(blocks, richBlock{start: start, end: end, node: node})
		}
		targets = map[int]string{}
		collectFileTargets(&cellStyle, targets)
		walkInlines(cell, source, cellStyle, &spans)
		if header {
			for i := range spans {
				spans[i].Weight = 600
			}
		}
	}
	return preparedTableCell{
		style:   cellStyle,
		spans:   spans,
		blocks:  blocks,
		targets: targets,
	}
}

func viewTableCell(c *ui.Context, cell ast.Node, source string, st Style, header bool, align extast.Alignment) {
	viewPreparedTableCell(c, source, st, prepareTableCell(cell, source, st, header), align)
}

func viewPreparedTableCell(c *ui.Context, source string, st Style, prep preparedTableCell, align extast.Alignment) {
	textAlign := ui.Start
	switch align {
	case extast.AlignRight:
		textAlign = ui.End
	case extast.AlignCenter:
		textAlign = ui.Center
	}
	cellStyle := prep.style
	cellStyle.RenderFence = st.RenderFence
	cellStyle.RenderImage = st.RenderImage
	cellStyle.OnOpenURL = st.OnOpenURL
	cellStyle.ResolveFile = st.ResolveFile
	cellStyle.OnOpenFile = st.OnOpenFile
	cellStyle.CodeSurface = st.CodeSurface
	cellStyle.textAlign = textAlign
	if len(prep.blocks) > 0 {
		viewBlocks(c, source, cellStyle, prep.spans, prep.targets, prep.blocks)
		return
	}
	if len(prep.spans) == 0 {
		return
	}
	if len(prep.targets) > 0 || len(cellStyle.urlTargets) > 0 || hasMath(cellStyle.maths, 0, len(prep.spans)) {
		viewSpans(c, cellStyle, prep.spans, prep.targets, 0)
		return
	}
	styledRichText(c, prep.spans, cellStyle)
}

// nodeText is the plain source text under one node, used only to size columns.
func nodeText(node ast.Node, source string) string {
	var out strings.Builder
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch value := n.(type) {
		case *ast.Text:
			out.WriteString(segmentText(value.Segment, source))
		case *ast.String:
			out.Write(value.Value)
		}
		return ast.WalkContinue, nil
	})
	return out.String()
}

var _ = utf8.RuneCountInString
