package browserpreview

import (
	"testing"

	"github.com/egoist/mygo/ui"
	desktop "whaleisle/internal/desktop/webview"
)

func TestBrowserAddressFocusEscapeAndSubmitOwnership(t *testing.T) {
	const (
		start = "http://127.0.0.1:45678/start"
		next  = "http://127.0.0.1:45678/redirected"
		typed = "http://127.0.0.1:45678/用户"
	)
	tab := &Tab{ID: 1}
	b := &Controller{Tabs: []*Tab{tab}}
	admissions := 0
	b.SetWorkspaceOwner(func() WorkspaceOwner {
		admissions++
		// Deliberately withhold authority: count the real guarded Navigate
		// entry without creating a guest or contacting a network service.
		return WorkspaceOwner{}
	})
	state := desktop.State{URL: start}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().Children(func() { b.browserNavigation(c, tab, state, browserNavFull, nil) })
	}, 750, 100)
	address := browserChromeLabel("网页地址", "Web address")
	goLabel := browserChromeLabel("前往", "Go")
	if tab.Draft != start {
		t.Fatalf("initial page not displayed: %q", tab.Draft)
	}
	if err := tt.Click(address); err != nil {
		t.Fatal(err)
	}
	tt.Type(typed)
	if tab.Draft != typed {
		t.Fatalf("first focus did not select the previous address: %q", tab.Draft)
	}
	state.URL = next
	tt.Frame()
	if tab.Draft != typed || tab.lastURL != next || admissions != 0 {
		t.Fatalf("host navigation overwrote the draft or navigated again: %q, %q, %d", tab.Draft, tab.lastURL, admissions)
	}
	tt.Key(0, ui.KeyEscape)
	if tab.Draft != next || admissions != 0 || !tt.Focused(goLabel) || tab.Host != nil {
		t.Fatalf("Escape must restore the page without navigation: %q (%d calls), focus=%v", tab.Draft, admissions, tt.Interactives())
	}
	if err := tt.Click(address); err != nil {
		t.Fatal(err)
	}
	tt.Type(typed)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if admissions != 1 || tab.Host != nil {
		t.Fatalf("Enter must run guarded navigation once, got %d admissions", admissions)
	}
}
