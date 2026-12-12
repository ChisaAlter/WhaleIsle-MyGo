package browserpreview

import (
	"testing"

	desktop "whaleisle/internal/desktop/webview"
)

func TestTabsKeepDraftsAndSelection(t *testing.T) {
	b := NewController(nil)
	b.NewTab("")
	b.current().Draft = "https://first.example"
	first := b.current()
	b.NewTab("")
	b.current().Draft = "https://second.example"
	b.Select(0)
	if b.current() != first || b.current().Draft != "https://first.example" {
		t.Fatal("tab state was lost")
	}
	b.CloseTab(0)
	if b.current().Draft != "https://second.example" {
		t.Fatal("wrong remaining tab")
	}
	b.CloseTab(0)
	if len(b.Tabs) != 1 || b.current().Host != nil {
		t.Fatal("last tab must leave an empty tab")
	}
	// The native open request creates a new tab owned by the same visible
	// source, not a replacement for that source, nor an action after switching.
	owner := WorkspaceOwner{Authority: "fixture-host", SessionID: "session", Cwd: "/fixture/workspace", Ready: true}
	b.SetWorkspaceOwner(func() WorkspaceOwner { return owner })
	b.newHostFn = func(desktop.HostOptions) (*desktop.Host, error) { return &desktop.Host{}, nil }
	b.closeHostFn = func(*desktop.Host) error { return nil }
	defer b.Close()
	const source = "https://source.example"
	const target = "https://target.example"
	b.Navigate(source)
	old := b.current()
	b.openOwnedPopup(old, old.Host, target)
	current := b.current()
	if len(b.Tabs) != 2 || current == old || current.Draft != target || current.Host == nil ||
		old.Draft != source || old.Host != nil || !old.reclaimed || old.resumeURL != source || current.workspace != old.workspace {
		t.Fatal("valid popup replaced its source or moved to another partition")
	}
	owner.Cwd = "/fixture/other"
	b.openOwnedPopup(current, current.Host, target)
	if len(b.Tabs) != 2 {
		t.Fatal("stale workspace opened a popup")
	}
}
