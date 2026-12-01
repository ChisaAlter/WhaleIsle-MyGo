package main

import (
	"testing"

	"whaleisle/internal/harness"
	"whaleisle/internal/ui/chrome"
	webviewui "whaleisle/internal/ui/webview"
)

func TestWebViewTopInsetForOS(t *testing.T) {
	if got := webviewTopInsetForOS("windows"); got != webviewui.PanelChromeHeight {
		t.Fatalf("windows webviewTopInset = %d, want %d", got, webviewui.PanelChromeHeight)
	}
	wantOther := chrome.TitleBarHeight + webviewui.PanelChromeHeight
	for _, goos := range []string{"darwin", "linux"} {
		if got := webviewTopInsetForOS(goos); got != wantOther {
			t.Fatalf("%s webviewTopInset = %d, want %d", goos, got, wantOther)
		}
	}
}

func TestSelectMainPanelAndRevealClearActivePluginWebViewState(t *testing.T) {
	s := &mainState{
		activePluginViewLabel: "QA Panel",
		bootStatus:            harness.Status{State: harness.Ready},
	}
	s.navigateMainRoute(routeWebView)
	s.selectMainPanel("plugins")
	if s.currentRoute().IsWebView() || !s.currentRoute().IsPlugins() || s.activePluginViewLabel != "" {
		t.Fatalf("selectMainPanel left webview state dirty: route=%v label=%q", s.currentRoute(), s.activePluginViewLabel)
	}

	s.navigateMainRoute(routeWebView)
	s.activePluginViewLabel = "QA Panel"
	s.revealMainConversation()
	if !s.currentRoute().IsConversation() || s.activePluginViewLabel != "" {
		t.Fatalf("revealMainConversation left webview state dirty: route=%v label=%q", s.currentRoute(), s.activePluginViewLabel)
	}
}
