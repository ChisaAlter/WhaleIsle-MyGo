package diffsurface

import (
	"strconv"
	"strings"
	"sync"
	"whaleisle/internal/errcopy"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/widgets/diff"
)

type patchItemKind uint8

const (
	patchItemFileHeader patchItemKind = iota
	patchItemSplitHeader
	patchItemHunkHeader
	patchItemMetaLine
	patchItemUnifiedLine
	patchItemSplitRow
)

type patchRowKey struct {
	file     string
	kind     patchItemKind
	hunk     int
	row      int
	split    bool
	wrap     bool
	fontSize int
}

type patchListItem struct {
	key       patchRowKey
	fileIndex int
	file      *patchFile
	hunk      int
	jumpLine  int
	line      diffLine
	splitRow  patchRow
	fileMinW  float32
}

func parseHunkNewStart(meta string) int {
	fields := strings.Fields(meta)
	if len(fields) < 3 {
		return 1
	}
	part := strings.Split(strings.TrimPrefix(fields[2], "+"), ",")[0]
	n, err := strconv.Atoi(part)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// diffToolButton paints one compact control of the patch tool row.
func diffToolButton(c *ui.Context, label string, selected bool, onClick func()) ui.Element {
	button := coss.Button(c, "", coss.ButtonOptions{
		Variant:        coss.ButtonGhost,
		Size:           coss.ButtonXS,
		Pressed:        selected,
		Label:          label,
		FlexibleHeight: true,
		Content: func() {
			ui.Text(c, label).FontSize(fonttheme.InterfaceSize(12)).FixedLineHeight(fonttheme.InterfaceSize(16)).FontWeight(design.WeightMedium).TextColor(c.Theme().Text).SingleLine()
		},
	}).MinHeight(26).Selected(selected).Tooltip(label)
	if button.Clicked() && onClick != nil {
		onClick()
	}
	return button
}

// paintDiffControls paints the tool row above the patch: the view mode as a
// two-chip choice, then wrap and fold controls.
func paintDiffControls(c *ui.Context, m Model) {
	if m.Workbench == nil {
		return
	}
	view := &m.Workbench.View
	source := ""
	if m.Text != nil {
		source = *m.Text
	}
	view.update(source)
	ui.Row(c).FillWidth().Gap(design.Sp(1)).Padding(design.Sp(1.5), design.Sp(3), design.Sp(1.5), design.Sp(3)).Wrap().AlignItems(ui.Center).Children(func() {
		diffToolButton(c, i18n.T(i18n.KeySurfacesDiffUnified), !view.Split, func() {
			view.Split = false
			view.bumpLayout()
		})
		diffToolButton(c, i18n.T(i18n.KeySurfacesDiffSplit), view.Split, func() {
			view.Split = true
			view.bumpLayout()
		})
		design.Hairline(c, true, c.Theme().Border).Height(16)
		diffToolButton(c, i18n.T(i18n.KeySurfacesDiffWrap), view.Wrap, func() {
			view.Wrap = !view.Wrap
			view.bumpLayout()
		})
		ui.Box(c).Grow(1)
		diffToolButton(c, i18n.T(i18n.KeySurfacesDiffExpandAll), false, func() { view.setAllClosed(false); view.setAllHunks(false) })
		diffToolButton(c, i18n.T(i18n.KeySurfacesDiffCollapseAll), false, func() { view.setAllClosed(true); view.setAllHunks(true) })
	})
}

type preparedPatchDoc struct {
	source   string
	files    []patchFile
	split    bool
	wrap     bool
	fontSize int
	items    []patchListItem
	maxRowW  float32
}

type preparedPatchKey struct {
	source   string
	split    bool
	wrap     bool
	fontSize int
}

const maxPrebuiltPatchCache = 8

var prebuiltPatchCache struct {
	mu    sync.Mutex
	order []preparedPatchKey
	docs  map[preparedPatchKey]*preparedPatchDoc
}

func clearPrebuiltPatchCache() {
	prebuiltPatchCache.mu.Lock()
	clear(prebuiltPatchCache.docs)
	prebuiltPatchCache.order = nil
	prebuiltPatchCache.mu.Unlock()
}

func storePrebuiltPatchDoc(doc *preparedPatchDoc) {
	if doc == nil || strings.TrimSpace(doc.source) == "" {
		return
	}
	key := preparedPatchKey{source: doc.source, split: doc.split, wrap: doc.wrap, fontSize: doc.fontSize}
	prebuiltPatchCache.mu.Lock()
	if prebuiltPatchCache.docs == nil {
		prebuiltPatchCache.docs = make(map[preparedPatchKey]*preparedPatchDoc, maxPrebuiltPatchCache)
	}
	if _, exists := prebuiltPatchCache.docs[key]; !exists {
		prebuiltPatchCache.order = append(prebuiltPatchCache.order, key)
		for len(prebuiltPatchCache.order) > maxPrebuiltPatchCache {
			evict := prebuiltPatchCache.order[0]
			prebuiltPatchCache.order = prebuiltPatchCache.order[1:]
			delete(prebuiltPatchCache.docs, evict)
		}
	}
	prebuiltPatchCache.docs[key] = doc
	prebuiltPatchCache.mu.Unlock()
}

func lookupPrebuiltPatchDoc(source string, split, wrap bool) *preparedPatchDoc {
	return lookupPrebuiltPatchDocForFontSize(source, split, wrap, fonttheme.CodeSize(diffBaseFontSize))
}

func lookupPrebuiltPatchDocForFontSize(source string, split, wrap bool, fontSize float32) *preparedPatchDoc {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	key := preparedPatchKey{source: source, split: split, wrap: wrap, fontSize: diffFontSizeKey(fontSize)}
	prebuiltPatchCache.mu.Lock()
	doc := prebuiltPatchCache.docs[key]
	prebuiltPatchCache.mu.Unlock()
	return doc
}

func lookupPrebuiltPatchFiles(source string) *preparedPatchDoc {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	prebuiltPatchCache.mu.Lock()
	for _, doc := range prebuiltPatchCache.docs {
		if doc.source == source {
			prebuiltPatchCache.mu.Unlock()
			return doc
		}
	}
	prebuiltPatchCache.mu.Unlock()
	return nil
}

func measurePatchFileMetrics(f *patchFile, counter *int) {
	if f == nil || f.metricsReady {
		return
	}
	if counter != nil {
		*counter++
	}
	splitMax := 20
	uniMax := 20
	lines := make([]diffLine, 0, len(f.Rows))
	for _, row := range f.Rows {
		if row.Meta != "" {
			if row.Old != "" {
				if n := diffDisplayColumns(row.Old); n > splitMax {
					splitMax = n
				}
			}
			if row.New != "" && row.New != row.Old {
				if n := diffDisplayColumns(row.New); n > splitMax {
					splitMax = n
				}
			}
			kind := diffLineMeta
			if strings.HasPrefix(row.Meta, "@@") {
				kind = diffLineHunk
			} else if diffNoiseMeta(row.Meta) {
				continue
			}
			lines = append(lines, diffLine{Kind: kind, Text: row.Meta})
			if n := diffDisplayColumns(row.Meta); n > uniMax {
				uniMax = n
			}
			continue
		}
		removed := strings.HasPrefix(row.Old, "-")
		added := strings.HasPrefix(row.New, "+")
		switch {
		case removed && added:
			oldCols := diffDisplayColumns(row.Old)
			if oldCols > splitMax {
				splitMax = oldCols
			}
			if oldCols-1 > uniMax {
				uniMax = oldCols - 1
			}
			newCols := diffDisplayColumns(row.New)
			if newCols > splitMax {
				splitMax = newCols
			}
			if newCols-1 > uniMax {
				uniMax = newCols - 1
			}
			lines = append(lines,
				diffLine{Kind: diffLineDel, OldNumber: row.OldNumber, Text: row.Old[1:]},
				diffLine{Kind: diffLineAdd, NewNumber: row.NewNumber, Text: row.New[1:]})
		case removed:
			oldCols := diffDisplayColumns(row.Old)
			if oldCols > splitMax {
				splitMax = oldCols
			}
			if oldCols-1 > uniMax {
				uniMax = oldCols - 1
			}
			if row.New != "" {
				if n := diffDisplayColumns(row.New); n > splitMax {
					splitMax = n
				}
			}
			lines = append(lines, diffLine{Kind: diffLineDel, OldNumber: row.OldNumber, Text: row.Old[1:]})
		case added:
			newCols := diffDisplayColumns(row.New)
			if newCols > splitMax {
				splitMax = newCols
			}
			if newCols-1 > uniMax {
				uniMax = newCols - 1
			}
			if row.Old != "" {
				if n := diffDisplayColumns(row.Old); n > splitMax {
					splitMax = n
				}
			}
			lines = append(lines, diffLine{Kind: diffLineAdd, NewNumber: row.NewNumber, Text: row.New[1:]})
		default:
			text := row.Old
			if text == "" {
				text = row.New
			}
			cols := diffDisplayColumns(text)
			if cols > splitMax {
				splitMax = cols
			}
			if row.Old != "" && row.New != "" && row.New != row.Old {
				if n := diffDisplayColumns(row.New); n > splitMax {
					splitMax = n
				}
			}
			uniCols := cols
			trimmed := text
			if strings.HasPrefix(text, " ") {
				trimmed = text[1:]
				uniCols--
			}
			if uniCols > uniMax {
				uniMax = uniCols
			}
			lines = append(lines, diffLine{Kind: diffLineContext, OldNumber: row.OldNumber, NewNumber: row.NewNumber, Text: trimmed})
		}
	}
	f.splitMaxCols = splitMax
	f.uniLines = lines
	f.uniMaxCols = uniMax
	f.metricsReady = true
}

func measurePatchFilesMetrics(files []patchFile, counter *int) {
	for i := range files {
		measurePatchFileMetrics(&files[i], counter)
	}
}

func prebuildPatchDocument(source string, split, wrap bool) *preparedPatchDoc {
	return prebuildPatchDocumentForFontSize(source, split, wrap, fonttheme.CodeSize(diffBaseFontSize))
}

func prebuildPatchDocumentForFontSize(source string, split, wrap bool, fontSize float32) *preparedPatchDoc {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	if existing := lookupPrebuiltPatchDocForFontSize(source, split, wrap, fontSize); existing != nil {
		return existing
	}
	var files []patchFile
	if base := lookupPrebuiltPatchFiles(source); base != nil {
		files = base.files
	} else {
		files = parsePatchFiles(source)
		measurePatchFilesMetrics(files, nil)
	}
	items, maxRowW := buildPatchItemsFromFilesForFontSize(files, split, wrap, fontSize, nil, nil, nil)
	doc := &preparedPatchDoc{
		source:   source,
		files:    files,
		split:    split,
		wrap:     wrap,
		fontSize: diffFontSizeKey(fontSize),
		items:    items,
		maxRowW:  maxRowW,
	}
	storePrebuiltPatchDoc(doc)
	return doc
}

func buildPatchListItems(view *patchViewState, source string) ([]patchListItem, float32) {
	return buildPatchListItemsForFontSize(view, source, fonttheme.CodeSize(diffBaseFontSize))
}

func buildPatchListItemsForFontSize(view *patchViewState, source string, fontSize float32) ([]patchListItem, float32) {
	fontKey := diffFontSizeKey(fontSize)
	files := view.updateForFontSize(source, fontSize)
	sig := view.layoutSignature()
	if view.cachedItems != nil &&
		view.cachedSrc == view.source &&
		view.cachedSplit == view.Split &&
		view.cachedWrap == view.Wrap &&
		view.cachedFontSize == fontKey &&
		view.cachedSeq == view.layoutSeq &&
		view.cachedSig == sig {
		return view.cachedItems, view.cachedMaxW
	}
	if !hasAnyClosedFile(view.Closed) && !hasAnyFoldedHunk(view.Folded) {
		if pre := lookupPrebuiltPatchDocForFontSize(view.source, view.Split, view.Wrap, fontSize); pre != nil && pre.items != nil {
			view.cachedItems = pre.items
			view.cachedMaxW = pre.maxRowW
			view.cachedSrc = view.source
			view.cachedSplit = view.Split
			view.cachedWrap = view.Wrap
			view.cachedFontSize = pre.fontSize
			view.cachedSeq = view.layoutSeq
			view.cachedSig = sig
			return view.cachedItems, view.cachedMaxW
		}
	}

	view.uiBuildCalls++
	items, maxRowW := buildPatchItemsFromFilesForFontSize(files, view.Split, view.Wrap, fontSize, view.Closed, view.Folded, &view.uiMeasureCalls)

	view.cachedItems = items
	view.cachedMaxW = maxRowW
	view.cachedSrc = view.source
	view.cachedSplit = view.Split
	view.cachedWrap = view.Wrap
	view.cachedFontSize = fontKey
	view.cachedSeq = view.layoutSeq
	view.cachedSig = sig
	return items, maxRowW
}

func buildPatchItemsFromFiles(files []patchFile, split, wrap bool, closed map[string]bool, foldedMap map[string]map[int]bool, measureCounter *int) ([]patchListItem, float32) {
	return buildPatchItemsFromFilesForFontSize(files, split, wrap, diffBaseFontSize, closed, foldedMap, measureCounter)
}

func buildPatchItemsFromFilesForFontSize(files []patchFile, split, wrap bool, fontSize float32, closed map[string]bool, foldedMap map[string]map[int]bool, measureCounter *int) ([]patchListItem, float32) {
	fontKey := diffFontSizeKey(fontSize)
	totalCap := len(files)
	for fileIndex := range files {
		f := &files[fileIndex]
		measurePatchFileMetrics(f, measureCounter)
		if closed[f.Path] {
			continue
		}
		if split {
			totalCap += 1 + len(f.Rows)
		} else {
			totalCap += len(f.uniLines)
		}
	}
	items := make([]patchListItem, 0, totalCap)
	var maxRowW float32
	for fileIndex := range files {
		f := &files[fileIndex]
		items = append(items, patchListItem{
			key:       patchRowKey{file: f.Path, kind: patchItemFileHeader, hunk: -1, row: fileIndex, split: split, wrap: wrap, fontSize: fontKey},
			fileIndex: fileIndex,
			file:      f,
			hunk:      -1,
		})
		if closed[f.Path] {
			continue
		}
		folded := foldedMap[f.Path]
		if split {
			colMinW := float32(0)
			if !wrap {
				colMinW = splitColumnWidthForColumns(f.splitMaxCols, fontSize)
				if total := colMinW*2 + 8 + diffHunksIndent; total > maxRowW {
					maxRowW = total
				}
			}
			items = append(items, patchListItem{
				key:       patchRowKey{file: f.Path, kind: patchItemSplitHeader, hunk: -1, row: -1, split: split, wrap: wrap, fontSize: fontKey},
				fileIndex: fileIndex,
				file:      f,
				hunk:      -1,
				fileMinW:  colMinW,
			})
			hunk, hidden, curNew := -1, false, 1
			for rowIndex, r := range f.Rows {
				if r.Meta != "" {
					if len(r.Meta) > 1 && r.Meta[0] == '@' && r.Meta[1] == '@' {
						hunk++
						hidden = folded[hunk]
						curNew = parseHunkNewStart(r.Meta)
						items = append(items, patchListItem{
							key:       patchRowKey{file: f.Path, kind: patchItemHunkHeader, hunk: hunk, row: rowIndex, split: split, wrap: wrap, fontSize: fontKey},
							fileIndex: fileIndex,
							file:      f,
							hunk:      hunk,
							jumpLine:  curNew,
							line:      diffLine{Kind: diffLineHunk, Text: r.Meta, Hunk: hunk},
							fileMinW:  colMinW,
						})
						continue
					}
					if diffNoiseMeta(r.Meta) {
						continue
					}
					items = append(items, patchListItem{
						key:       patchRowKey{file: f.Path, kind: patchItemMetaLine, hunk: hunk, row: rowIndex, split: split, wrap: wrap, fontSize: fontKey},
						fileIndex: fileIndex,
						file:      f,
						hunk:      hunk,
						line:      diffLine{Kind: diffLineMeta, Text: r.Meta},
						fileMinW:  colMinW,
					})
					continue
				}
				jumpLine := curNew
				if r.NewNumber > 0 {
					jumpLine = r.NewNumber
					curNew = r.NewNumber + 1
				}
				if hidden {
					continue
				}
				items = append(items, patchListItem{
					key:       patchRowKey{file: f.Path, kind: patchItemSplitRow, hunk: hunk, row: rowIndex, split: split, wrap: wrap, fontSize: fontKey},
					fileIndex: fileIndex,
					file:      f,
					hunk:      hunk,
					jumpLine:  jumpLine,
					splitRow:  r,
					fileMinW:  colMinW,
				})
			}
			continue
		}

		uniMinW := float32(0)
		if !wrap {
			uniMinW = unifiedRowMinWidthForColumns(f.uniMaxCols, fontSize)
			if total := uniMinW + diffHunksIndent; total > maxRowW {
				maxRowW = total
			}
		}
		allLines := f.uniLines
		hunk, hidden, curNew := -1, false, 1
		for lineIndex, line := range allLines {
			if line.Kind == diffLineHunk {
				hunk++
				hidden = folded[hunk]
				curNew = parseHunkNewStart(line.Text)
				line.Hunk = hunk
				items = append(items, patchListItem{
					key:       patchRowKey{file: f.Path, kind: patchItemHunkHeader, hunk: hunk, row: lineIndex, split: split, wrap: wrap, fontSize: fontKey},
					fileIndex: fileIndex,
					file:      f,
					hunk:      hunk,
					jumpLine:  curNew,
					line:      line,
					fileMinW:  uniMinW,
				})
				continue
			}
			jumpLine := curNew
			if line.NewNumber > 0 {
				jumpLine = line.NewNumber
				curNew = line.NewNumber + 1
			}
			if hidden {
				continue
			}
			kind := patchItemUnifiedLine
			if line.Kind == diffLineMeta {
				kind = patchItemMetaLine
			}
			items = append(items, patchListItem{
				key:       patchRowKey{file: f.Path, kind: kind, hunk: hunk, row: lineIndex, split: split, wrap: wrap, fontSize: fontKey},
				fileIndex: fileIndex,
				file:      f,
				hunk:      hunk,
				jumpLine:  jumpLine,
				line:      line,
				fileMinW:  uniMinW,
			})
		}
	}
	return items, maxRowW
}

// paintPatchFiles paints every file of a patch using ui.List row virtualization.
func paintPatchFiles(c *ui.Context, m Model, source string, st diff.Style) {
	if m.Workbench == nil {
		host := ui.Column(c).Fill().MinHeight(0).Label(word("差异面板", "Diff panel"))
		view := ui.Local(host, "diffsurface-standalone-patch-view", func() patchViewState { return patchViewState{} })
		host.Children(func() {
			paintVirtualizedPatchList(c, m, view, source, st)
		})
		return
	}
	paintVirtualizedPatchList(c, m, &m.Workbench.View, source, st)
}

func paintVirtualizedPatchList(c *ui.Context, m Model, view *patchViewState, source string, st diff.Style) {
	items, maxRowW := buildPatchListItemsForFontSize(view, source, st.FontSize)
	if len(items) == 0 {
		return
	}
	// Copy reads the same logical rows as the painter, including rows that
	// virtualization has never built. layoutSeq changes on source replacement
	// and fold/view changes; row keys keep the remaining endpoints attached.
	textRows := func(i int) []string { return patchSelectableParagraphs(items[i]) }
	view.draftReference.bind(m)
	paintDraftReferenceStatus(c, &view.draftReference)
	if view.Wrap {
		ui.List(c, view.ensureList(), len(items)).
			ItemKey(func(i int) any { return items[i].key }).
			SelectionText(view.layoutSeq, textRows).
			Fill().
			MinHeight(0).
			Gap(0).
			Padding(design.Sp(2), design.Sp(3), design.Sp(4), design.Sp(3)).
			Selectable().
			Rows(func(row ui.ListRow) {
				paintPatchListItem(row.Context, m, view, items[row.Index], st, 0)
			})
		handlePatchKeyboardNavigation(c, view, items)
		return
	}
	listW := max(view.viewportW, maxRowW+24)
	rowMinW := max(listW-24, 0)
	inv := c.Services().Invalidate
	ui.ScrollHorizontal(c).Fill().MinHeight(0).ObserveLayout(func(box ui.Rect) {
		if box.W > 0 && box.W != view.viewportW {
			view.viewportW = box.W
			if inv != nil {
				inv()
			}
		}
	}).Children(func() {
		ui.List(c, view.ensureList(), len(items)).
			ItemKey(func(i int) any { return items[i].key }).
			SelectionText(view.layoutSeq, textRows).
			Width(listW).
			FillHeight().
			MinHeight(0).
			Gap(0).
			Padding(design.Sp(2), design.Sp(3), design.Sp(4), design.Sp(3)).
			Selectable().
			Rows(func(row ui.ListRow) {
				paintPatchListItem(row.Context, m, view, items[row.Index], st, rowMinW)
			})
		handlePatchKeyboardNavigation(c, view, items)
	})
}

func patchNavigationTarget(items []patchListItem, start, dir int, kind patchItemKind) int {
	if dir > 0 {
		for i := start + 1; i < len(items); i++ {
			if items[i].key.kind == kind {
				return i
			}
		}
		return -1
	}
	for i := start - 1; i >= 0; i-- {
		if items[i].key.kind == kind {
			return i
		}
	}
	return -1
}

func movePatchNavigation(view *patchViewState, items []patchListItem, dir int, kind patchItemKind) bool {
	if view.navLayoutSeq != view.layoutSeq {
		view.navRow, view.navKey, view.navActive, view.navLayoutSeq = 0, patchRowKey{}, false, view.layoutSeq
	}
	start := view.navRow
	if !view.navActive || start < 0 || start >= len(items) {
		start, _ = view.ensureList().Visible()
		if start >= len(items) {
			start = len(items) - 1
		}
	}
	row := patchNavigationTarget(items, start, dir, kind)
	if row < 0 {
		return false
	}
	view.navRow, view.navKey, view.navActive = row, items[row].key, true
	view.ensureList().ScrollTo(row, ui.Start)
	return true
}

func handlePatchKeyboardNavigation(c *ui.Context, view *patchViewState, items []patchListItem) {
	if view.navLayoutSeq != view.layoutSeq {
		view.navRow, view.navKey, view.navActive, view.navLayoutSeq = 0, patchRowKey{}, false, view.layoutSeq
	}
	list := view.ensureList()
	switch {
	case list.Shortcut(c, 0, ui.KeyJ):
		movePatchNavigation(view, items, 1, patchItemHunkHeader)
	case list.Shortcut(c, 0, ui.KeyK):
		movePatchNavigation(view, items, -1, patchItemHunkHeader)
	case list.Shortcut(c, 0, ui.KeyBracketRight):
		movePatchNavigation(view, items, 1, patchItemFileHeader)
	case list.Shortcut(c, 0, ui.KeyBracketLeft):
		movePatchNavigation(view, items, -1, patchItemFileHeader)
	}
}

// patchSelectableParagraphs follows paintPatchListItem's selectable build order.
// Headers and gutters are explicitly unselectable. A split row has two logical
// paragraphs; endpoint clipping must not append the cell after the selected one.
func patchSelectableParagraphs(item patchListItem) []string {
	switch item.key.kind {
	case patchItemMetaLine, patchItemUnifiedLine:
		return []string{item.line.Text}
	case patchItemSplitRow:
		return []string{splitCellText(item.splitRow.Old), splitCellText(item.splitRow.New)}
	default:
		return nil
	}
}

func splitCellText(line string) string {
	if strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") || strings.HasPrefix(line, " ") {
		return line[1:]
	}
	return line
}

func paintRecordedPatchFiles(c *ui.Context, source string, split, wrap bool, st diff.Style) *patchViewState {
	host := ui.Column(c).Fill().MinWidth(0).MinHeight(0).Label(word("差异面板", "Diff panel"))
	view := ui.Local(host, "diffsurface-recorded-patch-view", func() patchViewState {
		return patchViewState{Split: split, Wrap: wrap}
	})
	if view.Split != split || view.Wrap != wrap {
		view.Split = split
		view.Wrap = wrap
		view.bumpLayout()
	}
	host.Children(func() {
		paintVirtualizedPatchList(c, Model{}, view, source, st)
	})
	return view
}

func paintPatchListItem(c *ui.Context, m Model, view *patchViewState, item patchListItem, st diff.Style, listRowMinW float32) {
	switch item.key.kind {
	case patchItemFileHeader:
		f := item.file
		if f == nil {
			return
		}
		open := !view.Closed[f.Path]
		topPad := float32(0)
		if item.fileIndex > 0 {
			topPad = 8
		}
		title := f.Path
		if title == "" {
			title = word("差异内容", "Diff contents")
		}
		header := ui.Row(c).MinWidth(0).Gap(design.Sp(1.5)).Padding(topPad, 0, 0, 0).AlignItems(ui.Center).Unselectable().Label(word("差异文件 ", "Diff file ") + title)
		if !view.Wrap && view.viewportW > 24 {
			header.Width(view.viewportW - 24)
		} else {
			header.FillWidth()
		}
		if view.navActive && view.navLayoutSeq == view.layoutSeq && view.navKey == item.key {
			ring := true
			coss.ApplyFocusRing(c, header, coss.FocusRingOptions{Radius: design.RadiusXS, Inset: true, Visible: &ring})
		}
		header.Children(func() {
			head := coss.Button(c, "", coss.ButtonOptions{
				Variant:        coss.ButtonGhost,
				Size:           coss.ButtonXS,
				Disabled:       m.OnOpenFile == nil || !safePatchPath(f.Path),
				Label:          title,
				FlexibleHeight: true,
				Content: func() {
					ui.Text(c, title).FontSize(fonttheme.InterfaceSize(12)).FixedLineHeight(fonttheme.InterfaceSize(16)).FontWeight(design.WeightMedium).TextColor(c.Theme().Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				},
			}).Grow(1).MinWidth(0).Shrink(1).Clip().Justify(ui.Start).Tooltip(f.Path)
			if head.Clicked() && m.OnOpenFile != nil {
				if err := m.OnOpenFile(f.Path); err != nil && m.Workbench != nil {
					m.Workbench.Status = errcopy.Sentence(err)
				}
			}
			paintPatchFileActions(c, m, f.Path)
			fold := i18n.T(i18n.KeySurfacesDiffExpandAll)
			if open {
				fold = i18n.T(i18n.KeySurfacesDiffCollapseAll)
			}
			toggle := coss.Button(c, "", coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Label:   fold,
				Content: func() {
					if open {
						ui.Icon(c, diffChevronDownIcon).Size(10, 10).TextColor(st.Muted).PassThrough()
					} else {
						ui.Icon(c, diffChevronRightIcon).Size(10, 10).TextColor(st.Muted).PassThrough()
					}
				},
			}).Size(22, 22).Shrink(0).Padding(0).Radius(design.RadiusXS).AlignItems(ui.Center).Justify(ui.Center).Tooltip(fold)
			if toggle.Clicked() {
				if view.Closed == nil {
					view.Closed = map[string]bool{}
				}
				view.Closed[f.Path] = open
				view.bumpLayout()
			}
		})

	case patchItemSplitHeader:
		minWidth := float32(0)
		if !view.Wrap {
			minWidth = item.fileMinW
		}
		ui.Row(c).FillWidth().Gap(design.Sp(2)).Margin(design.Sp(2), 0, 0, diffHunksIndent).Padding(0, design.Sp(2), design.Sp(1), design.Sp(2)).Unselectable().Children(func() {
			ui.Text(c, i18n.T(i18n.KeySurfacesDiffBefore)).Grow(1).MinWidth(minWidth).FontSize(fonttheme.InterfaceSize(11)).TextColor(st.Muted)
			ui.Text(c, i18n.T(i18n.KeySurfacesDiffAfter)).Grow(1).MinWidth(minWidth).FontSize(fonttheme.InterfaceSize(11)).TextColor(st.Muted)
		})

	case patchItemHunkHeader:
		fPath := ""
		if item.file != nil {
			fPath = item.file.Path
		}
		fold := hunkFold{
			collapsed: view.foldedHunks(fPath),
			onToggle:  func(index int) { view.toggleHunk(fPath, index) },
		}
		hunkRow := ui.Row(c).MinWidth(0).Margin(design.Sp(2), 0, 0, diffHunksIndent).Gap(design.Sp(1)).AlignItems(ui.Center).Unselectable().Label(word("差异区块标题", "Diff hunk header"))
		if !view.Wrap && view.viewportW > 24+diffHunksIndent {
			hunkRow.Width(view.viewportW - 24 - diffHunksIndent)
		} else {
			hunkRow.FillWidth()
		}
		if view.navActive && view.navLayoutSeq == view.layoutSeq && view.navKey == item.key {
			ring := true
			coss.ApplyFocusRing(c, hunkRow, coss.FocusRingOptions{Radius: design.RadiusXS, Inset: true, Visible: &ring})
		}
		hunkRow.Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				paintHunkHeader(c, item.line.Text, item.hunk, st, fold)
			})
			hunkHeaderActions(c, m, item)
		})

	case patchItemMetaLine:
		minWidth := float32(0)
		if !view.Wrap {
			minWidth = item.fileMinW
		}
		paintDiffLine(c, item.line, st, minWidth, view.Wrap, nil, diffLineJump{})

	case patchItemUnifiedLine:
		minWidth := float32(0)
		if !view.Wrap {
			minWidth = max(max(listRowMinW-diffHunksIndent, 0), item.fileMinW)
		}
		var jump diffLineJump
		if item.file != nil && canOpenPatchFileAtLine(m, item.file.Path) && item.jumpLine > 0 {
			fPath := item.file.Path
			targetLine := item.jumpLine
			jump = diffLineJump{
				line:   targetLine,
				onJump: func() { openPatchFileAtLine(m, fPath, targetLine) },
			}
		}
		paintDiffLine(c, item.line, st, minWidth, view.Wrap, patchReferenceControl(c, m, view, item, unifiedDraftLine(item.line)), jump)

	case patchItemSplitRow:
		minWidth := float32(0)
		splitRow := ui.Row(c).Gap(design.Sp(2)).Margin(0, 0, 0, diffHunksIndent).AlignItems(ui.Stretch)
		if !view.Wrap {
			minWidth = item.fileMinW
			splitRow.MinWidth(max(listRowMinW-diffHunksIndent, 0))
		} else {
			splitRow.FillWidth()
		}
		r := item.splitRow
		var oldJump, newJump diffLineJump
		if item.file != nil && canOpenPatchFileAtLine(m, item.file.Path) {
			fPath := item.file.Path
			if r.OldNumber > 0 && item.jumpLine > 0 {
				targetLine := item.jumpLine
				oldJump = diffLineJump{
					line:   targetLine,
					side:   "split-old",
					onJump: func() { openPatchFileAtLine(m, fPath, targetLine) },
				}
			}
			if r.NewNumber > 0 {
				targetLine := r.NewNumber
				newJump = diffLineJump{
					line:   targetLine,
					side:   "split-new",
					onJump: func() { openPatchFileAtLine(m, fPath, targetLine) },
				}
			}
		}
		splitRow.Children(func() {
			paintSplitCell(c, r.Old, r.OldNumber, view.Wrap, minWidth, st, patchReferenceControl(c, m, view, item, splitDraftLine(r.Old, r.OldNumber, true)), oldJump)
			paintSplitCell(c, r.New, r.NewNumber, view.Wrap, minWidth, st, patchReferenceControl(c, m, view, item, splitDraftLine(r.New, r.NewNumber, false)), newJump)
		})
	}
}

// Staging belongs to the file being reviewed, not a context-only action on a
// separate commit checklist. The commit dialog keeps its own explicit selection.
func paintPatchFileActions(c *ui.Context, m Model, path string) {
	w := m.Workbench
	if w == nil || w.isReadOnlyDiffScope() || !safePatchPath(path) {
		return
	}
	busy := w.Operation != nil || w.isStagingBusy() || w.isDiscardPreparing()
	for _, change := range w.Changes {
		if change.Path != path {
			continue
		}
		if change.Unstaged() && coss.Button(c, word("暂存", "Stage"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: busy}).Shrink(0).Clicked() {
			stageCommitFile(m, change)
		}
		if change.Staged() && coss.Button(c, word("取消暂存", "Unstage"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: busy}).Shrink(0).Clicked() {
			unstageCommitFile(m, change)
		}
		if change.Unstaged() {
			ui.MenuButton(c, word("更多", "More"), func(menu *ui.Menu) {
				if menu.Item(word("还原…", "Discard file…")).Disabled(busy).Chosen() {
					reviewDiscard(m, path)
				}
			}).MinHeight(24).Shrink(0).FontSize(fonttheme.InterfaceSize(12))
		}
		return
	}
}

// splitMaxColumns returns the font-size-independent maximum display column
// count across both sides of a split diff.
func splitMaxColumns(rows []patchRow) int {
	longest := 20
	for _, r := range rows {
		if n := diffDisplayColumns(r.Old); n > longest {
			longest = n
		}
		if r.New != r.Old {
			if n := diffDisplayColumns(r.New); n > longest {
				longest = n
			}
		}
	}
	return longest
}

func splitColumnWidthForColumns(maxCols int, fontSize float32) float32 {
	return float32(maxCols+7)*diffColumnAdvance(fontSize) + diffDraftRefWidth + design.Sp(1.5)
}

// splitColumnWidth estimates the pixel width of the widest line in a hunk at
// the 11px code baseline.
func splitColumnWidth(rows []patchRow) float32 {
	return splitColumnWidthFor(rows, diffBaseFontSize)
}

func splitColumnWidthFor(rows []patchRow, fontSize float32) float32 {
	return splitColumnWidthForColumns(splitMaxColumns(rows), fontSize)
}
