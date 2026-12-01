package main

import (
	"testing"
	"whaleisle/internal/desktop/deeplink"
)

func TestConversationDeepLinksLeaveToolPages(t *testing.T) {
	exclusiveRoutes := []mainRoute{
		routeComponents, routeImport, routeStartupDiagnostics, routeUpdatePreferences,
		routeSettings, routeMarket, routePlugins, routeSchedule, routeAssistant,
		routeUsage, routeIM, routeRemote, routeBrowser, routeWebView,
	}
	for _, action := range []deeplink.Action{deeplink.ActionSession, deeplink.ActionAgents} {
		t.Run(string(action), func(t *testing.T) {
			for _, prior := range exclusiveRoutes {
				var s mainState
				s.navigateMainRoute(prior)
				s.assistantService().SetOpen(true)
				s.applyDeeplink(deeplink.Target{Action: action, SessionID: "requested-session"})
				if !s.currentRoute().IsConversation() || s.assistantService().Open() {
					t.Fatalf("prior route %v remains hidden after %s: route=%v assistant=%v", prior, action, s.currentRoute(), s.assistantService().Open())
				}
				if action == deeplink.ActionAgents && (!s.filesPaneOpen || s.rightPaneTab != "agents") {
					t.Fatal("agent target did not reveal the agents pane")
				}
			}
		})
	}
}

func TestPlainOpenLinkKeepsCurrentToolPage(t *testing.T) {
	for _, prior := range []mainRoute{routeIM, routeRemote, routeMarket, routeWebView, routeBrowser, routeSettings, routeSchedule, routeUsage} {
		var s mainState
		s.navigateMainRoute(prior)
		s.assistantService().SetOpen(true)
		s.applyDeeplink(deeplink.Target{Action: deeplink.ActionOpen})
		if s.currentRoute() != prior || !s.assistantService().Open() {
			t.Fatalf("raising the window unexpectedly navigated away from %v: route=%v assistant=%v", prior, s.currentRoute(), s.assistantService().Open())
		}
	}
}
