package markdown

import (
	"math"
	"strconv"
	"strings"

	"whaleisle/internal/markdownsyntax"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
)

// Original MarkdownText.module.css and gradient-shadow-text.css keep document
// layout separate from chat surfaces. CSS vertical margins collapse by maximum.
func viewDocument(c *ui.Context, source string, st Style) {
	if strings.TrimSpace(source) == "" {
		return
	}
	viewStreamingDocument(c, source, st)
}

func documentMargins(node ast.Node, st Style) (top, bottom float32) {
	if st.Compact {
		return compactMargins(node)
	}
	switch node := node.(type) {
	case *ast.Heading:
		if node.Level <= 3 {
			return 32, 16
		}
		return 16, 16
	case *ast.TextBlock:
		return 0, 0
	case *ast.Paragraph:
		if _, item := node.Parent().(*ast.ListItem); item {
			return 8, 8
		}
		return 16, 16
	case *ast.List:
		if _, item := node.Parent().(*ast.ListItem); item {
			return 4, 16
		}
		return 16, 16
	case *ast.ThematicBreak:
		return 32, 32
	case *ast.Blockquote:
		top = 16
		if child := node.FirstChild(); child != nil {
			first, _ := documentMargins(child, st)
			top = max(top, first)
		}
		if child := node.LastChild(); child != nil {
			_, bottom = documentMargins(child, st)
		}
		return top, bottom
	default:
		return 16, 16
	}
}

// compactMargins is the Original MarkdownText `.compact` margin ladder:
// paragraphs, lists and quotes sit 4px apart, headings take 8/4 and the rule
// 8. Code and table cards keep the shared card margin.
func compactMargins(node ast.Node) (top, bottom float32) {
	switch node.(type) {
	case *ast.Heading:
		return 8, 4
	case *ast.TextBlock:
		return 0, 0
	case *ast.Paragraph, *ast.List, *ast.Blockquote:
		return 4, 4
	case *ast.ThematicBreak:
		return 8, 8
	default:
		return 16, 16
	}
}

func viewDocumentBlocks(c *ui.Context, parent ast.Node, source string, st Style, outerCollapsed bool) {
	ui.Column(c).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var previous ast.Node
		var previousBottom float32
		for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
			top, bottom := documentMargins(node, st)
			gap := max(previousBottom, top)
			if previous == nil && (outerCollapsed || st.Compact) {
				gap = 0
			}
			if heading, ok := previous.(*ast.Heading); ok && heading.Level >= 4 {
				if _, list := node.(*ast.List); list {
					gap = 8 // The source explicitly tightens h4-h6 followed by a list.
				}
			}
			ui.Column(c).FillWidth().MinWidth(0).Padding(gap, 0, 0, 0).Children(func() {
				viewDocumentBlock(c, node, source, st)
			})
			previous, previousBottom = node, bottom
		}
		if !outerCollapsed && previousBottom > 0 {
			ui.Box(c).Height(previousBottom)
		}
	})
}

func viewDocumentBlock(c *ui.Context, node ast.Node, source string, st Style) {
	switch node := node.(type) {
	case *ast.Heading:
		delta := st.FontSize - 14
		if st.Compact {
			// .compact headings keep the body size and only gain weight.
			st.textWeight = 600
		} else if node.Level <= 3 {
			st.FontSize = []float32{21, 19, 18}[node.Level-1] + delta
			st.lineHeight = []float32{30, 28, 26}[node.Level-1] + delta
			st.textWeight = 700
			if node.Level == 3 {
				if st.DocumentH3FontSize > 0 {
					st.FontSize = st.DocumentH3FontSize
				}
				if st.DocumentH3LineHeight > 0 {
					st.lineHeight = st.DocumentH3LineHeight
				}
			}
		} else {
			st.textWeight = 600
		}
		viewDocumentInlines(c, node, source, st)
	case *ast.Paragraph, *ast.TextBlock:
		viewDocumentInlines(c, node, source, st)
	case *ast.Blockquote:
		border := quoteBorderColor(st)
		inset := quoteInset(st)
		// Original MarkdownText blockquote: 2px rule with a text inset.
		ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 0, inset).Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: 2, H: r.H}, border, 0)
		}).Children(func() { viewDocumentBlocks(c, node, source, st, true) })
	case *ast.List:
		markerWidth := listMarkerWidth(c, node, st)
		index := node.Start
		for item := node.FirstChild(); item != nil; item = item.NextSibling() {
			marker := "•"
			if node.IsOrdered() {
				marker = strconv.Itoa(index) + "."
				index++
			}
			top := float32(0)
			if item.PreviousSibling() != nil {
				top = 6 // li:not(:first-child)
				if st.Compact {
					top = 2 // .compact li:not(:first-child)
				}
			}
			ui.Row(c).FillWidth().MinWidth(0).Gap(0).Padding(top, 0, 0, 0).AlignItems(ui.Start).Children(func() {
				ui.Text(c, marker).Width(markerWidth).NoWrap().Font(proseFont(st)).FontSize(st.FontSize).FixedLineHeight(BodyLineHeight(st)).TextColor(listMarkerColor(st))
				ui.Column(c).Grow(1).MinWidth(0).Children(func() { viewDocumentBlocks(c, item, source, st, true) })
			})
		}
	case *markdownsyntax.ImagePlaceholder:
		if st.RenderImage == nil || !st.RenderImage(c, node.Destination, "") {
			styledRichText(c, []ui.Span{{Text: "[image] " + node.Destination}}, st)
		}
	case *extast.FootnoteList:
		viewFootnotes(c, node, source, st)
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		viewCodeBlock(c, node, source, st)
	case *extast.Table:
		viewTable(c, node, source, st)
	case *blockMath:
		st.maths = map[int]mathFormula{}
		var spans []ui.Span
		if node.closed {
			appendFormula(node.formula, st, &spans)
		} else {
			appendPlainSpan(node.formula.Raw, st, &spans)
		}
		viewSpans(c, st, spans, nil, 0)
	case *ast.HTMLBlock:
		if st.LiteralHTML {
			styledRichText(c, []ui.Span{{Text: string(htmlBlockLiteral(node, []byte(source)))}}, st)
		}
	case *ast.ThematicBreak:
		border := st.RuleBorder
		if border.A == 0 {
			border = c.Theme().Border
		}
		design.Hairline(c, false, border).Label(i18n.Pick("Markdown 分隔线", "Markdown thematic break"))
	default:
		viewDocumentBlocks(c, node, source, st, true)
	}
}

func viewDocumentInlines(c *ui.Context, node ast.Node, source string, st Style) {
	key := makeBodyKey(st)
	if st.docInlines != nil {
		if cached, ok := st.docInlines[node]; ok && cached.key == key && cached.sourceGen == st.docSourceGen {
			st.maths = cached.maths
			st.urlTargets = cached.urlTargets
			if len(cached.blocks) > 0 {
				viewBlocks(c, source, st, cached.spans, cached.targets, cached.blocks)
			} else {
				viewSpans(c, st, cached.spans, cached.targets, 0)
			}
			return
		}
	}
	st.maths = map[int]mathFormula{}
	collectURLTargets(&st)
	targets := map[int]string{}
	collectFileTargets(&st, targets)
	var blocks []richBlock
	st.blockAt = func(start, end int, node ast.Node) {
		blocks = append(blocks, richBlock{start: start, end: end, node: node})
	}
	var spans []ui.Span
	walkInlines(node, source, st, &spans)
	if st.docInlines != nil {
		st.docInlines[node] = cachedDocumentInlines{
			sourceGen: st.docSourceGen, key: key, spans: spans, blocks: blocks,
			targets: targets, maths: st.maths, urlTargets: st.urlTargets,
		}
	}
	if len(blocks) > 0 {
		viewBlocks(c, source, st, spans, targets, blocks)
	} else {
		viewSpans(c, st, spans, targets, 0)
	}
}

const (
	listMarkerMinWidth        = 18
	listMarkerGap             = 6
	listMarkerCacheLimit      = 64
	listMarkerDigitCacheLimit = 16
)

type listMarkerDigitKey struct {
	font      string
	fontSize  float32
	textScale float32
	themeRev  uint64
}

type listMarkerCacheKey struct {
	font      string
	fontSize  float32
	textScale float32
	themeRev  uint64
	start     int
	count     int
}

type listMarkerDigitMetrics struct {
	widths  [10]float32
	tabular bool
}

type listMarkerWidthCache struct {
	widths map[listMarkerCacheKey]float32
	digits map[listMarkerDigitKey]listMarkerDigitMetrics
}

func probeListMarkerDigits(c *ui.Context, font string, fontSize float32) listMarkerDigitMetrics {
	var metrics listMarkerDigitMetrics
	minW := float32(math.MaxFloat32)
	maxW := float32(0)
	for d := 0; d < 10; d++ {
		w, _ := measureMarkdownText(c, 0, ui.Span{Text: strconv.Itoa(d), Size: fontSize, Font: font})
		metrics.widths[d] = w
		if w < minW {
			minW = w
		}
		if w > maxW {
			maxW = w
		}
	}
	metrics.tabular = maxW-minW <= 0.01
	return metrics
}

// widestNumberInFixedDigits returns the integer in [lo, hi] (both having
// exactly the same number of decimal digits) whose digits have the maximum sum
// of widths according to digitWidths.
func widestNumberInFixedDigits(lo, hi int, digitWidths [10]float32) int {
	if lo >= hi {
		return lo
	}
	loStr := strconv.Itoa(lo)
	hiStr := strconv.Itoa(hi)
	n := len(hiStr)
	type dpState struct {
		valid bool
		score float32
		value int
	}
	// tightLo in {0,1}, tightHi in {0,1} -> index tightLo*2 + tightHi
	cur := [4]dpState{}
	cur[3] = dpState{valid: true}
	for pos := 0; pos < n; pos++ {
		var next [4]dpState
		loD := int(loStr[pos] - '0')
		hiD := int(hiStr[pos] - '0')
		for mask := 0; mask < 4; mask++ {
			if !cur[mask].valid {
				continue
			}
			tightLo := (mask & 2) != 0
			tightHi := (mask & 1) != 0
			minD, maxD := 0, 9
			if tightLo {
				minD = loD
			}
			if tightHi {
				maxD = hiD
			}
			for d := minD; d <= maxD; d++ {
				nextMask := 0
				if tightLo && d == loD {
					nextMask |= 2
				}
				if tightHi && d == hiD {
					nextMask |= 1
				}
				candScore := cur[mask].score + digitWidths[d]
				candValue := cur[mask].value*10 + d
				if !next[nextMask].valid || candScore > next[nextMask].score {
					next[nextMask] = dpState{valid: true, score: candScore, value: candValue}
				}
			}
		}
		cur = next
	}
	best := dpState{}
	for _, s := range cur {
		if s.valid && (!best.valid || s.score > best.score) {
			best = s
		}
	}
	return best.value
}

func listMarkerWidth(c *ui.Context, list *ast.List, st Style) float32 {
	width := float32(listMarkerMinWidth)
	if !list.IsOrdered() {
		return width
	}
	count := 0
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		count++
	}
	if count == 0 {
		return width
	}
	font := proseFont(st)
	textScale := c.Preferences().TextScale
	themeRev := theme.Revision()
	cacheKey := listMarkerCacheKey{
		font:      font,
		fontSize:  st.FontSize,
		textScale: textScale,
		themeRev:  themeRev,
		start:     list.Start,
		count:     count,
	}
	if cache := st.listMarkerWidths; cache != nil {
		if cached, ok := cache.widths[cacheKey]; ok {
			return cached
		}
	}

	digitKey := listMarkerDigitKey{
		font:      font,
		fontSize:  st.FontSize,
		textScale: textScale,
		themeRev:  themeRev,
	}
	var digits listMarkerDigitMetrics
	if cache := st.listMarkerWidths; cache != nil {
		var ok bool
		digits, ok = cache.digits[digitKey]
		if !ok {
			digits = probeListMarkerDigits(c, font, st.FontSize)
			if cache.digits == nil {
				cache.digits = make(map[listMarkerDigitKey]listMarkerDigitMetrics)
			} else if len(cache.digits) >= listMarkerDigitCacheLimit {
				clear(cache.digits)
			}
			cache.digits[digitKey] = digits
		}
	} else {
		digits = probeListMarkerDigits(c, font, st.FontSize)
	}

	start := list.Start
	end := start + count - 1
	measureCandidate := func(n int) {
		measured, _ := measureMarkdownText(c, 0, ui.Span{Text: strconv.Itoa(n) + ".", Size: st.FontSize, Font: font})
		candidate := float32(math.Ceil(float64(measured))) + listMarkerGap
		if candidate > width {
			width = candidate
		}
	}

	if digits.tabular || start < 0 {
		measureCandidate(end)
		if start < 0 && start != end {
			measureCandidate(start)
		}
	} else {
		measureCandidate(end)
		endDigits := len(strconv.Itoa(end))
		pow := 1
		for i := 1; i < endDigits; i++ {
			pow *= 10
		}
		loMax := max(start, pow)
		if endDigits == 1 {
			loMax = start
		}
		if cand := widestNumberInFixedDigits(loMax, end, digits.widths); cand != end {
			measureCandidate(cand)
		}
		if endDigits > 1 && start < pow {
			prevPow := pow / 10
			loPrev := max(start, prevPow)
			if endDigits == 2 {
				loPrev = start
			}
			candPrev := widestNumberInFixedDigits(loPrev, pow-1, digits.widths)
			measureCandidate(candPrev)
		}
	}

	if cache := st.listMarkerWidths; cache != nil {
		if cache.widths == nil {
			cache.widths = make(map[listMarkerCacheKey]float32)
		} else if len(cache.widths) >= listMarkerCacheLimit {
			clear(cache.widths)
		}
		cache.widths[cacheKey] = width
	}
	return width
}
