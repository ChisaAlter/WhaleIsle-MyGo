package diffsurface

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/widgets/diff"
)

const twoWayConflictPatch = "diff --git a/app.txt b/app.txt\n" +
	"--- a/app.txt\n" +
	"+++ b/app.txt\n" +
	"@@ -1,3 +1,7 @@\n" +
	" header\n" +
	"+<<<<<<< HEAD\n" +
	" main-a\n" +
	"+=======\n" +
	"+feature-a\n" +
	"+>>>>>>> feature\n" +
	" footer\n"

const diff3ConflictPatch = "diff --git a/app.txt b/app.txt\n" +
	"--- a/app.txt\n" +
	"+++ b/app.txt\n" +
	"@@ -1,3 +1,9 @@\n" +
	" header\n" +
	"+<<<<<<< HEAD\n" +
	" main-a\n" +
	"+||||||| base\n" +
	"+base-a\n" +
	"+=======\n" +
	"+feature-a\n" +
	"+>>>>>>> feature\n" +
	" footer\n"

func TestUnifiedLinesClassifiesTwoWayAndDiff3Conflicts(t *testing.T) {
	rows2 := splitPatchRows(twoWayConflictPatch)
	lines2 := unifiedLines(rows2)
	var kinds2 []diffLineKind
	for _, l := range lines2 {
		if l.Kind >= diffLineConflictMarker {
			kinds2 = append(kinds2, l.Kind)
		}
	}
	want2 := []diffLineKind{
		diffLineConflictMarker,
		diffLineConflictOurs,
		diffLineConflictMarker,
		diffLineConflictTheirs,
		diffLineConflictMarker,
	}
	if len(kinds2) != len(want2) {
		t.Fatalf("2-way conflict kinds = %v, want %v", kinds2, want2)
	}
	for i := range want2 {
		if kinds2[i] != want2[i] {
			t.Fatalf("2-way conflict kind[%d] = %v, want %v", i, kinds2[i], want2[i])
		}
	}

	rows3 := splitPatchRows(diff3ConflictPatch)
	lines3 := unifiedLines(rows3)
	var kinds3 []diffLineKind
	for _, l := range lines3 {
		if l.Kind >= diffLineConflictMarker {
			kinds3 = append(kinds3, l.Kind)
		}
	}
	want3 := []diffLineKind{
		diffLineConflictMarker,
		diffLineConflictOurs,
		diffLineConflictMarker,
		diffLineConflictBase,
		diffLineConflictMarker,
		diffLineConflictTheirs,
		diffLineConflictMarker,
	}
	if len(kinds3) != len(want3) {
		t.Fatalf("diff3 conflict kinds = %v, want %v", kinds3, want3)
	}
	for i := range want3 {
		if kinds3[i] != want3[i] {
			t.Fatalf("diff3 conflict kind[%d] = %v, want %v", i, kinds3[i], want3[i])
		}
	}
}

func TestBuildPatchListItemsEmitsConflictHeaders(t *testing.T) {
	for _, split := range []bool{false, true} {
		view := &patchViewState{Split: split}
		items, _ := buildPatchListItems(view, diff3ConflictPatch)
		headers := 0
		for _, item := range items {
			if item.key.kind == patchItemConflictHeader {
				headers++
				if item.conflict != 0 {
					t.Fatalf("split=%v conflict index = %d, want 0", split, item.conflict)
				}
			}
		}
		if headers != 1 {
			t.Fatalf("split=%v emitted %d conflict headers, want 1", split, headers)
		}
	}
}

func TestConflictHeaderAndFileActionsRenderAndOpenEditor(t *testing.T) {
	prevLocale := i18n.Locale()
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	openedPath := ""
	openedLine := 0
	w := &Workbench{
		Root:       "/repo",
		Loaded:     true,
		Repository: true,
		Changes: []git.Change{
			{Path: "app.txt", Index: 'U', Worktree: 'U'},
		},
		RepositoryStatus: &git.RepositoryStatus{
			IsRepo:          true,
			Branch:          "main",
			Operation:       git.OperationMerge,
			ConflictedCount: 1,
		},
	}
	text := twoWayConflictPatch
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
		ui.Column(c).Fill().Children(func() {
			paintPatchFiles(c, m, text, st)
		})
	}, 960, 480)

	for _, want := range []string{
		"Conflict",
		"Conflict #1",
		"Accept current",
		"Accept incoming",
		"Keep both",
		"Open in editor",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected conflict UI text %q, got texts: %v", want, tt.Texts())
		}
	}
	if tt.HasText("Stage") || tt.HasText("Unstage") {
		t.Fatalf("conflicted file should not expose Stage/Unstage buttons: %v", tt.Texts())
	}

	if err := tt.Click("Open in editor"); err != nil {
		t.Fatalf("click Open in editor: %v", err)
	}
	if openedPath != "app.txt" || openedLine < 1 {
		t.Fatalf("OnOpenFileAtLine = (%q, %d), want (app.txt, >=1)", openedPath, openedLine)
	}
}

func TestOperationBannerAndRebaseStatusNotice(t *testing.T) {
	prevLocale := i18n.Locale()
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	// During rebase with detached HEAD, statusNotice reports rebase state rather
	// than the ordinary detached HEAD warning.
	wRebase := &Workbench{
		Root:       "/repo",
		Loaded:     true,
		Repository: true,
		Changes: []git.Change{
			{Path: "app.txt", Index: 'U', Worktree: 'U'},
		},
		RepositoryStatus: &git.RepositoryStatus{
			IsRepo:           true,
			Branch:           "",
			Operation:        git.OperationRebase,
			OperationSummary: "1/3",
			ConflictedCount:  1,
		},
	}
	notice := wRebase.statusNotice()
	if !strings.Contains(notice, "Rebase in progress") {
		t.Fatalf("statusNotice() during rebase = %q, want rebase notice", notice)
	}
	if strings.Contains(notice, "Detached HEAD") {
		t.Fatalf("statusNotice() during rebase should not show ordinary Detached HEAD warning: %q", notice)
	}

	// Ordinary detached HEAD without operation still shows Detached HEAD notice.
	wDetached := &Workbench{
		RepositoryStatus: &git.RepositoryStatus{
			IsRepo: true,
			Branch: "",
		},
	}
	if got := wDetached.statusNotice(); !strings.Contains(got, "Detached HEAD") {
		t.Fatalf("statusNotice() on ordinary detached HEAD = %q, want Detached HEAD notice", got)
	}

	// Render the in-progress operation banner and verify its contents.
	m := Model{Workbench: wRebase, WorkspaceRoot: "/repo"}
	tt := ui.NewTester(func(c *ui.Context) {
		paintOperationBanner(c, m, ui.RGB(24, 24, 24), ui.RGB(120, 120, 120))
	}, 900, 120)
	for _, want := range []string{
		"Rebase in progress (1/3)",
		"1 conflicted files remaining",
		"Conflicted files only",
		"Continue",
		"Abort",
	} {
		if !tt.HasText(want) {
			t.Fatalf("operation banner missing %q; got %v", want, tt.Texts())
		}
	}

	// Clicking "Conflicted files only" in the banner switches scope to ConflictsOnly.
	prevOps := gitOps
	gitOps.diffConflicts = func(_ context.Context, _, _ string) (string, error) {
		return twoWayConflictPatch, nil
	}
	t.Cleanup(func() { gitOps = prevOps })

	if err := tt.Click("Conflicted files only"); err != nil {
		t.Fatalf("click Conflicted files only: %v", err)
	}
	if !wRebase.ConflictsOnly {
		t.Fatal("expected wRebase.ConflictsOnly to become true after clicking filter button")
	}
	wRebase.ClosePane()
}
