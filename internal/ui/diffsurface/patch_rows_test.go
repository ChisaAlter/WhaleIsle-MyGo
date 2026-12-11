package diffsurface

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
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

func hasExactText(texts []string, want string) bool {
	for _, s := range texts {
		if s == want {
			return true
		}
	}
	return false
}

func TestHunkHeaderActionsRespectScopeAndOpenLine(t *testing.T) {
	patch := "diff --git a/pkg/sample.go b/pkg/sample.go\n--- a/pkg/sample.go\n+++ b/pkg/sample.go\n@@ -10,3 +10,3 @@ func demo() {\n keep\n-old\n+new\n tail\n"
	text := patch
	var openedPath string
	var openedLine int

	w := &Workbench{
		Root:       "/repo",
		Loaded:     true,
		Repository: true,
		Changes:    []git.Change{{Path: "pkg/sample.go", Index: 'M', Worktree: 'M'}},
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
	m := Model{
		Workbench:     w,
		WorkspaceRoot: "/repo",
		Text:          &text,
		OnOpenFileAtLine: func(path string, line int) error {
			openedPath = path
			openedLine = line
			return nil
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { paintPatchFiles(c, m, text, st) })
	}, 960, 420)

	// Unstaged mode: Stage hunk, Discard hunk…, Open line.
	if !hasExactText(tt.Texts(), DiffLocale("hunk.stage")) || !hasExactText(tt.Texts(), DiffLocale("hunk.discard")) || !hasExactText(tt.Texts(), DiffLocale("hunk.openLine")) {
		t.Fatalf("unstaged hunk header missing expected buttons: %v", tt.Texts())
	}
	if hasExactText(tt.Texts(), DiffLocale("hunk.unstage")) {
		t.Fatalf("unstaged mode should not show unstage button: %v", tt.Texts())
	}

	// Click Open line button -> jumps to hunk NewStart (10).
	if err := tt.Click(DiffLocale("hunk.openLine")); err != nil {
		t.Fatalf("open line button not clickable: %v", err)
	}
	if openedPath != "pkg/sample.go" || openedLine != 10 {
		t.Fatalf("open line jumped to (%q, %d), want (%q, 10)", openedPath, openedLine, "pkg/sample.go")
	}

	// Click line 11 gutter tooltip -> jumps to line 11.
	openedPath, openedLine = "", 0
	tip11 := jumpLineTooltip(11)
	if err := tt.Click(tip11); err != nil {
		t.Fatalf("gutter line 11 not clickable: %v", err)
	}
	if openedPath != "pkg/sample.go" || openedLine != 11 {
		t.Fatalf("gutter click jumped to (%q, %d), want (%q, 11)", openedPath, openedLine, "pkg/sample.go")
	}

	// Split view gutter click -> jumps to line 11.
	w.View.Split = true
	w.View.bumpLayout()
	tt.Frame()
	openedPath, openedLine = "", 0
	if err := tt.Click(tip11); err != nil {
		t.Fatalf("split view gutter line 11 not clickable: %v", err)
	}
	if openedPath != "pkg/sample.go" || openedLine != 11 {
		t.Fatalf("split gutter click jumped to (%q, %d), want (%q, 11)", openedPath, openedLine, "pkg/sample.go")
	}

	// Staged mode: shows Unstage hunk, hides Stage/Discard.
	w.View.Split = false
	w.Staged = true
	w.View.bumpLayout()
	tt.Frame()
	if !hasExactText(tt.Texts(), DiffLocale("hunk.unstage")) {
		t.Fatalf("staged mode missing unstage hunk button: %v", tt.Texts())
	}
	if hasExactText(tt.Texts(), DiffLocale("hunk.stage")) || hasExactText(tt.Texts(), DiffLocale("hunk.discard")) {
		t.Fatalf("staged mode should hide stage/discard buttons: %v", tt.Texts())
	}

	// AgainstHEAD mode: shows switch-scope guidance instead of direct write buttons.
	w.Staged = false
	w.AgainstHEAD = true
	tt.Frame()
	if !hasExactText(tt.Texts(), DiffLocale("hunk.switchToUnstaged")) {
		t.Fatalf("AgainstHEAD mode missing switch-scope guidance: %v", tt.Texts())
	}
	if hasExactText(tt.Texts(), DiffLocale("hunk.stage")) || hasExactText(tt.Texts(), DiffLocale("hunk.discard")) || hasExactText(tt.Texts(), DiffLocale("hunk.unstage")) {
		t.Fatalf("AgainstHEAD mode should hide direct hunk write buttons: %v", tt.Texts())
	}

	// Branch compare mode: hides all write and switch-scope buttons, keeps Open line.
	w.AgainstHEAD = false
	w.BaseRef = "main"
	tt.Frame()
	if hasExactText(tt.Texts(), DiffLocale("hunk.stage")) || hasExactText(tt.Texts(), DiffLocale("hunk.discard")) || hasExactText(tt.Texts(), DiffLocale("hunk.unstage")) || hasExactText(tt.Texts(), DiffLocale("hunk.switchToUnstaged")) {
		t.Fatalf("branch compare mode should hide hunk write/switch buttons: %v", tt.Texts())
	}
	if !hasExactText(tt.Texts(), DiffLocale("hunk.openLine")) {
		t.Fatalf("branch compare mode should keep open line button: %v", tt.Texts())
	}
}

func TestHunkDiscardDialogCancelAndConfirm(t *testing.T) {
	discardCalls := 0
	var discardedPlan git.HunkDiscardPlan
	withTestGitOps(t, func(ops *diffsurfaceGitOps) {
		ops.discardHunkReviewed = func(root string, plan git.HunkDiscardPlan) error {
			discardCalls++
			discardedPlan = plan
			return nil
		}
	})

	w := &Workbench{
		Root:       "/repo",
		Loaded:     true,
		Repository: true,
		HunkDiscard: &git.HunkDiscardPlan{
			Path:   "pkg/sample.go",
			Header: "@@ -10,3 +10,3 @@ func demo() {",
			Patch:  "diff --git a/pkg/sample.go b/pkg/sample.go\n--- a/pkg/sample.go\n+++ b/pkg/sample.go\n@@ -10,3 +10,3 @@\n-old\n+new\n",
		},
	}
	defer w.ClosePane()
	m := Model{Workbench: w, WorkspaceRoot: "/repo"}

	tt := ui.NewTester(func(c *ui.Context) {
		paintDiscard(c, m, c.Theme().Text, c.Theme().TextMuted)
	}, 800, 600)

	if !tt.HasText(DiffLocale("hunk.discard.title")) || !tt.HasText("pkg/sample.go") || !tt.HasText("@@ -10,3 +10,3 @@ func demo() {") {
		t.Fatalf("hunk discard dialog missing expected copy: %v", tt.Texts())
	}

	// Cancel closes dialog without invoking discardHunkReviewed.
	if err := tt.Click(DiffLocale("discard.cancel")); err != nil {
		t.Fatalf("cancel button not reachable: %v", err)
	}
	if w.HunkDiscard != nil || discardCalls != 0 {
		t.Fatalf("cancel did not close dialog cleanly: plan=%v calls=%d", w.HunkDiscard, discardCalls)
	}

	// Re-open and confirm invokes discardHunkReviewed asynchronously.
	w.HunkDiscard = &git.HunkDiscardPlan{
		Path:   "pkg/sample.go",
		Header: "@@ -10,3 +10,3 @@ func demo() {",
		Patch:  "diff --git a/pkg/sample.go b/pkg/sample.go\n--- a/pkg/sample.go\n+++ b/pkg/sample.go\n@@ -10,3 +10,3 @@\n-old\n+new\n",
	}
	tt.Frame()
	if err := tt.Click(DiffLocale("hunk.discard.confirm")); err != nil {
		t.Fatalf("confirm button not reachable: %v", err)
	}
	waitUntil(t, "hunk discard executed", func() bool {
		w.finishAsync(m)
		return w.Operation == nil && discardCalls == 1
	}, nil)
	if discardedPlan.Path != "pkg/sample.go" {
		t.Fatalf("unexpected discarded plan: %+v", discardedPlan)
	}
}
