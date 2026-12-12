package main

import (
	"os"
	"strings"
	"testing"

	desktop "whaleisle/internal/desktop/webview"
	browserpreviewui "whaleisle/internal/ui/browserpreview"
)

func TestDockedBrowserCloseWiringCallsSuspend(t *testing.T) {
	data, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	src := string(data)
	want := `state.browserController.ViewDocked(c, themeID, mygo.Theme.IsDark(), func() { rightPaneTab = layout.Workspace.CloseKind("browser"); state.browserController.Suspend() })`
	if !strings.Contains(src, want) {
		t.Fatalf("main.go docked browser close callback does not call Suspend()")
	}
	forbidden := `state.browserController.ViewDocked(c, themeID, mygo.Theme.IsDark(), func() { rightPaneTab = layout.Workspace.CloseKind("browser"); state.browserController.Hide() })`
	if strings.Contains(src, forbidden) {
		t.Fatalf("main.go docked browser close callback still calls Hide()")
	}
}

func TestDockedBrowserCloseSuspendReleasesNonMiniHostAndPreservesDrafts(t *testing.T) {
	ctrl := browserpreviewui.NewController(nil)
	t.Cleanup(ctrl.Close)

	tab := &browserpreviewui.Tab{
		ID:    1,
		Draft: "https://example.com/docked",
		Host:  &desktop.Host{},
	}
	ctrl.Tabs = []*browserpreviewui.Tab{tab}
	ctrl.Active = 0

	ctrl.Suspend()

	if tab.Host != nil {
		t.Fatalf("Suspend() did not immediately release docked browser host")
	}
	if len(ctrl.Tabs) != 1 || tab.Draft != "https://example.com/docked" {
		t.Fatalf("Suspend() discarded tab or draft: tabs=%d draft=%q", len(ctrl.Tabs), tab.Draft)
	}
}
