package frame

import (
	"testing"

	desktop "whaleisle/internal/desktop/webview"
	"whaleisle/internal/ui/browserpreview"
)

func TestWorkspacePanesPauseAndSuspendCloseDockedBrowserHostsImmediately(t *testing.T) {
	browser := browserpreview.NewController(nil)
	t.Cleanup(browser.Close)

	first := &browserpreview.Tab{
		ID:    1,
		Draft: "https://example.com/docked",
		Host:  &desktop.Host{},
	}
	browser.Tabs = []*browserpreview.Tab{first}
	browser.Active = 0

	pane := &WorkspacePane{
		ID:      "pane-browser",
		Kind:    "browser",
		browser: browser,
	}
	w := &WorkspacePanes{
		Root:   pane,
		Active: pane.ID,
	}

	// PauseContent (window hide/minimize) immediately closes docked browser hosts
	// without losing workspace layout or tab descriptors.
	w.PauseContent()
	if first.Host != nil {
		t.Fatal("PauseContent left docked browser host alive")
	}
	if w.Root != pane || pane.browser != browser || len(browser.Tabs) != 1 || first.Draft != "https://example.com/docked" {
		t.Fatal("PauseContent lost workspace layout or browser tab descriptor")
	}

	// SuspendSession (session switch) also immediately closes docked browser hosts
	// without losing workspace layout or tab descriptors.
	first.Host = &desktop.Host{}
	w.SuspendSession()
	if first.Host != nil {
		t.Fatal("SuspendSession left docked browser host alive")
	}
	if w.Root != pane || pane.browser != browser || len(browser.Tabs) != 1 || first.Draft != "https://example.com/docked" {
		t.Fatal("SuspendSession lost workspace layout or browser tab descriptor")
	}
}
