package diffsurface

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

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
	if headRect.W < 180 {
		t.Fatalf("long file header path squashed below readable threshold on 300 DIP: head=%+v", headRect)
	}
	if headRect.X+headRect.W > toggleRect.X+0.5 {
		t.Fatalf("long file header collided with collapse toggle button: head=%+v toggle=%+v", headRect, toggleRect)
	}
	if toggleRect.X+toggleRect.W > float32(narrowW)+0.5 {
		t.Fatalf("file header collapse toggle overflowed narrow panel: toggle=%+v width=%d", toggleRect, narrowW)
	}
	if stageRect.Y < headRect.Y+headRect.H-0.5 {
		t.Fatalf("file header actions should wrap onto second tier below path row: head=%+v stage=%+v", headRect, stageRect)
	}
	headerControls := []struct {
		name string
		rect ui.Rect
	}{
		{"head", headRect},
		{"toggle", toggleRect},
		{"stage", stageRect},
		{"unstage", unstageRect},
		{"more", moreRect},
	}
	for i, a := range headerControls {
		if a.rect.X+a.rect.W > float32(narrowW)+0.5 {
			t.Fatalf("file header control %q overflowed narrow panel %d: rect=%+v", a.name, narrowW, a.rect)
		}
		for j := i + 1; j < len(headerControls); j++ {
			b := headerControls[j]
			if rectsOverlap2D(a.rect, b.rect) {
				t.Fatalf("file header controls %q and %q overlapped: a=%+v b=%+v", a.name, b.name, a.rect, b.rect)
			}
		}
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

func rectsOverlap2D(a, b ui.Rect) bool {
	return a.X+a.W > b.X+0.5 && b.X+b.W > a.X+0.5 &&
		a.Y+a.H > b.Y+0.5 && b.Y+b.H > a.Y+0.5
}

func TestNarrowPanelHunkHeaderChevronCenterActionsWrapAndResizeRemeasure(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	path := "internal/ui/diffsurface/patch_view.go"
	patch := "diff --git a/" + path + " b/" + path + "\nindex 1111111..2222222 100644\n--- a/" + path + "\n+++ b/" + path + "\n@@ -551,2 +551,2 @@ func paintPatchListItem()\n contextLine\n-oldLine\n+newLine\n"
	openedPath := ""
	openedLine := 0
	w := &Workbench{
		Root:        "/repo",
		Repository:  true,
		Loaded:      true,
		AgainstHEAD: false,
		Staged:      false,
		Changes: []git.Change{
			{Path: path, Index: ' ', Worktree: 'M', Added: 1, Deleted: 1},
		},
	}
	w.View.Wrap = false
	text := patch
	m := Model{
		Workbench:     w,
		WorkspaceRoot: "/repo",
		ThemeID:       theme.IDSystem,
		Text:          &text,
		OnOpenFile:    func(string) error { return nil },
		OnOpenFileAtLine: func(p string, line int) error {
			openedPath = p
			openedLine = line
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

	// Start wide (640 DIP), then shrink to 300 DIP to verify ObserveLayout calls bumpLayout
	// and re-measures row heights without overlapping code lines.
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, m, text, st) })
	}, 640, 420)
	tt.Frame()
	seqAt640 := w.View.layoutSeq

	const narrowW = 300
	tt.SetSize(narrowW, 420)
	tt.Frame()
	tt.Frame()
	if w.View.layoutSeq <= seqAt640 {
		t.Fatalf("expected viewport resize 640->300 to bump layoutSeq: before=%d after=%d", seqAt640, w.View.layoutSeq)
	}

	assertNarrowHunk := func(mode string) {
		t.Helper()
		hunkBtn, ok := tt.Find("@@ -551,2 +551,2 @@ func paintPatchListItem()")
		if !ok {
			t.Fatalf("%s: hunk header button not found", mode)
		}
		if hunkBtn.W < 150 {
			t.Fatalf("%s: hunk header button squashed on 300 DIP: rect=%+v", mode, hunkBtn)
		}
		reviewStage, ok := tt.Find("Review stage hunk: " + path + " #1")
		if !ok {
			t.Fatalf("%s: Review stage button not found", mode)
		}
		reviewDiscard, ok := tt.Find("Review discard hunk: " + path + " #1")
		if !ok {
			t.Fatalf("%s: Review discard button not found", mode)
		}
		openLine, ok := tt.Find("Open hunk line: " + path + ":551")
		if !ok {
			t.Fatalf("%s: Open line button not found", mode)
		}
		firstDiffLine, ok := tt.Find("contextLine")
		if !ok {
			t.Fatalf("%s: first diff code line not found", mode)
		}
		controls := []struct {
			name string
			rect ui.Rect
		}{
			{"hunkBtn", hunkBtn},
			{"reviewStage", reviewStage},
			{"reviewDiscard", reviewDiscard},
			{"openLine", openLine},
		}
		for i, a := range controls {
			if a.rect.X+a.rect.W > float32(narrowW)+0.5 {
				t.Fatalf("%s: hunk control %q overflowed 300 DIP: rect=%+v", mode, a.name, a.rect)
			}
			if a.rect.Y+a.rect.H > firstDiffLine.Y+0.5 {
				t.Fatalf("%s: hunk control %q overlapped first diff line: ctrl=%+v line=%+v", mode, a.name, a.rect, firstDiffLine)
			}
			for j := i + 1; j < len(controls); j++ {
				b := controls[j]
				if rectsOverlap2D(a.rect, b.rect) {
					t.Fatalf("%s: hunk controls %q and %q overlapped: a=%+v b=%+v", mode, a.name, b.name, a.rect, b.rect)
				}
			}
		}

		// Verify the 9x9 chevron icon inside paintHunkHeader is vertically centered with the button.
		foundChevron := false
		for _, nr := range tt.FlowSnapshot() {
			r := nr.Rect
			if r.W == 9 && r.H == 9 &&
				r.X >= hunkBtn.X-0.5 && r.X+r.W <= hunkBtn.X+hunkBtn.W+0.5 &&
				r.Y >= hunkBtn.Y-0.5 && r.Y+r.H <= hunkBtn.Y+hunkBtn.H+0.5 {
				foundChevron = true
				chevronCenter := r.Y + r.H/2
				btnCenter := hunkBtn.Y + hunkBtn.H/2
				if diffY := chevronCenter - btnCenter; diffY < -1.5 || diffY > 1.5 {
					t.Fatalf("%s: hunk chevron not vertically centered: chevron=%+v btn=%+v", mode, r, hunkBtn)
				}
				break
			}
		}
		if !foundChevron {
			t.Fatalf("%s: 9x9 hunk fold chevron not found inside hunk header button %+v", mode, hunkBtn)
		}
	}

	assertNarrowHunk("unwrap-300")

	// Click Open line on narrow viewport to verify interactivity.
	if err := tt.Click("Open hunk line: " + path + ":551"); err != nil {
		t.Fatalf("click Open line at 300 DIP: %v", err)
	}
	if openedPath != path || openedLine != 551 {
		t.Fatalf("Open line callback mismatch: got (%q, %d), want (%q, 551)", openedPath, openedLine, path)
	}

	// Toggle Wrap on and verify row heights re-measure cleanly with no overlap.
	w.View.Wrap = true
	w.View.bumpLayout()
	tt.Frame()
	assertNarrowHunk("wrap-300")
}

func TestWidePanelFileHeaderKeepsSingleRowStableWhenChangesArrive(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	path := "tracked.txt"
	patch := "diff --git a/" + path + " b/" + path + "\nindex 1111111..2222222 100644\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1,1 +1,1 @@\n-old\n+new\n"
	w := &Workbench{
		Root:       "/repo",
		Repository: true,
		Loaded:     true,
		Staged:     true,
	}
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
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, m, text, st) })
	}, 800, 440)
	// First frame measures viewportW=800; second frame settles into single-row wide header.
	tt.Frame()
	tt.Frame()

	const reviewUnstage = "Review unstage hunk: tracked.txt #1"
	before, ok := tt.Find(reviewUnstage)
	if !ok {
		t.Fatal("Review unstage button not found before Changes arrived")
	}

	// Simulate async finishReload populating w.Changes.
	w.Changes = []git.Change{{Path: path, Index: 'M', Worktree: ' ', Added: 1, Deleted: 1}}
	tt.Frame()

	after, ok := tt.Find(reviewUnstage)
	if !ok {
		t.Fatal("Review unstage button not found after Changes arrived")
	}
	if diffY := after.Y - before.Y; diffY < -0.5 || diffY > 0.5 {
		t.Fatalf("wide file header shifted hunk action vertically when Changes arrived: before=%+v after=%+v", before, after)
	}
}
