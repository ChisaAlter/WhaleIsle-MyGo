package diffsurface

import (
	"strings"
	"testing"
	"unicode"

	"github.com/egoist/mygo/ui"
	"golang.org/x/text/width"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/diff"
)

// TestUnifiedLinesSplitsPairedRows covers the unified view's line model: the
// parser pairs a removed line with the added line that replaced it, and the
// single-column view must show them as two bands with their own numbers.
func TestUnifiedLinesSplitsPairedRows(t *testing.T) {
	rows := splitPatchRows("@@ -1,2 +1,2 @@\n-old line\n+new line\n context\n")
	lines := unifiedLines(rows)
	if len(lines) != 4 {
		t.Fatalf("expected hunk header plus three lines, got %d: %+v", len(lines), lines)
	}
	if lines[0].Kind != diffLineHunk {
		t.Fatalf("first line is not the hunk header: %+v", lines[0])
	}
	if lines[1].Kind != diffLineDel || lines[1].Text != "old line" || lines[1].OldNumber != 1 || lines[1].NewNumber != 0 {
		t.Fatalf("removed line not split out: %+v", lines[1])
	}
	if lines[2].Kind != diffLineAdd || lines[2].Text != "new line" || lines[2].NewNumber != 1 || lines[2].OldNumber != 0 {
		t.Fatalf("added line not split out: %+v", lines[2])
	}
	if lines[3].Kind != diffLineContext || lines[3].Text != "context" {
		t.Fatalf("context line lost its leading marker: %+v", lines[3])
	}
}

// TestUnifiedMinWidthFollowsTheLongestLine keeps every band wide enough for the
// widest line, so a change tint spans the whole row inside the scroller.
func TestUnifiedMinWidthFollowsTheLongestLine(t *testing.T) {
	short := unifiedMinWidth(splitPatchRows("@@ -1 +1 @@\n-a\n+b\n"))
	long := unifiedMinWidth(splitPatchRows("@@ -1 +1 @@\n-" + "x0123456789abcdefghijklmnopqrst" + "\n+b\n"))
	if long <= short {
		t.Fatalf("longer line did not widen the band: short=%v long=%v", short, long)
	}
}

// TestDiffToolRowKeepsBothViewModes checks that the tool row exposes the two
// view modes as a choice instead of a single toggling label.
func TestDiffToolRowKeepsBothViewModes(t *testing.T) {
	workbench := &Workbench{}
	text := ""
	m := Model{Workbench: workbench, Text: &text}
	tt := ui.NewTester(func(c *ui.Context) {
		paintDiffControls(c, m)
	}, 720, 200)
	if !tt.HasText(i18n.T(i18n.KeySurfacesDiffUnified)) || !tt.HasText(i18n.T(i18n.KeySurfacesDiffSplit)) {
		t.Fatalf("tool row does not offer both view modes: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T(i18n.KeySurfacesDiffSplit)); err != nil {
		t.Fatalf("split chip is not reachable: %v", err)
	}
	if !workbench.View.Split {
		t.Fatal("split chip did not switch the view")
	}
	if err := tt.Click(i18n.T(i18n.KeySurfacesDiffWrap)); err != nil {
		t.Fatalf("wrap chip is not reachable: %v", err)
	}
	if !workbench.View.Wrap {
		t.Fatal("wrap chip did not switch wrapping")
	}
}

const singleFilePatch = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old one\n+new one\n"

func patchBodyTester(t *testing.T, workbench *Workbench) *ui.Tester {
	t.Helper()
	return patchTesterWith(t, workbench, singleFilePatch, 900, 420)
}

func patchTesterWith(t *testing.T, workbench *Workbench, patch string, width, height int) *ui.Tester {
	t.Helper()
	text := patch
	m := Model{Workbench: workbench, Text: &text}
	st := diff.Style{
		FontSize: 12,
		FG:       ui.RGB(24, 24, 24),
		Add:      ui.RGB(61, 153, 112),
		Del:      ui.RGB(224, 102, 102),
		Hunk:     ui.RGB(40, 90, 200),
		File:     ui.RGB(120, 120, 120),
		Muted:    ui.RGB(120, 120, 120),
	}
	return ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, m, text, st) })
	}, width, height)
}

// TestPatchBodyShowsLinesByDefault keeps a diff readable without a click: a
// fresh patch shows its hunk and its lines, and only an explicit collapse hides
// them.
func TestPatchBodyShowsLinesByDefault(t *testing.T) {
	workbench := &Workbench{}
	tt := patchBodyTester(t, workbench)
	if !tt.HasText("old one") || !tt.HasText("new one") {
		t.Fatalf("diff body did not render its lines: %v", tt.Texts())
	}
	if !tt.HasText("@@ -1 +1 @@") {
		t.Fatalf("hunk header missing: %v", tt.Texts())
	}
}

// TestFoldedHunkHidesItsLines covers per-hunk folding: clicking the header keeps
// the header and drops that hunk's lines.
func TestFoldedHunkHidesItsLines(t *testing.T) {
	workbench := &Workbench{}
	tt := patchBodyTester(t, workbench)
	if err := tt.Click("@@ -1 +1 @@"); err != nil {
		t.Fatalf("hunk header is not reachable: %v", err)
	}
	tt.Frame()
	if tt.HasText("old one") || tt.HasText("new one") {
		t.Fatalf("folded hunk still paints its lines: %v", tt.Texts())
	}
	if !tt.HasText("@@ -1 +1 @@") {
		t.Fatalf("folded hunk lost its header: %v", tt.Texts())
	}
	if err := tt.Click("@@ -1 +1 @@"); err != nil {
		t.Fatalf("folded header is not reachable: %v", err)
	}
	tt.Frame()
	if !tt.HasText("old one") || !tt.HasText("new one") {
		t.Fatalf("unfold did not restore the hunk: %v", tt.Texts())
	}
}

// TestHunkFoldSurvivesViewSwitch keeps the reader's fold when they flip between
// unified and split: both views read one per-file fold state.
func TestHunkFoldSurvivesViewSwitch(t *testing.T) {
	workbench := &Workbench{}
	tt := patchBodyTester(t, workbench)
	if err := tt.Click("@@ -1 +1 @@"); err != nil {
		t.Fatalf("hunk header is not reachable: %v", err)
	}
	tt.Frame()
	if tt.HasText("old one") {
		t.Fatalf("fold did not close the hunk: %v", tt.Texts())
	}
	workbench.View.Split = true
	tt.Frame()
	if tt.HasText("old one") || tt.HasText("new one") {
		t.Fatalf("switching to split reopened the folded hunk: %v", tt.Texts())
	}
	if !tt.HasText("@@ -1 +1 @@") {
		t.Fatalf("split view lost the hunk header: %v", tt.Texts())
	}
	workbench.View.Split = false
	tt.Frame()
	if tt.HasText("old one") {
		t.Fatalf("switching back to unified reopened the folded hunk: %v", tt.Texts())
	}
}

// TestSplitViewShowsBothSidesOfARow keeps the two columns aligned on one row:
// the before cell carries the removed line and the after cell the added one.
func TestSplitViewShowsBothSidesOfARow(t *testing.T) {
	workbench := &Workbench{}
	workbench.View.Split = true
	tt := patchBodyTester(t, workbench)
	for _, want := range []string{
		i18n.T(i18n.KeySurfacesDiffBefore),
		i18n.T(i18n.KeySurfacesDiffAfter),
		"old one",
		"new one",
	} {
		if !tt.HasText(want) {
			t.Fatalf("split view missing %q: %v", want, tt.Texts())
		}
	}
}

// TestWrappedSplitKeepsBothColumns covers wrapping in the two-column view: the
// same row still paints its before and after cells without a horizontal scroller.
func TestWrappedSplitKeepsBothColumns(t *testing.T) {
	workbench := &Workbench{}
	workbench.View.Split = true
	workbench.View.Wrap = true
	tt := patchBodyTester(t, workbench)
	if !tt.HasText("old one") || !tt.HasText("new one") {
		t.Fatalf("wrapped split view lost a column: %v", tt.Texts())
	}
	workbench.View.Wrap = false
	tt.Frame()
	if !tt.HasText("old one") || !tt.HasText("new one") {
		t.Fatalf("unwrapped split view lost a column: %v", tt.Texts())
	}
}

func TestDiffLineJumpUnifiedSplitAndHunkHeader(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	patch := strings.Join([]string{
		"diff --git a/sample.go b/sample.go",
		"index 1111111..2222222 100644",
		"--- a/sample.go",
		"+++ b/sample.go",
		"@@ -10,4 +20,4 @@ func demo()",
		" ctxBefore()",
		"-removedOnly()",
		"+addedLine()",
		" ctxAfter()",
		"",
	}, "\n")

	type jumpCall struct {
		path string
		line int
	}
	var jumps []jumpCall
	var refs []string
	workbench := &Workbench{}
	text := patch
	m := Model{
		Workbench:           workbench,
		WorkspaceRoot:       "/repo",
		Text:                &text,
		DraftReferenceOwner: "session-1",
		OnReferenceToDraft: func(fragment string) error {
			refs = append(refs, fragment)
			return nil
		},
		OnOpenFileAtLine: func(path string, line int) error {
			jumps = append(jumps, jumpCall{path: path, line: line})
			return nil
		},
	}
	st := diff.Style{
		FontSize: 12,
		FG:       ui.RGB(24, 24, 24),
		Add:      ui.RGB(61, 153, 112),
		Del:      ui.RGB(224, 102, 102),
		Hunk:     ui.RGB(40, 90, 200),
		File:     ui.RGB(120, 120, 120),
		Muted:    ui.RGB(120, 120, 120),
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, m, text, st) })
	}, 900, 420)

	// Hunk header Open line button jumps to hunk newStart (20).
	if err := tt.Click("Open hunk line: sample.go:20"); err != nil {
		t.Fatalf("hunk open-line button missing: %v; controls=%v", err, tt.Interactives())
	}
	// Unified view: click added line 21 gutter.
	if err := tt.Click("Jump to line 21"); err != nil {
		t.Fatalf("unified gutter jump button missing: %v; controls=%v", err, tt.Interactives())
	}
	// Coexistence with '+' draft reference button on line 21.
	if err := tt.Click("Add after line 21 to draft"); err != nil {
		t.Fatalf("draft reference button conflicted with gutter jump: %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("expected 1 draft reference, got %d", len(refs))
	}

	// Switch to split view and click context line 22 gutter.
	workbench.View.Split = true
	tt.Frame()
	if err := tt.Click("Jump to line 22"); err != nil {
		t.Fatalf("split gutter jump button missing: %v; controls=%v", err, tt.Interactives())
	}

	want := []jumpCall{
		{path: "sample.go", line: 20},
		{path: "sample.go", line: 21},
		{path: "sample.go", line: 22},
	}
	if len(jumps) != len(want) {
		t.Fatalf("jumps=%+v want=%+v", jumps, want)
	}
	for i := range want {
		if jumps[i] != want[i] {
			t.Fatalf("jump[%d]=%+v want=%+v", i, jumps[i], want[i])
		}
	}
}

// TestLongLineKeepsItsNumberAndReachesTheEnd covers the horizontal case: a line
// far wider than the pane paints whole inside the scroller (so its end is
// reachable instead of ellipsized) and the pinned gutter still shows its number.
// The two views agree about the text.
func TestLongLineKeepsItsNumberAndReachesTheEnd(t *testing.T) {
	long := strings.Repeat("0123456789", 30)
	patch := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-" + long + "\n+short\n"
	workbench := &Workbench{}
	tt := patchTesterWith(t, workbench, patch, 600, 300)
	if !tt.HasText(long) {
		t.Fatalf("long line was truncated instead of scrolling: %d chars", len(strings.Join(tt.Texts(), "")))
	}
	if !tt.HasText("1") {
		t.Fatalf("pinned gutter lost the line number: %v", tt.Texts())
	}
	workbench.View.Wrap = true
	tt.Frame()
	if !tt.HasText(long) {
		t.Fatal("wrapped view lost the long line")
	}
}

func TestWrappedUnifiedRowsExpandWithoutOverlapAndAlignGutter(t *testing.T) {
	longDel := strings.Repeat("wrapped_del_segment ", 6)
	longMeta := `\ No newline at end of file ` + strings.Repeat("metadata_detail ", 6)
	patch := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n-" + longDel + "\n+short_add\n" + longMeta + "\n"
	workbench := &Workbench{}
	workbench.View.Wrap = true
	tt := patchTesterWith(t, workbench, patch, 360, 420)

	delRow, ok := tt.Find(word("差异行 ", "Diff line ") + "del")
	if !ok {
		t.Fatal("wrapped del row not found")
	}
	addRow, ok := tt.Find(word("差异行 ", "Diff line ") + "add")
	if !ok {
		t.Fatal("wrapped add row not found")
	}
	if delRow.H <= diffRowHeight {
		t.Fatalf("wrapped del row height did not expand beyond diffRowHeight (%v): rect=%+v", diffRowHeight, delRow)
	}
	if delRow.Y+delRow.H > addRow.Y+0.5 {
		t.Fatalf("wrapped del row overlaps add row: del=%+v add=%+v", delRow, addRow)
	}

	gutters := tt.FindAll(word("差异行号栏", "Diff gutter"))
	if len(gutters) == 0 {
		t.Fatal("wrapped diff gutter not found")
	}
	if gutters[0].H < delRow.H-0.5 {
		t.Fatalf("wrapped gutter tint did not span full row height: gutter=%+v delRow=%+v", gutters[0], delRow)
	}
	numRect, ok := tt.Find("1")
	if !ok {
		t.Fatal("line number 1 not found")
	}
	bodyRect, ok := tt.Find(longDel)
	if !ok {
		t.Fatal("wrapped del text not found")
	}
	if numRect.Y < bodyRect.Y-1 || numRect.Y > bodyRect.Y+diffRowHeight {
		t.Fatalf("wrapped line number not top-aligned with first wrapped line: num=%+v body=%+v", numRect, bodyRect)
	}

	metaRect, ok := tt.Find(longMeta)
	if !ok {
		t.Fatal("wrapped meta line not found")
	}
	if metaRect.X+metaRect.W > 360+1 {
		t.Fatalf("wrapped meta line overflowed viewport width: meta=%+v", metaRect)
	}
	if metaRect.H <= diffRowHeight {
		t.Fatalf("wrapped meta line did not wrap onto multiple lines: meta=%+v", metaRect)
	}
	if addRow.Y+addRow.H > metaRect.Y+0.5 {
		t.Fatalf("add row overlaps wrapped meta line: add=%+v meta=%+v", addRow, metaRect)
	}
}

func TestWrappedSplitRowsExpandWithoutOverlap(t *testing.T) {
	longOld := strings.Repeat("wrapped_split_left_token ", 4)
	patch := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n-" + longOld + "\n+short_right\n next_context_line\n"
	workbench := &Workbench{}
	workbench.View.Split = true
	workbench.View.Wrap = true
	tt := patchTesterWith(t, workbench, patch, 420, 420)

	leftRect, ok := tt.Find(longOld)
	if !ok {
		t.Fatal("wrapped split left text not found")
	}
	rightRect, ok := tt.Find("short_right")
	if !ok {
		t.Fatal("wrapped split right text not found")
	}
	nextRect, ok := tt.Find("next_context_line")
	if !ok {
		t.Fatal("next split context row not found")
	}
	if leftRect.H <= diffRowHeight {
		t.Fatalf("wrapped split cell did not expand beyond diffRowHeight (%v): left=%+v", diffRowHeight, leftRect)
	}
	if leftRect.Y+leftRect.H > nextRect.Y+0.5 {
		t.Fatalf("wrapped split row overlaps following row: left=%+v next=%+v", leftRect, nextRect)
	}
	if rightRect.Y < leftRect.Y-1 || rightRect.Y > leftRect.Y+diffRowHeight {
		t.Fatalf("shorter split cell text not top-aligned with taller wrapped cell: right=%+v left=%+v", rightRect, leftRect)
	}
}

func TestUnwrappedDisplayWidthAccountsForTabsCJKAndSplitIndent(t *testing.T) {
	if got := diffDisplayColumns("\tab"); got != 6 {
		t.Fatalf("diffDisplayColumns tab expansion = %d, want 6", got)
	}
	if got := diffDisplayColumns("中文a"); got != 5 {
		t.Fatalf("diffDisplayColumns CJK width = %d, want 5", got)
	}

	asciiRows := splitPatchRows("@@ -1 +1 @@\n-" + strings.Repeat("a", 24) + "\n+b\n")
	cjkRows := splitPatchRows("@@ -1 +1 @@\n-" + strings.Repeat("中", 24) + "\n+b\n")
	tabRows := splitPatchRows("@@ -1 +1 @@\n-" + strings.Repeat("\t", 10) + "\n+b\n")

	if gotCJK, gotASCII := unifiedMinWidth(cjkRows), unifiedMinWidth(asciiRows); gotCJK <= gotASCII {
		t.Fatalf("unifiedMinWidth did not widen for double-width CJK runes: cjk=%v ascii=%v", gotCJK, gotASCII)
	}
	if gotTab, gotASCII := splitColumnWidth(tabRows), splitColumnWidth(asciiRows); gotTab <= gotASCII {
		t.Fatalf("splitColumnWidth did not expand tabs: tab=%v ascii=%v", gotTab, gotASCII)
	}
	if gotCJK, gotASCII := splitColumnWidth(cjkRows), splitColumnWidth(asciiRows); gotCJK <= gotASCII {
		t.Fatalf("splitColumnWidth did not widen for double-width CJK runes: cjk=%v ascii=%v", gotCJK, gotASCII)
	}

	patch := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-" + strings.Repeat("中", 20) + "\n+" + strings.Repeat("\t", 8) + "x\n"
	files := parsePatchFiles(patch)
	_, maxRowW := buildPatchItemsFromFiles(files, true, false, nil, nil, nil)
	want := splitColumnWidth(files[0].Rows)*2 + 8 + diffHunksIndent
	if maxRowW != want {
		t.Fatalf("split buildPatchItemsFromFiles maxRowW = %v, want %v (including diffHunksIndent=%v)", maxRowW, want, diffHunksIndent)
	}
}

func TestUnwrappedUnifiedAndSplitWithDraftReferenceDoNotOverflow(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	patch := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,2 @@\n-old_line_content_1234567890\n+new_line_content_1234567890_with_extra_length\n context_line\n"
	files := parsePatchFiles(patch)
	_, uniMaxW := buildPatchItemsFromFiles(files, false, false, nil, nil, nil)
	wantUniMinW := unifiedMinWidthFromLines(files[0].uniLines) + (2*3.5+1.2)*diffBaseFontSize + diffDraftRefWidth + 16
	if gotUniMinW := unifiedRowMinWidthForColumns(files[0].uniMaxCols, diffBaseFontSize); gotUniMinW != wantUniMinW {
		t.Fatalf("unifiedRowMinWidthForColumns = %v, want %v (excluding diffHunksIndent, including diffDraftRefWidth)", gotUniMinW, wantUniMinW)
	}
	if uniMaxW != wantUniMinW+diffHunksIndent {
		t.Fatalf("unified maxRowW = %v, want %v", uniMaxW, wantUniMinW+diffHunksIndent)
	}

	// Verify splitColumnWidth accounts for draft reference button width + cell gap.
	wantSplitColW := float32(diffDisplayColumns("+new_line_content_1234567890_with_extra_length")+7)*7.5 + diffDraftRefWidth + design.Sp(1.5)
	if gotSplitColW := splitColumnWidth(files[0].Rows); gotSplitColW != wantSplitColW {
		t.Fatalf("splitColumnWidth = %v, want %v", gotSplitColW, wantSplitColW)
	}

	// Render unwrapped unified view in a wide viewport (viewportW > maxRowW+24)
	// with OnReferenceToDraft bound; row must stay flush within list right padding.
	workbench := &Workbench{}
	workbench.View.Split = false
	workbench.View.Wrap = false
	text := patch
	m := Model{
		Workbench:           workbench,
		WorkspaceRoot:       "/repo",
		Text:                &text,
		DraftReferenceOwner: "session-1",
		OnReferenceToDraft:  func(string) error { return nil },
	}
	st := diff.Style{
		FontSize: 12,
		FG:       ui.RGB(24, 24, 24),
		Add:      ui.RGB(61, 153, 112),
		Del:      ui.RGB(224, 102, 102),
		Hunk:     ui.RGB(40, 90, 200),
		File:     ui.RGB(120, 120, 120),
		Muted:    ui.RGB(120, 120, 120),
	}
	const viewportW = 900
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, m, text, st) })
	}, viewportW, 420)

	addRow, ok := tt.Find("Diff line add")
	if !ok {
		t.Fatal("unified add row not found")
	}
	// List right padding is design.Sp(3) = 12; row must not overflow past viewportW-12.
	if addRow.X+addRow.W > float32(viewportW)-design.Sp(3)+0.5 {
		t.Fatalf("unwrapped unified row overflowed list right edge: row=%+v limit=%v", addRow, float32(viewportW)-design.Sp(3))
	}
	refBtn, ok := tt.Find("Add after line 1 to draft")
	if !ok {
		t.Fatal("draft reference button not found in unified view")
	}
	if refBtn.W < diffDraftRefWidth-0.5 || refBtn.X < addRow.X-0.5 || refBtn.X+refBtn.W > addRow.X+addRow.W+0.5 {
		t.Fatalf("draft reference button out of bounds: btn=%+v row=%+v", refBtn, addRow)
	}

	// Narrow viewport edge case (viewportW <= 24) and unbound OnReferenceToDraft
	// must clamp cleanly without negative widths or panics.
	narrowWB := &Workbench{}
	narrowWB.View.Wrap = false
	narrowModel := Model{Workbench: narrowWB, Text: &text}
	narrowTT := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, narrowModel, text, st) })
	}, 20, 300)
	if narrowRow, ok := narrowTT.Find("Diff line add"); ok && narrowRow.W < 0 {
		t.Fatalf("narrow unwrapped row had negative width: %+v", narrowRow)
	}

	// Render unwrapped split view with OnReferenceToDraft bound.
	splitWB := &Workbench{}
	splitWB.View.Split = true
	splitWB.View.Wrap = false
	splitModel := Model{
		Workbench:           splitWB,
		WorkspaceRoot:       "/repo",
		Text:                &text,
		DraftReferenceOwner: "session-1",
		OnReferenceToDraft:  func(string) error { return nil },
	}
	splitTT := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, splitModel, text, st) })
	}, 1200, 420)
	beforeRef, ok := splitTT.Find("Add before line 1 to draft")
	if !ok {
		t.Fatal("split before draft reference button not found")
	}
	afterRef, ok := splitTT.Find("Add after line 1 to draft")
	if !ok {
		t.Fatal("split after draft reference button not found")
	}
	if beforeRef.X+beforeRef.W > afterRef.X+0.5 {
		t.Fatalf("split draft reference buttons overlapped: before=%+v after=%+v", beforeRef, afterRef)
	}
	newText, ok := splitTT.Find("new_line_content_1234567890_with_extra_length")
	if !ok {
		t.Fatal("split new line text not found")
	}
	listW := max(float32(1200), splitWB.View.cachedMaxW+24)
	if newText.X+newText.W > listW-design.Sp(3)+0.5 {
		t.Fatalf("unwrapped split text overflowed list right edge: text=%+v limit=%v", newText, listW-design.Sp(3))
	}
}

func TestNarrowPanelFileHeaderEllipsisAndActionRowWrap(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	longPath := "internal/very/deeply/nested/directory/structure/with/an/extremely_long_filename_for_header_test.go"
	patch := "diff --git a/" + longPath + " b/" + longPath + "\n--- a/" + longPath + "\n+++ b/" + longPath + "\n@@ -1 +1 @@\n-old\n+new\n"
	w := &Workbench{
		Repository: true,
		Loaded:     true,
		Changes: []git.Change{
			{Path: longPath, Index: 'M', Worktree: 'M', Added: 1, Deleted: 1},
		},
	}
	w.View.Wrap = true
	text := patch
	m := Model{
		Workbench:     w,
		WorkspaceRoot: "/repo",
		ThemeID:       theme.IDSystem,
		Text:          &text,
		OnOpenFile:    func(string) error { return nil },
	}
	st := diff.Style{
		FontSize: 12,
		FG:       ui.RGB(24, 24, 24),
		Add:      ui.RGB(61, 153, 112),
		Del:      ui.RGB(224, 102, 102),
		Hunk:     ui.RGB(40, 90, 200),
		File:     ui.RGB(120, 120, 120),
		Muted:    ui.RGB(120, 120, 120),
	}
	const narrowW = 300
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, m, text, st) })
	}, narrowW, 320)

	headRect, ok := tt.Find(longPath)
	if !ok {
		t.Fatal("file header path button not found")
	}
	stageRect, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("Stage button not found")
	}
	unstageRect, ok := tt.Find("Unstage")
	if !ok {
		t.Fatal("Unstage button not found")
	}
	moreRect, ok := tt.Find("More")
	if !ok {
		t.Fatal("More button not found")
	}
	toggleRect, ok := tt.Find(i18n.T(i18n.KeySurfacesDiffCollapseAll))
	if !ok {
		t.Fatal("collapse toggle button not found")
	}
	if headRect.X+headRect.W > stageRect.X+0.5 {
		t.Fatalf("long file header collided with Stage button: head=%+v stage=%+v", headRect, stageRect)
	}
	if stageRect.X+stageRect.W > unstageRect.X+0.5 || unstageRect.X+unstageRect.W > moreRect.X+0.5 || moreRect.X+moreRect.W > toggleRect.X+0.5 {
		t.Fatalf("header action buttons overlapped: stage=%+v unstage=%+v more=%+v toggle=%+v", stageRect, unstageRect, moreRect, toggleRect)
	}
	if toggleRect.X+toggleRect.W > float32(narrowW)+0.5 {
		t.Fatalf("file header overflowed narrow panel: toggle=%+v width=%d", toggleRect, narrowW)
	}

	// Verify narrow action rows wrap without overflowing the viewport width.
	const actionW = 190
	actionWB := &Workbench{
		Repository:    true,
		Loaded:        true,
		BaseRef:       "origin/main",
		BranchesOpen:  true,
		PublishOpen:   true,
		PublishReview: true,
		ReviewedPublish: git.PublishInput{
			Name: "owner/repo",
		},
		Remote: &remoteWorkflowState{
			Generated: &git.GeneratedPRContent{
				Repository: "owner/repo",
				Base:       "main",
				Head:       "feat/layout",
				Title:      "Fix layout",
				Body:       "Details",
			},
		},
	}
	actionModel := Model{
		Workbench:     actionWB,
		WorkspaceRoot: "/repo",
		ThemeID:       theme.IDSystem,
		Text:          &text,
	}
	actionTT := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().MinWidth(0).Children(func() {
			paintComparison(c, actionModel, c.Theme().Text, c.Theme().TextMuted)
			paintPublish(c, actionModel, c.Theme().Text, c.Theme().TextMuted)
			paintPRGeneration(c, actionModel, c.Theme().Text, c.Theme().TextMuted)
			paintBranches(c, actionModel, c.Theme().Text, c.Theme().TextMuted)
		})
	}, actionW, 900)

	for _, label := range []string{
		"Worktree changes",
		"Confirm publish repository",
		"Cancel publish",
		"Use generated copy",
		"Keep my text",
		"Refresh branches",
	} {
		rect, ok := actionTT.Find(label)
		if !ok {
			t.Fatalf("action button %q not found", label)
		}
		if rect.X+rect.W > float32(actionW)+0.5 {
			t.Fatalf("action button %q overflowed narrow width %d: rect=%+v", label, actionW, rect)
		}
	}
}

func TestDiffDisplayColumnsASCIIFastPathAndUnicodeEquivalence(t *testing.T) {
	refColumns := func(text string) int {
		cols := 0
		for _, r := range text {
			if r == '\t' {
				cols += 4
				continue
			}
			kind := width.LookupRune(r).Kind()
			if kind == width.EastAsianWide || kind == width.EastAsianFullwidth ||
				unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
				unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				cols += 2
			} else {
				cols++
			}
		}
		return cols
	}

	cases := []struct {
		name string
		text string
	}{
		{"empty", ""},
		{"pure-ascii", "func main() { fmt.Println(\"hello, world!\") }"},
		{"tabs-and-ascii", "\t\treturn a + b\t// comment"},
		{"cjk-han", "中文差异行测试"},
		{"japanese-kana", "ひらがなカタカナ"},
		{"korean-hangul", "한글테스트"},
		{"fullwidth-punctuation", "，。！？（）【】ＡＢＣ１２３"},
		{"mixed-line", "\tconst msg = \"你好，世界！\" // ok\t"},
		{"latin-accented", "café naïve résumé — ellipsis…"},
		{"invalid-utf8", "prefix\xff\xfe\x80suffix\t中\xc3"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := diffDisplayColumns(tc.text)
			want := refColumns(tc.text)
			if got != want {
				t.Fatalf("diffDisplayColumns(%q) = %d, want %d", tc.text, got, want)
			}
		})
	}
	for r := rune(0); r < 128; r++ {
		if diffWideRune(r) {
			t.Fatalf("diffWideRune(%q) = true, want false for ASCII", r)
		}
	}
}

func TestMeasurePatchFilesMetricsMatchesMultiPassReference(t *testing.T) {
	patch := strings.Join([]string{
		"diff --git a/sample.go b/sample.go",
		"index 1111111..2222222 100644",
		"--- a/sample.go",
		"+++ b/sample.go",
		"@@ -1,5 +1,6 @@ func demo()",
		" \tcontext_with_tab_and_中文_width_check_1234567890",
		"-removed_paired_line_with_fullwidth_标点（）",
		"+added_paired_line_with_extra_columns_0123456789",
		"+added_only_line_with_日本語_テスト",
		"-removed_only_line",
		`\ No newline at end of file`,
		"",
	}, "\n")

	files := parsePatchFiles(patch)
	// Also append an abnormal context row without a leading space to verify uniMaxCols does not blindly subtract 1.
	files = append(files, patchFile{
		Path: "abnormal.txt",
		Rows: []patchRow{
			{Meta: "@@ -1 +1 @@"},
			{Old: "truncated_context_without_leading_space_1234567890", New: "truncated_context_without_leading_space_1234567890", OldNumber: 1, NewNumber: 1},
			{Old: "", New: "new_only_context_without_leading_space_123456789012", NewNumber: 2},
		},
	})

	measureCalls := 0
	measurePatchFilesMetrics(files, &measureCalls)
	if measureCalls != len(files) {
		t.Fatalf("measureCalls = %d, want %d", measureCalls, len(files))
	}
	// Second call must be a no-op since metricsReady is true.
	measurePatchFilesMetrics(files, &measureCalls)
	if measureCalls != len(files) {
		t.Fatalf("second measurePatchFilesMetrics incremented counter to %d", measureCalls)
	}

	for i, f := range files {
		wantSplit := splitMaxColumns(f.Rows)
		wantUniLines := unifiedLines(f.Rows)
		wantUni := unifiedMaxColumnsFromLines(wantUniLines)
		if f.splitMaxCols != wantSplit {
			t.Fatalf("file[%d] (%s) splitMaxCols = %d, want %d", i, f.Path, f.splitMaxCols, wantSplit)
		}
		if f.uniMaxCols != wantUni {
			t.Fatalf("file[%d] (%s) uniMaxCols = %d, want %d", i, f.Path, f.uniMaxCols, wantUni)
		}
		if len(f.uniLines) != len(wantUniLines) {
			t.Fatalf("file[%d] (%s) len(uniLines) = %d, want %d", i, f.Path, len(f.uniLines), len(wantUniLines))
		}
		for j := range wantUniLines {
			if f.uniLines[j] != wantUniLines[j] {
				t.Fatalf("file[%d] (%s) uniLines[%d] = %+v, want %+v", i, f.Path, j, f.uniLines[j], wantUniLines[j])
			}
		}
	}
}

func buildBenchmarkPatch20k() string {
	var b strings.Builder
	b.Grow(1200 * 1024)
	for f := range 40 {
		name := "pkg/service/module_handler_" + string(rune('0'+f/10)) + string(rune('0'+f%10)) + ".go"
		b.WriteString("diff --git a/" + name + " b/" + name + "\n")
		b.WriteString("index 1111111..2222222 100644\n")
		b.WriteString("--- a/" + name + "\n")
		b.WriteString("+++ b/" + name + "\n")
		b.WriteString("@@ -1,350 +1,350 @@ func processRequest(ctx context.Context)\n")
		for i := range 500 {
			switch i % 4 {
			case 0, 1:
				b.WriteString(" \tresult := computeValue(ctx, requestPayload, defaultOptions)\n")
			case 2:
				b.WriteString("-\toldMetric := recordLatency(startTime, statusBeforeChange)\n")
			case 3:
				b.WriteString("+\tnewMetric := recordLatency(startTime, statusAfterChange)\n")
			}
		}
	}
	return b.String()
}

func BenchmarkDiffPrebuild20k(b *testing.B) {
	patch := buildBenchmarkPatch20k()

	b.Run("parsePatchFiles", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			files := parsePatchFiles(patch)
			if len(files) != 40 {
				b.Fatalf("expected 40 files, got %d", len(files))
			}
		}
	})

	b.Run("measurePatchFilesMetrics", func(b *testing.B) {
		parsed := parsePatchFiles(patch)
		files := make([]patchFile, len(parsed))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			copy(files, parsed)
			b.StartTimer()
			measurePatchFilesMetrics(files, nil)
		}
	})

	b.Run("prebuildPatchDocument_Unified", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			clearPrebuiltPatchCache()
			b.StartTimer()
			doc := prebuildPatchDocument(patch, false, false)
			if doc == nil || len(doc.items) == 0 {
				b.Fatal("empty unified prebuilt doc")
			}
		}
		clearPrebuiltPatchCache()
	})

	b.Run("prebuildPatchDocument_Split", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			clearPrebuiltPatchCache()
			b.StartTimer()
			doc := prebuildPatchDocument(patch, true, false)
			if doc == nil || len(doc.items) == 0 {
				b.Fatal("empty split prebuilt doc")
			}
		}
		clearPrebuiltPatchCache()
	})
}

