package chrome

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
)

func TestWorkspaceCompactGitMenuAndUnavailableRightPanelHints(t *testing.T) {
	right := captionWord("切换右侧栏", "Toggle right panel")
	gitMenu := captionWord("Git 操作选项", "Git action options")
	for _, tc := range []struct{ label, hint string }{
		{right, captionWord("当前页面没有右侧栏", "No right panel on this page")},
		{gitMenu, gitMenu},
	} {
		m := WorkspaceTrailingModel{ShowSurfaces: true, SurfacesShortcut: "Ctrl+U",
			WorkspaceRoot: "fixture", GitLoaded: true, Status: &git.RepositoryStatus{IsRepo: true, Branch: "main"}, Density: "compact"}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(16).Children(func() { WorkspaceTrailing(c, m) })
		}, 520, 180)
		now := time.Now()
		tt.SetTime(now)
		r, ok := tt.Find(tc.label)
		if !ok {
			t.Fatalf("missing control %q", tc.label)
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.SetTime(now.Add(time.Second))
		if !tt.HasText(tc.hint) {
			t.Fatalf("%s: hover text=%q, want %q", tc.label, tt.Texts(), tc.hint)
		}
	}
}

func TestWorkspacePanelHintMatchesAvailableAction(t *testing.T) {
	label := captionWord("切换终端抽屉", "Toggle terminal drawer")
	unavailable := captionWord("终端抽屉不可用", "Terminal drawer unavailable")
	for _, tc := range []struct {
		name, chord, want string
		available         bool
	}{
		{"rebound", "Ctrl+Shift+Y", label + " (Ctrl+Shift+Y)", true},
		{"unbound", "", label, true},
		{"unavailable", "Ctrl+Shift+Y", unavailable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			m := WorkspaceTrailingModel{ShowTerminal: true, TerminalAvailable: tc.available,
				TerminalShortcut: tc.chord, OnToggleTerminal: func() { calls++ }}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Padding(16).Children(func() { WorkspaceTrailing(c, m) })
			}, 420, 180)
			now := time.Now()
			tt.SetTime(now)
			r, ok := tt.Find(label)
			if !ok {
				t.Fatal("no terminal control")
			}
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.SetTime(now.Add(time.Second))
			if !tt.HasText(tc.want) {
				t.Fatalf("hover text = %q; want %q", tt.Texts(), tc.want)
			}
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			if (calls == 1) != tc.available {
				t.Fatalf("available=%v, toggle calls=%d", tc.available, calls)
			}
		})
	}
}
