package diffsurface

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/diff"
)

func TestDiffsurfaceControlsExpandAt24DIPWithoutClipping(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	setSizes := func(iface, chat, code float32) {
		p := theme.Defaults()
		p.Interface.Size = iface
		p.Chat.Size = chat
		p.Code.Size = code
		theme.SetPreferences(p)
	}

	patch := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,2 @@\n-old\n+new\n"

	measure := func(iface, chat, code float32) (commitRowH, toolBtnH, moreBtnH, scopeBtnH float32) {
		setSizes(iface, chat, code)
		w := &Workbench{
			Repository: true,
			Loaded:     true,
			Changes: []git.Change{
				{Path: "a.go", Index: ' ', Worktree: 'M', Added: 1, Deleted: 1},
			},
		}
		text := patch
		m := Model{
			Workbench:     w,
			WorkspaceRoot: "/repo",
			ThemeID:       theme.IDSystem,
			Text:          &text,
		}
		tt := ui.NewTester(func(c *ui.Context) {
			theme.ApplyInterface(c)
			ui.Column(c).Fill().Children(func() {
				paintDiffControls(c, m)
				paintDiffScope(c, m)
				ui.Row(c).FillWidth().Children(func() {
					paintPatchFileActions(c, m, "a.go")
				})
				ui.Column(c).FillWidth().Label("commit-rows").Children(func() {
					paintCommitChangeRows(c, m, c.Theme().Text, c.Theme().TextMuted)
				})
			})
		}, 640, 480)

		commitRow, ok := tt.Find("commit-rows")
		if !ok {
			t.Fatalf("size=%g: commit row not found", iface)
		}
		toolBtn, ok := tt.Find(i18n.T(i18n.KeySurfacesDiffUnified))
		if !ok {
			t.Fatalf("size=%g: diff tool button not found", iface)
		}
		moreBtn, ok := tt.Find("More")
		if !ok {
			t.Fatalf("size=%g: More button not found", iface)
		}
		scopeBtn, ok := tt.Find("Unstaged changes")
		if !ok {
			t.Fatalf("size=%g: scope menu button not found", iface)
		}
		return commitRow.H, toolBtn.H, moreBtn.H, scopeBtn.H
	}

	defCommit, defTool, defMore, defScope := measure(16, 14, 13)
	bigCommit, bigTool, bigMore, bigScope := measure(24, 24, 24)
	xlCommit, xlTool, xlMore, xlScope := measure(36, 36, 36)

	if bigCommit < defCommit || xlCommit <= defCommit {
		t.Fatalf("commit row did not expand: default=%g 24=%g 36=%g", defCommit, bigCommit, xlCommit)
	}
	if bigTool < defTool || xlTool <= defTool {
		t.Fatalf("patch_view tool button did not expand: default=%g 24=%g 36=%g", defTool, bigTool, xlTool)
	}
	if bigMore <= defMore || xlMore <= bigMore {
		t.Fatalf("patch_view More button did not expand: default=%g 24=%g 36=%g", defMore, bigMore, xlMore)
	}
	if bigScope <= defScope || xlScope <= bigScope {
		t.Fatalf("workbench scope menu button did not expand: default=%g 24=%g 36=%g", defScope, bigScope, xlScope)
	}
}

func TestWorkbenchStatusBarAndCommitBadgeExpandAtLargeFonts(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	setSizes := func(iface float32) {
		p := theme.Defaults()
		p.Interface.Size = iface
		p.Chat.Size = iface
		p.Code.Size = iface
		theme.SetPreferences(p)
	}

	measure := func(iface float32) (statusH, badgeW float32) {
		setSizes(iface)
		w := &Workbench{
			Repository: true,
			Loaded:     true,
			Status:     "Ready to commit changes",
			Changes: []git.Change{
				{Path: "a.go", Index: 'M', Worktree: 'M', Added: 3, Deleted: 1},
			},
		}
		text := ""
		m := Model{
			Workbench:     w,
			WorkspaceRoot: "/repo",
			ThemeID:       theme.IDSystem,
			Text:          &text,
		}
		tt := ui.NewTester(func(c *ui.Context) {
			theme.ApplyInterface(c)
			ui.Column(c).Fill().Children(func() {
				paintWorkbench(c, m, c.Theme().Text, c.Theme().TextMuted)
				paintCommitChangeRows(c, m, c.Theme().Text, c.Theme().TextMuted)
			})
		}, 640, 480)

		statusRect, ok := tt.Find("Ready to commit changes")
		if !ok {
			t.Fatalf("size=%g: status text not found", iface)
		}
		badgeRect, ok := tt.Find("MM")
		if !ok {
			t.Fatalf("size=%g: commit status badge not found", iface)
		}
		return statusRect.H, badgeRect.W
	}

	defStatusH, defBadgeW := measure(16)
	bigStatusH, bigBadgeW := measure(24)
	xlStatusH, xlBadgeW := measure(36)

	if bigStatusH <= 18 || bigStatusH <= defStatusH || xlStatusH <= bigStatusH {
		t.Fatalf("workbench status bar did not expand without clipping: default=%g 24=%g 36=%g", defStatusH, bigStatusH, xlStatusH)
	}
	if bigBadgeW <= 22 || bigBadgeW <= defBadgeW || xlBadgeW <= bigBadgeW {
		t.Fatalf("commit status badge did not expand without clipping: default=%g 24=%g 36=%g", defBadgeW, bigBadgeW, xlBadgeW)
	}
}

func TestDiffsurfaceBaselineMetricsAt11pxAndPrebuiltCacheKeyedByFontSize(t *testing.T) {
	if got := diffRowHeightFor(11); got != diffRowHeight {
		t.Fatalf("diffRowHeightFor(11) = %v, want %v", got, diffRowHeight)
	}
	if got := diffHunkHeaderHeightFor(11); got != diffHunkHeaderHeight {
		t.Fatalf("diffHunkHeaderHeightFor(11) = %v, want %v", got, diffHunkHeaderHeight)
	}
	if got := diffColumnAdvance(11); got != 7.5 {
		t.Fatalf("diffColumnAdvance(11) = %v, want 7.5", got)
	}

	clearPrebuiltPatchCache()
	t.Cleanup(clearPrebuiltPatchCache)

	src := "diff --git a/k.go b/k.go\n--- a/k.go\n+++ b/k.go\n@@ -1,1 +1,1 @@\n-old_line_content_for_width\n+new_line_content_for_width\n"
	d11 := prebuildPatchDocumentForFontSize(src, false, false, 11)
	d20 := prebuildPatchDocumentForFontSize(src, false, false, 20.3)
	d30 := prebuildPatchDocumentForFontSize(src, false, false, 30.5)
	if d11 == nil || d20 == nil || d30 == nil {
		t.Fatal("expected prebuilt docs across font sizes")
	}
	if d11 == d20 || d20 == d30 {
		t.Fatal("prebuiltPatchCache collapsed distinct font sizes")
	}
	if d20.maxRowW <= d11.maxRowW || d30.maxRowW <= d20.maxRowW {
		t.Fatalf("prebuilt maxRowW did not grow with font size: 11=%v 20.3=%v 30.5=%v", d11.maxRowW, d20.maxRowW, d30.maxRowW)
	}
	if lookupPrebuiltPatchDocForFontSize(src, false, false, 11) != d11 ||
		lookupPrebuiltPatchDocForFontSize(src, false, false, 20.3) != d20 ||
		lookupPrebuiltPatchDocForFontSize(src, false, false, 30.5) != d30 {
		t.Fatal("prebuiltPatchCache font size lookup mismatch")
	}
}

func TestDiffsurfaceCodeFontScalingUnwrapWrapSplitAndHunkButton(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	clearPrebuiltPatchCache()
	t.Cleanup(clearPrebuiltPatchCache)

	setCodeSize := func(code float32) float32 {
		p := theme.Defaults()
		p.Code.Size = code
		theme.SetPreferences(p)
		return theme.CodeSize(11)
	}

	longLine := strings.Repeat("scaling_token_0123456789 ", 6) + "TAIL_END"
	unwrapPatch := "diff --git a/scale.go b/scale.go\n--- a/scale.go\n+++ b/scale.go\n@@ -1,2 +1,2 @@\n-" + longLine + "\n+short_after_line\n context_after\n"
	wrapPatch := "diff --git a/wrap.go b/wrap.go\n--- a/wrap.go\n+++ b/wrap.go\n@@ -1,3 +1,3 @@\n-" + strings.Repeat("wrapped_code_segment ", 5) + "\n+after_line_two\n context_line_three\n"

	sizes := []float32{13, 24, 36}

	t.Run("unified-unwrap", func(t *testing.T) {
		var prevRowH, prevHunkH, prevMaxW float32
		for _, codeSize := range sizes {
			fs := setCodeSize(codeSize)
			w := &Workbench{
				Root:        "/repo",
				Repository:  true,
				Loaded:      true,
				AgainstHEAD: true,
				Changes:     []git.Change{{Path: "scale.go", Worktree: 'M'}},
			}
			text := unwrapPatch
			m := Model{WorkspaceRoot: "/repo", Workbench: w, ThemeID: theme.IDSystem, Text: &text}
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, m)
			}, 640, 480)
			tt.Frame()

			delRow, ok := tt.Find("Diff line del")
			if !ok {
				t.Fatalf("Code.Size=%g: del row not found", codeSize)
			}
			hunkBtn, ok := tt.Find("@@ -1,2 +1,2 @@")
			if !ok {
				t.Fatalf("Code.Size=%g: hunk toggle button not found", codeSize)
			}
			if !tt.HasText(longLine) {
				t.Fatalf("Code.Size=%g: long line truncated in unified unwrap", codeSize)
			}
			if delRow.H <= fs {
				t.Fatalf("Code.Size=%g: del row height %v did not exceed font size %v", codeSize, delRow.H, fs)
			}
			if hunkBtn.H <= fs {
				t.Fatalf("Code.Size=%g: hunk button height %v did not exceed font size %v", codeSize, hunkBtn.H, fs)
			}
			if codeSize == 13 && delRow.H != diffRowHeight {
				t.Fatalf("default Code.Size=13 row height = %v, want %v", delRow.H, diffRowHeight)
			}
			if prevRowH > 0 {
				if delRow.H <= prevRowH {
					t.Fatalf("Code.Size=%g: del row height %v did not increase over %v", codeSize, delRow.H, prevRowH)
				}
				if hunkBtn.H <= prevHunkH {
					t.Fatalf("Code.Size=%g: hunk button height %v did not increase over %v", codeSize, hunkBtn.H, prevHunkH)
				}
				if w.View.cachedMaxW <= prevMaxW {
					t.Fatalf("Code.Size=%g: horizontal width %v did not increase over %v", codeSize, w.View.cachedMaxW, prevMaxW)
				}
			}
			prevRowH, prevHunkH, prevMaxW = delRow.H, hunkBtn.H, w.View.cachedMaxW
		}
	})

	t.Run("unified-wrap", func(t *testing.T) {
		var prevHunkH float32
		for _, codeSize := range sizes {
			fs := setCodeSize(codeSize)
			w := &Workbench{
				Root:        "/repo",
				Repository:  true,
				Loaded:      true,
				AgainstHEAD: true,
				Changes:     []git.Change{{Path: "wrap.go", Worktree: 'M'}},
			}
			w.View.Wrap = true
			text := wrapPatch
			m := Model{WorkspaceRoot: "/repo", Workbench: w, ThemeID: theme.IDSystem, Text: &text}
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, m)
			}, 380, 560)
			tt.Frame()

			delRow, ok := tt.Find("Diff line del")
			if !ok {
				t.Fatalf("Code.Size=%g: wrapped del row not found", codeSize)
			}
			addRow, ok := tt.Find("Diff line add")
			if !ok {
				t.Fatalf("Code.Size=%g: wrapped add row not found", codeSize)
			}
			hunkBtn, ok := tt.Find("@@ -1,3 +1,3 @@")
			if !ok {
				t.Fatalf("Code.Size=%g: wrapped hunk button not found", codeSize)
			}
			singleH := diffRowHeightFor(fs)
			if delRow.H <= singleH {
				t.Fatalf("Code.Size=%g: wrapped del row height %v did not expand beyond single-line height %v", codeSize, delRow.H, singleH)
			}
			if delRow.Y+delRow.H > addRow.Y+0.5 {
				t.Fatalf("Code.Size=%g: wrapped del row overlaps add row: del=%+v add=%+v", codeSize, delRow, addRow)
			}
			if hunkBtn.H <= fs {
				t.Fatalf("Code.Size=%g: hunk button height %v did not exceed font size %v", codeSize, hunkBtn.H, fs)
			}
			if prevHunkH > 0 && hunkBtn.H <= prevHunkH {
				t.Fatalf("Code.Size=%g: hunk button height %v did not increase over %v", codeSize, hunkBtn.H, prevHunkH)
			}
			prevHunkH = hunkBtn.H
		}
	})

	t.Run("split-unwrap", func(t *testing.T) {
		var prevRowH, prevHunkH, prevMaxW float32
		for _, codeSize := range sizes {
			fs := setCodeSize(codeSize)
			w := &Workbench{
				Root:        "/repo",
				Repository:  true,
				Loaded:      true,
				AgainstHEAD: true,
				Changes:     []git.Change{{Path: "scale.go", Worktree: 'M'}},
			}
			w.View.Split = true
			text := unwrapPatch
			m := Model{WorkspaceRoot: "/repo", Workbench: w, ThemeID: theme.IDSystem, Text: &text}
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, m)
			}, 640, 480)
			tt.Frame()

			longRect, ok := tt.Find(longLine)
			if !ok {
				t.Fatalf("Code.Size=%g: split left cell text not found", codeSize)
			}
			nextRect, ok := tt.Find("context_after")
			if !ok {
				t.Fatalf("Code.Size=%g: split context text not found", codeSize)
			}
			hunkBtn, ok := tt.Find("@@ -1,2 +1,2 @@")
			if !ok {
				t.Fatalf("Code.Size=%g: split hunk toggle button not found", codeSize)
			}
			if !tt.HasText(longLine) {
				t.Fatalf("Code.Size=%g: long line truncated in split unwrap", codeSize)
			}
			rowStep := nextRect.Y - longRect.Y
			if rowStep <= fs || hunkBtn.H <= fs {
				t.Fatalf("Code.Size=%g: split heights invalid: rowStep=%v long=%+v next=%+v hunk=%+v fs=%v", codeSize, rowStep, longRect, nextRect, hunkBtn, fs)
			}
			if prevRowH > 0 {
				if rowStep <= prevRowH {
					t.Fatalf("Code.Size=%g: split row height %v did not increase over %v", codeSize, rowStep, prevRowH)
				}
				if hunkBtn.H <= prevHunkH {
					t.Fatalf("Code.Size=%g: split hunk height %v did not increase over %v", codeSize, hunkBtn.H, prevHunkH)
				}
				if w.View.cachedMaxW <= prevMaxW {
					t.Fatalf("Code.Size=%g: split horizontal width %v did not increase over %v", codeSize, w.View.cachedMaxW, prevMaxW)
				}
			}
			prevRowH, prevHunkH, prevMaxW = rowStep, hunkBtn.H, w.View.cachedMaxW
		}
	})

	t.Run("split-wrap", func(t *testing.T) {
		for _, codeSize := range sizes {
			fs := setCodeSize(codeSize)
			w := &Workbench{
				Root:        "/repo",
				Repository:  true,
				Loaded:      true,
				AgainstHEAD: true,
				Changes:     []git.Change{{Path: "wrap.go", Worktree: 'M'}},
			}
			w.View.Split = true
			w.View.Wrap = true
			text := wrapPatch
			m := Model{WorkspaceRoot: "/repo", Workbench: w, ThemeID: theme.IDSystem, Text: &text}
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, m)
			}, 440, 560)
			tt.Frame()

			leftText := strings.Repeat("wrapped_code_segment ", 5)
			leftRect, ok := tt.Find(leftText)
			if !ok {
				t.Fatalf("Code.Size=%g: wrapped split left text not found", codeSize)
			}
			nextRect, ok := tt.Find("context_line_three")
			if !ok {
				t.Fatalf("Code.Size=%g: next split context row not found", codeSize)
			}
			singleH := diffRowHeightFor(fs)
			if leftRect.H <= singleH {
				t.Fatalf("Code.Size=%g: wrapped split cell height %v did not expand beyond single-line height %v", codeSize, leftRect.H, singleH)
			}
			if leftRect.Y+leftRect.H > nextRect.Y+0.5 {
				t.Fatalf("Code.Size=%g: wrapped split row overlaps following row: left=%+v next=%+v", codeSize, leftRect, nextRect)
			}
		}
	})

	t.Run("recorded-patch-view", func(t *testing.T) {
		var prevRowH float32
		for _, codeSize := range sizes {
			fs := setCodeSize(codeSize)
			st := diff.Style{
				FontSize: fs,
				FG:       ui.RGB(20, 20, 20),
				Add:      ui.RGB(0, 160, 0),
				Del:      ui.RGB(200, 0, 0),
				Hunk:     ui.RGB(0, 90, 200),
				File:     ui.RGB(100, 100, 100),
				Muted:    ui.RGB(120, 120, 120),
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					RecordedPatchView(c, unwrapPatch, false, false, st)
				})
			}, 640, 480)
			tt.Frame()

			delRow, ok := tt.Find("Diff line del")
			if !ok {
				t.Fatalf("Code.Size=%g: RecordedPatchView del row not found", codeSize)
			}
			if delRow.H <= fs {
				t.Fatalf("Code.Size=%g: RecordedPatchView row height %v <= font size %v", codeSize, delRow.H, fs)
			}
			if prevRowH > 0 && delRow.H <= prevRowH {
				t.Fatalf("Code.Size=%g: RecordedPatchView row height %v did not increase over %v", codeSize, delRow.H, prevRowH)
			}
			prevRowH = delRow.H
		}
	})
}

func TestDiffsurfaceDynamicCodeFontSizeChangeRefreshesListWithoutReparseOrRemeasure(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	clearPrebuiltPatchCache()
	t.Cleanup(clearPrebuiltPatchCache)

	setCodeSize := func(code float32) {
		p := theme.Defaults()
		p.Code.Size = code
		theme.SetPreferences(p)
	}
	setCodeSize(13)

	patch := buildLargeSyntheticPatch(2, 200)
	w := &Workbench{
		Root:        "/repo",
		Loaded:      true,
		Repository:  true,
		AgainstHEAD: true,
		Changes:     []git.Change{{Path: "pkg/file_00.go", Worktree: 'M'}},
	}
	defer w.ClosePane()

	m := Model{WorkspaceRoot: "/repo", Workbench: w, ThemeID: theme.IDSystem, Text: &patch}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 900, 480)
	tt.Frame()

	row13, ok := tt.Find("Diff line add")
	if !ok {
		t.Fatal("Code.Size=13: add row not found")
	}
	maxW13 := w.View.cachedMaxW
	parseCalls := w.View.uiParseCalls
	measureCalls := w.View.uiMeasureCalls

	// Dynamically enlarge code font size to 24 DIP in the same Tester instance.
	setCodeSize(24)
	tt.Frame()

	row24, ok := tt.Find("Diff line add")
	if !ok {
		t.Fatal("Code.Size=24: add row not found")
	}
	maxW24 := w.View.cachedMaxW
	if row24.H <= row13.H {
		t.Fatalf("virtual list did not refresh row height on Code.Size 13->24: 13=%v 24=%v", row13.H, row24.H)
	}
	if maxW24 <= maxW13 {
		t.Fatalf("virtual list did not refresh horizontal width on Code.Size 13->24: 13=%v 24=%v", maxW13, maxW24)
	}
	if w.View.uiParseCalls != parseCalls || w.View.uiMeasureCalls != measureCalls {
		t.Fatalf("Code.Size 13->24 triggered UI parse/measure: parse %d->%d measure %d->%d", parseCalls, w.View.uiParseCalls, measureCalls, w.View.uiMeasureCalls)
	}

	// Dynamically enlarge code font size to 36 DIP in the same Tester instance.
	setCodeSize(36)
	tt.Frame()

	row36, ok := tt.Find("Diff line add")
	if !ok {
		t.Fatal("Code.Size=36: add row not found")
	}
	maxW36 := w.View.cachedMaxW
	if row36.H <= row24.H {
		t.Fatalf("virtual list did not refresh row height on Code.Size 24->36: 24=%v 36=%v", row24.H, row36.H)
	}
	if maxW36 <= maxW24 {
		t.Fatalf("virtual list did not refresh horizontal width on Code.Size 24->36: 24=%v 36=%v", maxW24, maxW36)
	}
	if w.View.uiParseCalls != parseCalls || w.View.uiMeasureCalls != measureCalls {
		t.Fatalf("Code.Size 24->36 triggered UI parse/measure: parse %d->%d measure %d->%d", parseCalls, w.View.uiParseCalls, measureCalls, w.View.uiMeasureCalls)
	}

	// Return to default 13 DIP and verify baseline geometry is restored without re-scanning.
	setCodeSize(13)
	tt.Frame()

	rowBack, ok := tt.Find("Diff line add")
	if !ok {
		t.Fatal("Code.Size=13 (restored): add row not found")
	}
	if rowBack.H != diffRowHeight {
		t.Fatalf("virtual list did not restore 22px row height at Code.Size=13: got %v", rowBack.H)
	}
	if w.View.cachedMaxW != maxW13 {
		t.Fatalf("virtual list did not restore horizontal width at Code.Size=13: got %v want %v", w.View.cachedMaxW, maxW13)
	}
	if w.View.uiParseCalls != parseCalls || w.View.uiMeasureCalls != measureCalls {
		t.Fatalf("Code.Size 36->13 triggered UI parse/measure: parse %d->%d measure %d->%d", parseCalls, w.View.uiParseCalls, measureCalls, w.View.uiMeasureCalls)
	}
}

func TestNarrow300DIPResponsivePatchHeadersAtDefaultAnd24DIP(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	clearPrebuiltPatchCache()
	t.Cleanup(clearPrebuiltPatchCache)

	longPath := "internal/very/deeply/nested/directory/structure/with/an/extremely_long_filename_for_header_test.go"
	patch := "diff --git a/" + longPath + " b/" + longPath + "\nindex 1111111..2222222 100644\n--- a/" + longPath + "\n+++ b/" + longPath + "\n@@ -12,1 +12,1 @@ func responsiveHeader()\n-old\n+new\n"

	for _, tc := range []struct {
		name              string
		iface, chat, code float32
	}{
		{name: "default-font", iface: 16, chat: 14, code: 13},
		{name: "24dip-font", iface: 24, chat: 24, code: 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := theme.Defaults()
			p.Interface.Size = tc.iface
			p.Chat.Size = tc.chat
			p.Code.Size = tc.code
			theme.SetPreferences(p)

			w := &Workbench{
				Root:        "/repo",
				Repository:  true,
				Loaded:      true,
				AgainstHEAD: false,
				Staged:      false,
				Changes: []git.Change{
					{Path: longPath, Index: 'M', Worktree: 'M', Added: 1, Deleted: 1},
				},
			}
			w.View.Wrap = true
			text := patch
			m := Model{
				Workbench:        w,
				WorkspaceRoot:    "/repo",
				ThemeID:          theme.IDSystem,
				Text:             &text,
				OnOpenFile:       func(string) error { return nil },
				OnOpenFileAtLine: func(string, int) error { return nil },
			}
			st := diff.Style{
				FontSize: theme.CodeSize(diffBaseFontSize),
				FG:       ui.RGB(24, 24, 24),
				Add:      ui.RGB(61, 153, 112),
				Del:      ui.RGB(224, 102, 102),
				Hunk:     ui.RGB(40, 90, 200),
				File:     ui.RGB(120, 120, 120),
				Muted:    ui.RGB(120, 120, 120),
			}
			const narrowW = 300
			tt := ui.NewTester(func(c *ui.Context) {
				theme.ApplyInterface(c)
				ui.Column(c).Fill().Children(func() {
					paintPatchFiles(c, m, text, st)
				})
			}, narrowW, 560)
			tt.Frame()

			headRect, ok := tt.Find(longPath)
			if !ok {
				t.Fatal("file header path button not found")
			}
			toggleRect, ok := tt.Find(i18n.T(i18n.KeySurfacesDiffCollapseAll))
			if !ok {
				t.Fatal("collapse toggle button not found")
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
			hunkRect, ok := tt.Find("@@ -12,1 +12,1 @@ func responsiveHeader()")
			if !ok {
				t.Fatal("hunk header button not found")
			}
			reviewStageRect, ok := tt.Find("Review stage hunk: " + longPath + " #1")
			if !ok {
				t.Fatal("Review stage hunk button not found")
			}
			reviewDiscardRect, ok := tt.Find("Review discard hunk: " + longPath + " #1")
			if !ok {
				t.Fatal("Review discard hunk button not found")
			}
			openLineRect, ok := tt.Find("Open hunk line: " + longPath + ":12")
			if !ok {
				t.Fatal("Open hunk line button not found")
			}
			delLineRect, ok := tt.Find("Diff line del")
			if !ok {
				t.Fatal("diff del line not found")
			}

			if headRect.W < 180 {
				t.Fatalf("path button squashed at 300 DIP: head=%+v", headRect)
			}
			if hunkRect.W < 150 {
				t.Fatalf("hunk header squashed at 300 DIP: hunk=%+v", hunkRect)
			}

			all := []struct {
				name string
				rect ui.Rect
			}{
				{"head", headRect},
				{"toggle", toggleRect},
				{"stage", stageRect},
				{"unstage", unstageRect},
				{"more", moreRect},
				{"hunk", hunkRect},
				{"reviewStage", reviewStageRect},
				{"reviewDiscard", reviewDiscardRect},
				{"openLine", openLineRect},
			}
			for i, a := range all {
				if a.rect.X+a.rect.W > float32(narrowW)+0.5 {
					t.Fatalf("control %q overflowed 300 DIP viewport: rect=%+v", a.name, a.rect)
				}
				if a.rect.Y+a.rect.H > delLineRect.Y+0.5 {
					t.Fatalf("header control %q overlapped diff code line: ctrl=%+v line=%+v", a.name, a.rect, delLineRect)
				}
				for j := i + 1; j < len(all); j++ {
					b := all[j]
					if rectsOverlap2D(a.rect, b.rect) {
						t.Fatalf("controls %q and %q overlapped: a=%+v b=%+v", a.name, b.name, a.rect, b.rect)
					}
				}
			}
		})
	}
}
