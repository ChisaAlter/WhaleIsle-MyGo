package markdown

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const sourceStartAttribute = "whale-source-start"

// positionedParser records the grammar's own opening position, before heading,
// quote and fence parsers consume their delimiters. Paragraph transformations
// (tables and setext headings) recover their enclosing source line below.
type positionedParser struct{ parser.BlockParser }

func (p positionedParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	_, segment := reader.Position()
	previous := pc.LastOpenedBlock().Node
	node, state := p.BlockParser.Open(parent, reader, pc)
	if node != nil {
		start := segment.Start
		if state&parser.RequireParagraph != 0 && previous != nil {
			if value, ok := previous.AttributeString(sourceStartAttribute); ok {
				start = value.(int)
			}
		}
		node.SetAttributeString(sourceStartAttribute, start)
	}
	return node, state
}

func positionedBlockParsers() []util.PrioritizedValue {
	blocks := parser.DefaultBlockParsers()
	for index := range blocks {
		blocks[index].Value = positionedParser{blocks[index].Value.(parser.BlockParser)}
	}
	return blocks
}

type documentBlock struct {
	node   ast.Node
	source string
	base   int
	key    int
}

type cachedDocumentInlines struct {
	sourceGen  uint64
	key        bodyKey
	spans      []ui.Span
	blocks     []richBlock
	targets    map[int]string
	maths      map[int]mathFormula
	urlTargets map[int]string
}

type streamDocument struct {
	previous    string
	frozen      []documentBlock
	tail        []documentBlock
	combined    []documentBlock
	inlines     map[ast.Node]cachedDocumentInlines
	sourceGen   uint64
	tailStart   int
	settled     bool
	initialized bool
	// parsedBytes counts grammar input, not the cheap append-prefix comparison.
	// Kept here so behavior tests can verify the long-reply work bound.
	parsedBytes  int
	openFence    *streamFence
	openTable    *streamTable
	openList     *streamList
	markerWidths listMarkerWidthCache
}

type streamFence struct {
	blockIndex int
	marker     byte
	length     int
	indent     int
	pending    int
}

type streamTable struct {
	blockIndex  int
	prefix      string
	columns     int
	settledRows int
	pending     int
}

type streamList struct {
	blockIndex   int
	marker       byte
	isTight      bool
	prefix       string
	settledItems int
	pending      int
}

func sourceNodeStart(node ast.Node, source string) (int, bool) {
	if value, ok := node.AttributeString(sourceStartAttribute); ok {
		return value.(int), true
	}
	if node.Type() == ast.TypeBlock && node.Lines().Len() > 0 {
		start := node.Lines().At(0).Start
		return strings.LastIndex(source[:min(start, len(source))], "\n") + 1, true
	}
	start := len(source)
	found := false
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		if at, ok := sourceNodeStart(child, source); ok && at < start {
			start, found = at, true
		}
	}
	return start, found
}

func (s *streamDocument) parse(source string, base int, streaming bool) []documentBlock {
	// A suffix substring otherwise pins an old complete reply for each frozen
	// batch. Keep only the bounded parse slice alongside its source offsets.
	source = strings.Clone(source)
	s.parsedBytes += len(source)
	doc := markdownGrammar(streaming).Parser().Parse(text.NewReader([]byte(source)))
	var blocks []documentBlock
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		start, ok := sourceNodeStart(node, source)
		key := -(len(blocks) + 1)
		if ok {
			key = base + start
		}
		blocks = append(blocks, documentBlock{node: node, source: source, base: base, key: key})
	}
	return blocks
}

func (s *streamDocument) rebuildCombined() []documentBlock {
	total := len(s.frozen) + len(s.tail)
	if cap(s.combined) < total {
		s.combined = make([]documentBlock, 0, total)
	} else {
		s.combined = s.combined[:0]
	}
	s.combined = append(s.combined, s.frozen...)
	s.combined = append(s.combined, s.tail...)
	return s.combined
}

func (s *streamDocument) update(source string, streaming bool) []documentBlock {
	if s.inlines == nil {
		s.inlines = make(map[ast.Node]cachedDocumentInlines)
	}
	if s.initialized && source == s.previous && s.settled == !streaming {
		return s.combined
	}
	if !streaming || s.settled || !strings.HasPrefix(source, s.previous) {
		s.frozen, s.tail, s.combined, s.tailStart = nil, nil, nil, 0
		s.openFence, s.openTable, s.openList = nil, nil, nil
		s.sourceGen++
		clear(s.inlines)
	} else {
		if s.openFence != nil && s.extendFence(source) {
			s.initialized, s.settled = true, false
			s.previous = source
			return s.rebuildCombined()
		}
		if s.openTable != nil && s.extendTable(source) {
			s.initialized, s.settled = true, false
			s.previous = source
			return s.rebuildCombined()
		}
		if s.openList != nil && s.extendList(source) {
			s.initialized, s.settled = true, false
			s.previous = source
			return s.rebuildCombined()
		}
		if len(s.inlines) > 512 {
			clear(s.inlines)
		} else {
			for _, oldTail := range s.tail {
				s.forgetInlines(oldTail.node)
			}
		}
	}
	s.initialized, s.settled = true, !streaming
	s.openFence, s.openTable, s.openList = nil, nil, nil
	s.previous = source
	base := s.tailStart
	blocks := s.parse(source[base:], base, streaming)
	freeze := len(blocks) - 2
	if streaming && freeze > 0 {
		// A footnote section is reordered to the document end by Goldmark. Keep
		// its complete current parse together so its numbers never duplicate.
		for _, block := range blocks {
			if _, footnotes := block.node.(*extast.FootnoteList); footnotes {
				freeze = 0
				break
			}
		}
		if freeze > 0 {
			cut, ok := sourceNodeStart(blocks[freeze].node, blocks[freeze].source)
			if ok && cut > 0 {
				s.frozen = append(s.frozen, blocks[:freeze]...)
				s.tailStart = base + cut
				blocks = blocks[freeze:]
			}
		}
	}
	s.tail = blocks
	if streaming {
		s.recognizeFence(source)
		if s.openFence == nil {
			s.recognizeTable(source)
		}
		if s.openFence == nil && s.openTable == nil {
			s.recognizeList(source)
		}
	}
	return s.rebuildCombined()
}

// forgetInlines drops the inline cache entries of node and of everything below
// it. A list, quote or table caches its nested paragraphs and cells, never the
// top-level node itself, so deleting only the root left every discarded tail's
// descendants behind: a long list streamed in grew the cache past its bound
// within a few hundred chunks and the bound then cleared the whole cache,
// including the settled blocks above the tail.
func (s *streamDocument) forgetInlines(node ast.Node) {
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			delete(s.inlines, n)
		}
		return ast.WalkContinue, nil
	})
}

// recognizeFence installs a second frontier for the last unclosed top-level
// fence. Completed content lines remain in the AST; only the partial line and
// newly appended lines return through the grammar.
func (s *streamDocument) recognizeFence(source string) {
	if len(s.tail) == 0 {
		return
	}
	index := len(s.tail) - 1
	block := s.tail[index]
	node, ok := block.node.(*ast.FencedCodeBlock)
	if !ok || node.Lines().Len() == 0 {
		return
	}
	start, ok := sourceNodeStart(node, block.source)
	if !ok {
		return
	}
	end := strings.IndexByte(block.source[start:], '\n')
	if end < 0 {
		return
	}
	opening := strings.TrimRight(block.source[start:start+end], "\r")
	indent := len(opening) - len(strings.TrimLeft(opening, " "))
	if indent > 3 || indent >= len(opening) {
		return
	}
	marker := opening[indent]
	if marker != '`' && marker != '~' {
		return
	}
	run := 0
	for indent+run < len(opening) && opening[indent+run] == marker {
		run++
	}
	if run < 3 {
		return
	}
	content := block.base + start + end + 1
	if closingFence(source[content:], marker, run) {
		return
	}
	pending := content
	if line := strings.LastIndexByte(source[content:], '\n'); line >= 0 {
		pending = content + line + 1
	}
	s.openFence = &streamFence{blockIndex: index, marker: marker, length: run, indent: indent, pending: pending}
}

func closingFence(source string, marker byte, length int) bool {
	for _, line := range strings.Split(source, "\n") {
		line = strings.TrimSuffix(line, "\r")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent > 3 {
			continue
		}
		run := 0
		for indent+run < len(line) && line[indent+run] == marker {
			run++
		}
		if run >= length && strings.TrimSpace(line[indent+run:]) == "" {
			return true
		}
	}
	return false
}

func (s *streamDocument) extendFence(source string) bool {
	state := s.openFence
	pending := source[state.pending:]
	if closingFence(pending, state.marker, state.length) {
		return false
	}
	block := s.tail[state.blockIndex]
	node := block.node.(*ast.FencedCodeBlock)
	prefix := strings.Repeat(" ", state.indent) + strings.Repeat(string(state.marker), state.length) + "\n"
	parsed := s.parse(prefix+pending, 0, true)
	if len(parsed) != 1 {
		return false
	}
	suffix, ok := parsed[0].node.(*ast.FencedCodeBlock)
	if !ok {
		return false
	}
	// Retain all completed lines; the parser's synthetic EOF newline belongs
	// only to the replaced partial line.
	lines := node.Lines()
	kept := text.NewSegments()
	for index := 0; index < lines.Len(); index++ {
		segment := lines.At(index)
		if block.base+segment.Start >= state.pending {
			break
		}
		kept.Append(segment)
	}
	for index := 0; index < suffix.Lines().Len(); index++ {
		segment := suffix.Lines().At(index)
		segment.Start += state.pending - block.base - len(prefix)
		segment.Stop += state.pending - block.base - len(prefix)
		kept.Append(segment)
	}
	node.SetLines(kept)
	block.source = source[block.base:]
	s.tail[state.blockIndex] = block
	if end := strings.LastIndexByte(pending, '\n'); end >= 0 {
		state.pending += end + 1
	}
	return true
}

func lineStart(source string, offset int) int {
	if offset <= 0 {
		return 0
	}
	if offset > len(source) {
		offset = len(source)
	}
	return strings.LastIndexByte(source[:offset], '\n') + 1
}

// hasBlankLine reports whether s contains a blank line (an empty or
// whitespace-only line). A single trailing '\n' terminating a non-blank line
// does not count as a blank line, while "\n\n" or "   \n" does.
func hasBlankLine(s string) bool {
	if s == "" {
		return false
	}
	if s[len(s)-1] == '\n' {
		s = s[:len(s)-1]
	}
	for {
		nl := strings.IndexByte(s, '\n')
		var line string
		if nl < 0 {
			line = s
		} else {
			line = s[:nl]
		}
		if strings.TrimSpace(line) == "" {
			return true
		}
		if nl < 0 {
			return false
		}
		s = s[nl+1:]
	}
}

// hasLinkOrFootnoteDef reports whether any line in s starts a CommonMark link
// reference definition or GFM footnote definition (`[label]: ...` / `[^id]: ...`).
func hasLinkOrFootnoteDef(s string) bool {
	for s != "" {
		nl := strings.IndexByte(s, '\n')
		var line string
		if nl < 0 {
			line, s = s, ""
		} else {
			line, s = s[:nl], s[nl+1:]
		}
		indent := 0
		for indent < len(line) && indent < 3 && line[indent] == ' ' {
			indent++
		}
		rest := line[indent:]
		if len(rest) >= 3 && rest[0] == '[' && strings.Contains(rest[1:], "]:") {
			return true
		}
	}
	return false
}

// shiftNodeOffsets shifts all source-relative offsets inside node by delta so
// that a subtree parsed from a temporary slice can be attached directly to a
// block backed by block.source.
func shiftNodeOffsets(node ast.Node, parsedSource string, delta int) bool {
	if delta == 0 {
		return true
	}
	type autoLinkReplacement struct {
		parent ast.Node
		old    *ast.AutoLink
		next   *ast.AutoLink
	}
	var parsedBytes []byte
	var replacements []autoLinkReplacement
	ok := true
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if value, has := n.AttributeString(sourceStartAttribute); has {
			if start, isInt := value.(int); isInt {
				n.SetAttributeString(sourceStartAttribute, start+delta)
			}
		}
		if n.Type() == ast.TypeBlock {
			if lines := n.Lines(); lines != nil && lines.Len() > 0 {
				shifted := text.NewSegments()
				for i := 0; i < lines.Len(); i++ {
					seg := lines.At(i)
					seg.Start += delta
					seg.Stop += delta
					shifted.Append(seg)
				}
				n.SetLines(shifted)
			}
		}
		switch v := n.(type) {
		case *ast.Text:
			v.Segment.Start += delta
			v.Segment.Stop += delta
		case *ast.FencedCodeBlock:
			if v.Info != nil {
				v.Info.Segment.Start += delta
				v.Info.Segment.Stop += delta
			}
		case *ast.RawHTML:
			if v.Segments != nil && v.Segments.Len() > 0 {
				shifted := text.NewSegments()
				for i := 0; i < v.Segments.Len(); i++ {
					seg := v.Segments.At(i)
					seg.Start += delta
					seg.Stop += delta
					shifted.Append(seg)
				}
				v.Segments = shifted
			}
		case *ast.AutoLink:
			if parsedBytes == nil {
				parsedBytes = []byte(parsedSource)
			}
			label := v.Label(parsedBytes)
			segStart := cap(parsedBytes) - cap(label)
			segStop := segStart + len(label)
			if segStart < 0 || segStop > len(parsedBytes) || !bytes.Equal(parsedBytes[segStart:segStop], label) {
				ok = false
				return ast.WalkStop, nil
			}
			next := ast.NewAutoLink(v.AutoLinkType, ast.NewTextSegment(text.NewSegment(segStart+delta, segStop+delta)))
			next.Protocol = v.Protocol
			replacements = append(replacements, autoLinkReplacement{parent: v.Parent(), old: v, next: next})
		}
		return ast.WalkContinue, nil
	})
	if !ok {
		return false
	}
	for _, r := range replacements {
		if r.parent == nil {
			return false
		}
		r.parent.ReplaceChild(r.parent, r.old, r.next)
	}
	return true
}

func (s *streamDocument) recognizeTable(source string) {
	if len(s.tail) == 0 {
		return
	}
	index := len(s.tail) - 1
	block := s.tail[index]
	table, ok := block.node.(*extast.Table)
	if !ok || len(table.Alignments) == 0 {
		return
	}
	start, ok := sourceNodeStart(table, block.source)
	if !ok {
		return
	}
	start = lineStart(block.source, start)
	nl1 := strings.IndexByte(block.source[start:], '\n')
	if nl1 < 0 {
		return
	}
	afterHeader := start + nl1 + 1
	nl2 := strings.IndexByte(block.source[afterHeader:], '\n')
	if nl2 < 0 {
		return
	}
	bodyStart := afterHeader + nl2 + 1
	absBodyStart := block.base + bodyStart
	if absBodyStart > len(source) {
		return
	}
	body := source[absBodyStart:]
	if hasBlankLine(body) || hasLinkOrFootnoteDef(body) {
		return
	}
	totalRows := 0
	for row := table.FirstChild(); row != nil; row = row.NextSibling() {
		totalRows++
	}
	if totalRows == 0 {
		return
	}
	var settledRows, pending int
	if body == "" {
		if totalRows != 1 {
			return
		}
		settledRows = 1
		pending = absBodyStart
	} else if strings.HasSuffix(body, "\n") {
		bodyLines := strings.Count(body, "\n")
		if totalRows != 1+bodyLines {
			return
		}
		settledRows = totalRows
		pending = absBodyStart + len(body)
	} else {
		bodyLines := strings.Count(body, "\n") + 1
		if totalRows != 1+bodyLines {
			return
		}
		settledRows = totalRows - 1
		if end := strings.LastIndexByte(body, '\n'); end >= 0 {
			pending = absBodyStart + end + 1
		} else {
			pending = absBodyStart
		}
	}
	s.openTable = &streamTable{
		blockIndex:  index,
		prefix:      strings.Clone(block.source[start:bodyStart]),
		columns:     len(table.Alignments),
		settledRows: settledRows,
		pending:     pending,
	}
}

func (s *streamDocument) extendTable(source string) bool {
	state := s.openTable
	if state.blockIndex >= len(s.tail) || state.pending > len(source) {
		return false
	}
	pending := source[state.pending:]
	if pending == "" {
		return true
	}
	if hasBlankLine(pending) || hasLinkOrFootnoteDef(pending) {
		return false
	}
	block := s.tail[state.blockIndex]
	table, ok := block.node.(*extast.Table)
	if !ok {
		return false
	}
	parsed := s.parse(state.prefix+pending, 0, true)
	if len(parsed) != 1 {
		return false
	}
	suffix, ok := parsed[0].node.(*extast.Table)
	if !ok || len(suffix.Alignments) != state.columns || !slices.Equal(suffix.Alignments, table.Alignments) {
		return false
	}
	header := suffix.FirstChild()
	if header == nil {
		return false
	}
	var newRows []ast.Node
	for row := header.NextSibling(); row != nil; row = row.NextSibling() {
		newRows = append(newRows, row)
	}
	expectedRows := strings.Count(pending, "\n")
	if !strings.HasSuffix(pending, "\n") {
		expectedRows++
	}
	if len(newRows) != expectedRows {
		return false
	}
	delta := state.pending - block.base - len(state.prefix)
	for _, row := range newRows {
		if !shiftNodeOffsets(row, parsed[0].source, delta) {
			return false
		}
	}
	// Replace only the unsettled tail rows beyond settledRows.
	rowIndex := 0
	for row := table.FirstChild(); row != nil; {
		next := row.NextSibling()
		if rowIndex >= state.settledRows {
			s.forgetInlines(row)
			table.RemoveChild(table, row)
		}
		rowIndex++
		row = next
	}
	for _, row := range newRows {
		suffix.RemoveChild(suffix, row)
		table.AppendChild(table, row)
	}
	block.source = source[block.base:]
	s.tail[state.blockIndex] = block
	if end := strings.LastIndexByte(pending, '\n'); end >= 0 {
		if end == len(pending)-1 {
			state.settledRows += len(newRows)
		} else {
			state.settledRows += len(newRows) - 1
		}
		state.pending += end + 1
	}
	return true
}

func (s *streamDocument) recognizeList(source string) {
	if len(s.tail) == 0 {
		return
	}
	index := len(s.tail) - 1
	block := s.tail[index]
	list, ok := block.node.(*ast.List)
	if !ok {
		return
	}
	itemCount := 0
	var lastItem ast.Node
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		itemCount++
		lastItem = item
	}
	if lastItem == nil {
		return
	}
	start, ok := sourceNodeStart(lastItem, block.source)
	if !ok {
		return
	}
	start = lineStart(block.source, start)
	pending := block.base + start
	if pending < block.base || pending > len(source) {
		return
	}
	tail := source[pending:]
	if hasLinkOrFootnoteDef(tail) {
		return
	}
	if list.IsTight && hasBlankLine(tail) {
		return
	}
	prefix := ""
	if !list.IsTight {
		if list.IsOrdered() {
			prefix = "1" + string(list.Marker) + " x\n\n"
		} else {
			prefix = string(list.Marker) + " x\n\n"
		}
	}
	s.openList = &streamList{
		blockIndex:   index,
		marker:       list.Marker,
		isTight:      list.IsTight,
		prefix:       prefix,
		settledItems: itemCount - 1,
		pending:      pending,
	}
}

func (s *streamDocument) extendList(source string) bool {
	state := s.openList
	if state.blockIndex >= len(s.tail) || state.pending > len(source) {
		return false
	}
	pending := source[state.pending:]
	if pending == "" {
		return true
	}
	if hasLinkOrFootnoteDef(pending) {
		return false
	}
	if state.isTight && hasBlankLine(pending) {
		return false
	}
	block := s.tail[state.blockIndex]
	list, ok := block.node.(*ast.List)
	if !ok {
		return false
	}
	parsed := s.parse(state.prefix+pending, 0, true)
	if len(parsed) != 1 {
		return false
	}
	suffix, ok := parsed[0].node.(*ast.List)
	if !ok || suffix.Marker != state.marker {
		return false
	}
	if state.isTight && !suffix.IsTight {
		return false
	}
	if !state.isTight && suffix.IsTight {
		return false
	}
	firstNew := suffix.FirstChild()
	if state.prefix != "" {
		if firstNew == nil {
			return false
		}
		firstNew = firstNew.NextSibling()
	}
	var newItems []ast.Node
	for item := firstNew; item != nil; item = item.NextSibling() {
		newItems = append(newItems, item)
	}
	if len(newItems) == 0 {
		return false
	}
	lastStart, ok := sourceNodeStart(newItems[len(newItems)-1], parsed[0].source)
	if !ok {
		return false
	}
	lastStart = lineStart(parsed[0].source, lastStart)
	if lastStart < len(state.prefix) {
		return false
	}
	delta := state.pending - block.base - len(state.prefix)
	for _, item := range newItems {
		if !shiftNodeOffsets(item, parsed[0].source, delta) {
			return false
		}
	}
	itemIndex := 0
	for item := list.FirstChild(); item != nil; {
		next := item.NextSibling()
		if itemIndex >= state.settledItems {
			s.forgetInlines(item)
			list.RemoveChild(list, item)
		}
		itemIndex++
		item = next
	}
	for _, item := range newItems {
		suffix.RemoveChild(suffix, item)
		list.AppendChild(list, item)
	}
	block.source = source[block.base:]
	s.tail[state.blockIndex] = block
	if len(newItems) > 1 {
		state.settledItems += len(newItems) - 1
		state.pending += lastStart - len(state.prefix)
	}
	return true
}

// viewStreamingDocument keeps one parser per retained message. Stable source
// keys survive freezing, final settlement and tail edits, preserving code-wrap
// choices and image/control ownership through stream updates.
func viewStreamingDocument(c *ui.Context, source string, st Style) {
	root := ui.Column(c).FillWidth().MinWidth(0).Gap(0).Selectable()
	state := ui.Local(root, "markdown-document", func() streamDocument { return streamDocument{} })
	blocks := state.update(source, st.Streaming)
	st.lineHeight = BodyLineHeight(st)
	st.docInlines = state.inlines
	st.docSourceGen = state.sourceGen
	st.listMarkerWidths = &state.markerWidths
	root.Children(func() {
		var previous ast.Node
		var previousBottom float32
		for _, block := range blocks {
			top, bottom := documentMargins(block.node, st)
			gap := max(previousBottom, top)
			if previous == nil {
				gap = 0
			}
			if heading, ok := previous.(*ast.Heading); ok && heading.Level >= 4 {
				if _, list := block.node.(*ast.List); list {
					gap = 8
				}
			}
			ui.Column(c.Key("md-block-"+strconv.Itoa(block.key))).FillWidth().MinWidth(0).Padding(gap, 0, 0, 0).Children(func() {
				blockStyle := st
				if st.RenderFence != nil {
					blockStyle.RenderFence = func(ctx *ui.Context, language, program string, offset int) bool {
						return st.RenderFence(ctx, language, program, block.base+offset)
					}
				}
				viewDocumentBlock(c, block.node, block.source, blockStyle)
			})
			previous, previousBottom = block.node, bottom
		}
	})
}
