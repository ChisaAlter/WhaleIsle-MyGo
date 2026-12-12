package projects

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
)

func TestProjectWorkspaceScopeIsReachableAndOwnerBound(t *testing.T) {
	defer i18n.SetLocale(i18n.DefaultLocale)
	for _, tc := range []struct{ locale, title, action string }{
		{i18n.LocaleEN, "Project materials", "Back to Workspace"},
		{i18n.LocaleZH, "Project 资料", "返回工作区"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			i18n.SetLocale(tc.locale)
			calls := 0
			scope := &WorkspaceScope{SessionID: "lead", WorkspaceTitle: "Fixture Repo", OnReturn: func() { calls++ }}
			m := Model{WorkspaceScope: scope}
			render := func(owner string, width int) *ui.Tester {
				return ui.NewTester(func(c *ui.Context) {
					ui.Column(c).Fill().Children(func() {
						ConversationWorkspaceScope(c, m, owner, float32(width))
					})
				}, width, 200)
			}
			for _, width := range []int{320, 640} {
				tt := render("lead", width)
				button, ok := tt.Find(tc.action)
				if !tt.HasText(tc.title) || !ok || button.X < 0 || button.X+button.W > float32(width) {
					t.Fatalf("Project scope or return action outside the viewport: %+v", button)
				}
				tt.Key(0, ui.KeyTab)
				if !tt.Focused(tc.action) {
					t.Fatal("return action is not keyboard reachable")
				}
				tt.Key(0, ui.KeyEnter)
			}
			if calls != 2 {
				t.Fatalf("keyboard returned %d times", calls)
			}
			if got := render("another", 320); got.HasText(tc.title) || got.HasText(tc.action) {
				t.Fatal("Project scope leaked into an unrelated session")
			}
			scope.OnReturn = nil
			if got := render("lead", 320); !got.HasText(tc.title) || got.HasText(tc.action) {
				t.Fatal("scope must explain an unavailable workspace without inventing a return")
			}
		})
	}
}
