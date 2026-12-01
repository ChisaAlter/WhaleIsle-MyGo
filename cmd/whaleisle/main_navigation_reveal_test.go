package main

import "testing"

func TestGlobalSessionNavigationRevealsConversation(t *testing.T) {
	exclusiveRoutes := []mainRoute{
		routeComponents, routeSettings, routeUsage, routeIM,
		routeRemote, routeWebView, routeBrowser,
		routeMarket, routePlugins, routeSchedule, routeAssistant,
	}
	for _, prior := range exclusiveRoutes {
		s := &mainState{
			settingsEmbeddedSection: "models",
		}
		s.navigateMainRoute(prior)
		s.settingsEmbeddedSection = "models"
		s.assistantService().SetOpen(true)
		s.launcherController().ResetWorkspaceDraft("unsaved workspace")
		s.marketCoordinator().SetInstallSpec("unsaved package")
		s.revealMainConversation()
		if !s.currentRoute().IsConversation() || s.assistantService().Open() || s.settingsEmbeddedSection != "" {
			t.Fatalf("exclusive page %v still masks the globally selected conversation: route=%v assistant=%v embedded=%q", prior, s.currentRoute(), s.assistantService().Open(), s.settingsEmbeddedSection)
		}
		if s.launcherController().PanelState(nil, "").Drafts.Workspace != "unsaved workspace" || s.marketCoordinator().ViewSnapshot().Value.InstallSpec != "unsaved package" {
			t.Fatal("route change discarded a resident draft")
		}
	}
}
