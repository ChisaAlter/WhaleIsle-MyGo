package frame

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestWorkspaceConversationTabBarKeyboardAndCaptionGeometry(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	m := workspaceConversationTabBarModel{
		rows: []session.WorkspaceSessionTab{{ID: "a", Title: "Alpha"}, {ID: "b", Title: "Bravo"}}, selected: "a",
	}
	selected := ""
	started := 0
	m.start = func() { started++ }
	m.selectTab = func(id string) bool { selected, m.selected = id, id; return true }
	m.moveTab = func(id, anchor string, after bool) bool {
		if len(m.rows) != 2 || id != "a" || anchor != "b" || after != (m.rows[0].ID == "a") {
			t.Fatalf("incorrect reorder target: %s around %s, after=%v on %+v", id, anchor, after, m.rows)
		}
		m.rows = []session.WorkspaceSessionTab{m.rows[1], m.rows[0]}
		return true
	}
	m.closeTab = func(id string) (string, bool) {
		if id != "b" {
			return "", false
		}
		m.closed, m.canReopen = m.rows[1], true
		m.rows = m.rows[:1]
		m.selected = "a"
		return "a", true
	}
	m.reopen = func() bool {
		m.selected = m.closed.ID
		m.rows = append(m.rows, m.closed)
		m.canReopen = false
		return true
	}
	tt := ui.NewTester(func(c *ui.Context) {
		workspaceHeaderBand(c, func() {
			ui.Row(c).Label("Native titlebar fixture").Height(workspaceCaptionHeight).FillWidth()
			workspaceConversationTabBar(c, 700, m)
		})
	}, 700, 280)
	caption, ok := tt.Find("Native titlebar fixture")
	if !ok {
		t.Fatal("missing existing titlebar landmark")
	}
	alpha := workspaceConversationTabLabel("Alpha")
	a, ok := tt.Find(alpha)
	if !ok || a.Y < caption.Y+caption.H || a.X+a.W > 700 {
		t.Fatalf("tab overlaps titlebar or clips: %v / %v", caption, a)
	}
	tt.Key(0, ui.KeyTab)
	if !tt.Focused(alpha) {
		t.Fatal("tab strip was not reachable by keyboard")
	}
	tt.Key(0, ui.KeyEnter)
	if selected != "a" {
		t.Fatal("keyboard did not select the focused conversation")
	}
	bravo := workspaceConversationTabLabel("Bravo")
	tt.Key(ui.Cmd|ui.Shift, ui.KeyPageDown)
	tt.Frame()
	b, bOK := tt.Find(bravo)
	a, aOK := tt.Find(alpha)
	if !bOK || !aOK || a.X <= b.X || !tt.Focused(alpha) || selected != "a" {
		t.Fatal("reordering with the keyboard moved selection, lost focus, or didn't update the strip")
	}
	tt.Press(a.X+16, a.Y+a.H/2)
	tt.Move(a.X+8, a.Y+a.H/2)
	tt.Move(b.X+8, b.Y+b.H/2)
	tt.Release(b.X+8, b.Y+b.H/2)
	tt.Frame()
	a, _ = tt.Find(alpha)
	b, _ = tt.Find(bravo)
	if a.X >= b.X || selected != "a" {
		t.Fatal("native tab drag failed to move the original tab without selecting a different conversation")
	}
	if err := tt.Click(bravo); err != nil || selected != "b" {
		t.Fatalf("select exact Bravo tab: %v, %q", err, selected)
	}
	if err := tt.Click(workspaceConversationTabCloseLabel("Bravo")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.Focused(alpha) {
		t.Fatal("closing the selected tab did not restore neighboring tab focus")
	}
	if err := tt.Click(workspaceConversationTabReopenLabel("Bravo")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.Focused(bravo) {
		t.Fatal("reopening did not focus the restored tab")
	}
	if err := tt.Click(newWorkspaceTabLabel()); err != nil || started != 1 || m.selected != "b" {
		t.Fatalf("tab new-conversation action did not preserve the initiating view pending the owner callback: %v, %d", err, started)
	}
	m.start, m.draft = nil, true
	tt.Frame()
	if _, ok := tt.Find("New draft"); !ok {
		t.Fatal("a current draft is not indicated while existing tabs are reachable")
	}
	if _, ok := tt.Find(bravo); !ok {
		t.Fatal("the draft concealed existing retained conversations")
	}
}

func TestWorkspaceConversationTabBarUsesCompactNativeMenu(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	defer i18n.SetLocale(old)
	selected := ""
	m := workspaceConversationTabBarModel{
		rows:     []session.WorkspaceSessionTab{{ID: "a", Title: "测试会话"}, {ID: "b", Title: "保留的长标题会话"}},
		selected: "a", selectTab: func(id string) bool { selected = id; return true },
	}
	tt := ui.NewTester(func(c *ui.Context) { workspaceConversationTabBar(c, 240, m) }, 240, 160)
	if _, ok := tt.Find(workspaceConversationTabLabel(m.rows[1].Title)); ok {
		t.Fatal("compact bar laid out overflowing tabs")
	}
	if err := tt.Click(paneLabel("会话标签", "Conversation tabs")); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(m.rows[1].Title); err != nil || selected != "b" {
		t.Fatalf("compact native selection wrong: %v, %q", err, selected)
	}
}
