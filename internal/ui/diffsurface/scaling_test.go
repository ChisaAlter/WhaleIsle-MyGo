package diffsurface

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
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
