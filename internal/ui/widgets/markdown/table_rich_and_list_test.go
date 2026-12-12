package markdown

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

func TestTableSelfMeasuresNarrowPaneWithoutAvailableWidth(t *testing.T) {
	source := "| 现象 | 根因 |\n|---|---|\n| EACCES | 父目录不存在或无法读取 |"
	frames := 0
	tt := ui.NewTester(func(c *ui.Context) {
		frames++
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, Style{
				DocumentLayout: true,
				FontSize:       14,
				FG:             ui.RGB(0, 0, 0),
				Muted:          ui.RGB(90, 90, 90),
			})
		})
	}, 320, 400)
	cell, ok := tt.Find("父目录不存在或无法读取")
	if !ok {
		t.Fatalf("CJK cell missing: %q", tt.Texts())
	}
	// 40% of 320 is 128 DIP; without self-measuring it would use 748*0.65=486 DIP and stay 1 line.
	if cell.W > 128 {
		t.Fatalf("self-measured narrow column width %v exceeded 40%% of 320", cell.W)
	}
	if cell.H <= BodyLineHeight(Style{FontSize: 14}) {
		t.Fatalf("expected CJK cell to wrap inside 320 DIP pane, height=%v", cell.H)
	}
	if frames > 3 {
		t.Fatalf("table width observation oscillated across %d frames", frames)
	}

	// Many columns in a 320 DIP pane must stay within 320 DIP via horizontal scrolling
	// rather than overflowing sibling content.
	wide := "| Col1 | Col2 | Col3 | Col4 | Col5 | Col6 |\n|---|---|---|---|---|---|\n| alpha | beta | gamma | delta | epsilon | zeta |"
	var tableBounds ui.Rect
	ttWide := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			box := ui.Column(c).FillWidth().MinWidth(0)
			box.ObserveLayout(func(r ui.Rect) { tableBounds = r })
			box.Children(func() {
				View(c, wide, Style{
					DocumentLayout: true,
					FontSize:       14,
					FG:             ui.RGB(0, 0, 0),
					Muted:          ui.RGB(90, 90, 90),
				})
			})
		})
	}, 320, 300)
	if tableBounds.W > 320.5 {
		t.Fatalf("wide table container overflowed 320 DIP pane: %+v", tableBounds)
	}
	for _, label := range []string{"Col1", "Col6", "alpha", "zeta"} {
		if _, ok := ttWide.Find(label); !ok {
			t.Fatalf("wide scrolled table missing cell %q", label)
		}
	}
}

func TestTableExplicitAvailableWidthTakesPrecedence(t *testing.T) {
	source := "| 现象 | 根因 |\n|---|---|\n| EACCES | 父目录不存在或无法读取 |"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, Style{
				DocumentLayout: true,
				FontSize:       14,
				FG:             ui.RGB(0, 0, 0),
				Muted:          ui.RGB(90, 90, 90),
				AvailableWidth: 748,
			})
		})
	}, 320, 300)
	cell, ok := tt.Find("父目录不存在或无法读取")
	if !ok {
		t.Fatalf("CJK cell missing: %q", tt.Texts())
	}
	if cell.H > BodyLineHeight(Style{FontSize: 14})+0.5 {
		t.Fatalf("explicit AvailableWidth=748 was overridden by 320 DIP container: height=%v", cell.H)
	}
}

func TestTableHeaderBackgroundUsesExplicitOrMutedFallback(t *testing.T) {
	source := "| Header | Value |\n|---|---|\n| row1 | 123 |"
	explicitHeader := ui.RGB(210, 225, 245)
	ttExplicit := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Children(func() {
			View(c, source, Style{
				DocumentLayout: true,
				FontSize:       14,
				FG:             ui.RGB(20, 20, 20),
				Muted:          ui.RGB(100, 100, 100),
				TableHeader:    explicitHeader,
				AvailableWidth: 400,
			})
		})
	}, 420, 200)
	headerRect, ok := ttExplicit.Find("Header")
	if !ok {
		t.Fatalf("header cell missing: %q", ttExplicit.Texts())
	}
	// Sample inside the header row padding (left of the text) to inspect the row background.
	img := ttExplicit.Image()
	px := img.RGBAAt(max(0, int(headerRect.X)-4), int(headerRect.Y+headerRect.H/2))
	if px.R != explicitHeader.R || px.G != explicitHeader.G || px.B != explicitHeader.B {
		t.Fatalf("explicit TableHeader background not painted: got %+v, want %+v", px, explicitHeader)
	}

	// Zero TableHeader must paint a non-transparent muted tint fallback (not white background).
	ttFallback := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Children(func() {
			View(c, source, Style{
				DocumentLayout: true,
				FontSize:       14,
				FG:             ui.RGB(20, 20, 20),
				Muted:          ui.RGB(80, 80, 80),
				AvailableWidth: 400,
			})
		})
	}, 420, 200)
	headerRectFB, ok := ttFallback.Find("Header")
	if !ok {
		t.Fatalf("fallback header cell missing: %q", ttFallback.Texts())
	}
	imgFB := ttFallback.Image()
	pxFB := imgFB.RGBAAt(max(0, int(headerRectFB.X)-4), int(headerRectFB.Y+headerRectFB.H/2))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	if pxFB == white {
		t.Fatalf("zero TableHeader fell back to transparent instead of a muted tint: pixel=%+v", pxFB)
	}
	if got := tableHeaderFill(nil, Style{}); got.A == 0 {
		t.Fatalf("tableHeaderFill(nil, Style{}) returned transparent color: %+v", got)
	}
}

func TestTableRichCellWidthMeasurementAccountsForCodeLinksAndMath(t *testing.T) {
	source := "| Code | Link | Math |\n|---|---|---|\n| `inline_code` | [report.md](./report.md) | $x+y$ |"
	doc := markdownGrammar(false).Parser().Parse(text.NewReader([]byte(source)))
	var cells []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if _, ok := n.(*extast.TableCell); ok {
				cells = append(cells, n)
			}
		}
		return ast.WalkContinue, nil
	})
	if len(cells) != 6 {
		t.Fatalf("expected 6 table cells, got %d", len(cells))
	}
	codeCell, linkCell, mathCell := cells[3], cells[4], cells[5]
	st := Style{
		FontSize:   14,
		FG:         ui.RGB(0, 0, 0),
		Muted:      ui.RGB(90, 90, 90),
		OnOpenFile: func(string) {},
	}
	formula := mathFormula{TeX: "x+y", Raw: "$x+y$", Display: false}
	recordResolvedMathWidth(formula, 8.0) // 8 em * 14 = 112 DIP
	t.Cleanup(func() {
		resolvedMathWidths.mu.Lock()
		delete(resolvedMathWidths.widths, formula)
		resolvedMathWidths.mu.Unlock()
	})

	var codeW, plainCodeW, linkW, plainLinkW, mathW float32
	ui.NewTester(func(c *ui.Context) {
		codeW = measureCellWidth(c, codeCell, source, st, false)
		plainCodeW, _ = c.MeasureText(0, ui.Span{Text: "inline_code", Size: InlineCodeSize(st), Font: proseFont(st)})
		linkW = measureCellWidth(c, linkCell, source, st, false)
		plainLinkW, _ = c.MeasureText(0, ui.Span{Text: "report.md", Size: st.FontSize, Font: proseFont(st)})
		mathW = measureCellWidth(c, mathCell, source, st, false)
	}, 400, 100)

	// Inline code has BackgroundPadX=5 (10 DIP total horizontal padding) plus code font metrics.
	if codeW <= plainCodeW+5 {
		t.Fatalf("inline code cell width %v did not account for BackgroundPadX/code font (plain=%v)", codeW, plainCodeW)
	}
	// File link has "\u2003 " icon prefix, adding at least ~14 DIP over plain label text.
	if linkW <= plainLinkW+10 {
		t.Fatalf("file-link cell width %v did not account for icon prefix (plain=%v)", linkW, plainLinkW)
	}
	// Resolved math width is 8.0 * 14 = 112 DIP.
	if mathW < 111.5 || mathW > 112.5 {
		t.Fatalf("math cell width = %v, want ~112 (8em * 14)", mathW)
	}

	// Render the table with plenty of room and verify inline code and file-link cells stay on one line.
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, Style{
				DocumentLayout: true,
				FontSize:       14,
				FG:             ui.RGB(0, 0, 0),
				Muted:          ui.RGB(90, 90, 90),
				OnOpenFile:     func(string) {},
				AvailableWidth: 640,
			})
		})
	}, 660, 200)
	if r, ok := tt.Find("inline_code"); !ok || r.H > BodyLineHeight(st)+0.5 {
		t.Fatalf("inline code cell unexpectedly wrapped: ok=%v rect=%+v", ok, r)
	}
	if r, ok := tt.Find("report.md"); !ok || r.H > BodyLineHeight(st)+0.5 {
		t.Fatalf("file-link cell unexpectedly wrapped: ok=%v rect=%+v", ok, r)
	}
}

func TestMathLayoutAlignmentStartCenterEnd(t *testing.T) {
	atoms := []mathAtom{
		{width: 20, ascent: 10, descent: 3},
		{width: 30, ascent: 10, descent: 3},
	}
	start := layoutMathAtoms(atoms, 100, 16, ui.Start)
	center := layoutMathAtoms(atoms, 100, 16, ui.Center)
	end := layoutMathAtoms(atoms, 100, 16, ui.End)

	if start.items[0].rect.X != 0 || start.items[1].rect.X != 20 {
		t.Fatalf("Start alignment wrong: %+v", start.items)
	}
	if center.items[0].rect.X != 25 || center.items[1].rect.X != 45 {
		t.Fatalf("Center alignment wrong: %+v", center.items)
	}
	if end.items[0].rect.X != 50 || end.items[1].rect.X != 70 {
		t.Fatalf("End alignment wrong: %+v", end.items)
	}
}

func TestTableRichCellAlignmentForCodeLinksAndMath(t *testing.T) {
	source := strings.Join([]string{
		"| Left | Center | Right |",
		"| :--- | :---: | ---: |",
		"| `a` | [u](https://example.com) | [f](./f.md) |",
		"| x | $a$ | $b$ |",
	}, "\n")
	bg := ui.RGB(255, 255, 255)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(bg).Children(func() {
			View(c, source, Style{
				DocumentLayout: true,
				FontSize:       14,
				FG:             ui.RGB(10, 10, 10),
				Muted:          ui.RGB(100, 100, 100),
				Accent:         ui.RGB(20, 80, 200),
				OnOpenURL:      func(string) {},
				OnOpenFile:     func(string) {},
				AvailableWidth: 660,
			})
		})
	}, 660, 240)

	// Each of the 3 columns is ~220 DIP wide (660 / 3).
	// Verify center-aligned URL link ink is centered inside column 2,
	// right-aligned file link ink (and its icon) is in the right half of column 3,
	// and right-aligned math cell ($b$) ink is in the right half of column 3.
	img := tt.Image()
	inkRange := func(r ui.Rect) (minX, maxX int, found bool) {
		minX = int(r.X + r.W)
		for y := int(r.Y); y < int(r.Y+r.H); y++ {
			for x := int(r.X); x < int(r.X+r.W); x++ {
				px := img.RGBAAt(x, y)
				if px.R < 200 || px.G < 200 || px.B < 200 {
					found = true
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
				}
			}
		}
		return minX, maxX, found
	}

	centerURL, ok := tt.Find("u")
	if !ok {
		t.Fatalf("center URL cell missing: %q", tt.Texts())
	}
	uMin, uMax, uFound := inkRange(centerURL)
	if !uFound {
		t.Fatalf("center URL cell painted no ink: rect=%+v", centerURL)
	}
	uCenter := float32(uMin+uMax) / 2
	col2Mid := centerURL.X + centerURL.W/2
	if uCenter < col2Mid-25 || uCenter > col2Mid+25 {
		t.Fatalf("center-aligned URL link lost alignment: ink=[%d,%d] center=%v colMid=%v rect=%+v", uMin, uMax, uCenter, col2Mid, centerURL)
	}

	rightFile, ok := tt.Find("\u2003 f")
	if !ok {
		rightFile, ok = tt.Find("f")
	}
	if !ok {
		t.Fatalf("right file-link cell missing: %q", tt.Texts())
	}
	fMin, fMax, fFound := inkRange(rightFile)
	if !fFound {
		t.Fatalf("right file-link cell painted no ink: rect=%+v", rightFile)
	}
	if float32(fMin) < rightFile.X+rightFile.W/2 {
		t.Fatalf("right-aligned file link lost alignment: ink=[%d,%d] colMid=%v rect=%+v", fMin, fMax, rightFile.X+rightFile.W/2, rightFile)
	}

	mathRect, ok := tt.Find("$b$")
	if !ok {
		t.Fatalf("right math cell missing: %q", tt.Texts())
	}
	mMin, mMax, mFound := inkRange(mathRect)
	if !mFound || float32(mMin) < mathRect.X+mathRect.W/2 {
		t.Fatalf("right-aligned math cell lost alignment: found=%v ink=[%d,%d] colMid=%v rect=%+v", mFound, mMin, mMax, mathRect.X+mathRect.W/2, mathRect)
	}
}

func TestOrderedListMultiDigitMarkersDoNotClipOrOverlap(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "%d. Item %d\n", i, i)
	}
	source := b.String()

	for _, fontSize := range []float32{14, 18} {
		t.Run(fmt.Sprintf("font_%v", fontSize), func(t *testing.T) {
			var measured100 float32
			tt := ui.NewTester(func(c *ui.Context) {
				st := Style{
					DocumentLayout: true,
					FontSize:       fontSize,
					FG:             ui.RGB(0, 0, 0),
					Muted:          ui.RGB(90, 90, 90),
				}
				measured100, _ = c.MeasureText(0, ui.Span{Text: "100.", Size: fontSize, Font: proseFont(st)})
				ui.Column(c).FillWidth().Children(func() {
					View(c, source, st)
				})
			}, 360, 4000)

			marker100, ok := tt.Find("100.")
			if !ok {
				t.Fatalf("marker 100. missing")
			}
			item100, ok := tt.Find("Item 100")
			if !ok {
				t.Fatalf("item 100 missing")
			}
			if marker100.W < measured100 {
				t.Fatalf("font %v: marker 100. width %v < measured %v (clipped)", fontSize, marker100.W, measured100)
			}
			if marker100.X+marker100.W > item100.X+0.5 {
				t.Fatalf("font %v: marker 100. (%+v) overlaps item text (%+v)", fontSize, marker100, item100)
			}
			// Marker 1. and marker 100. should share the same column width so item text aligns vertically.
			item1, ok := tt.Find("Item 1")
			if !ok {
				t.Fatalf("item 1 missing")
			}
			if item1.X != item100.X {
				t.Fatalf("font %v: item 1 X=%v != item 100 X=%v", fontSize, item1.X, item100.X)
			}
		})
	}
}

func TestWrappedFileLinkIconAlignsWithFirstLine(t *testing.T) {
	st := Style{DocumentLayout: true, FontSize: 14}
	// Multi-line rect (3 lines of 24 DIP = 72 DIP): icon must align with first line (24 DIP), not center at 36.
	wrappedRect := ui.Rect{X: 10, Y: 20, W: 180, H: 72}
	gotY := fileLinkIconY(wrappedRect, st)
	wantY := wrappedRect.Y + (BodyLineHeight(st)-14)/2 // 20 + 5 = 25
	if gotY != wantY {
		t.Fatalf("fileLinkIconY(wrapped) = %v, want %v", gotY, wantY)
	}
	// Explicit st.lineHeight (e.g. heading) takes precedence over BodyLineHeight.
	headingStyle := Style{DocumentLayout: true, FontSize: 14, lineHeight: 30}
	if got := fileLinkIconY(wrappedRect, headingStyle); got != wrappedRect.Y+(30-14)/2 {
		t.Fatalf("fileLinkIconY(heading) = %v, want %v", got, wrappedRect.Y+8)
	}

	// Render a long wrapped file link in a narrow 160 DIP pane and verify icon ink sits on line 1.
	source := "[architecture design document specification v2.md](./docs/spec-v2.md)"
	accent := ui.RGB(20, 90, 220)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Children(func() {
			View(c, source, Style{
				DocumentLayout: true,
				FontSize:       14,
				FG:             ui.RGB(20, 20, 20),
				Accent:         accent,
				OnOpenFile:     func(string) {},
			})
		})
	}, 160, 200)

	linkRect, ok := tt.Find("\u2003 architecture design document specification v2.md")
	if !ok {
		linkRect, ok = tt.Find("architecture design document specification v2.md")
	}
	if !ok {
		t.Fatalf("wrapped file link missing: %q", tt.Texts())
	}
	lineH := BodyLineHeight(Style{FontSize: 14})
	if linkRect.H < lineH*1.8 {
		t.Fatalf("expected file link to wrap across >=2 lines, rect=%+v", linkRect)
	}
	// The 14x14 document icon sits at X in [linkRect.X, linkRect.X+14).
	// Count colored pixels in line 1 vs the lower lines within that icon column.
	img := tt.Image()
	line1Ink, belowLine1Ink := 0, 0
	for y := int(linkRect.Y); y < int(linkRect.Y+linkRect.H); y++ {
		for x := int(linkRect.X); x < int(linkRect.X+14); x++ {
			px := img.RGBAAt(x, y)
			if px.B > 150 && px.R < 150 {
				if float32(y) < linkRect.Y+lineH {
					line1Ink++
				} else {
					belowLine1Ink++
				}
			}
		}
	}
	if line1Ink == 0 {
		t.Fatalf("no icon ink found on first line (rect=%+v, lineH=%v)", linkRect, lineH)
	}
	// Note: wrapped text on line 2+ starts at X=0 too, so check the first-line icon band specifically
	// has the icon pixels centered around fileLinkIconY.
	iconTop := int(fileLinkIconY(linkRect, Style{FontSize: 14}))
	iconBandInk := 0
	for y := iconTop; y < iconTop+14; y++ {
		for x := int(linkRect.X); x < int(linkRect.X+14); x++ {
			px := img.RGBAAt(x, y)
			if px.B > 150 && px.R < 150 {
				iconBandInk++
			}
		}
	}
	if iconBandInk == 0 {
		t.Fatalf("no icon ink in expected first-line icon band [%d, %d) (belowLine1Ink=%d)", iconTop, iconTop+14, belowLine1Ink)
	}
}
