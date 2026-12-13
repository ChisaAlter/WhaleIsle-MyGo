package workbench

import (
	"sync/atomic"
	"testing"
)

func TestRoutePredicatesAndPanelMapping(t *testing.T) {
	if !RouteConversation.IsConversation() || RouteConversation.IsExclusive() || RouteConversation.IsNonAssistantExclusive() {
		t.Fatal("RouteConversation predicates mismatched")
	}
	for _, r := range []Route{RouteComponents, RouteImport, RouteStartupDiagnostics, RouteUpdatePreferences} {
		if !r.IsMaintenance() || !r.IsExclusive() || !r.IsNonAssistantExclusive() {
			t.Fatalf("maintenance route %v predicates mismatched", r)
		}
	}
	if !RouteMarket.IsMarket() || RouteMarket.IsPlugins() {
		t.Fatal("RouteMarket predicates mismatched")
	}
	if !RoutePlugins.IsMarket() || !RoutePlugins.IsPlugins() {
		t.Fatal("RoutePlugins predicates mismatched")
	}
	if !RouteWebView.IsWebView() || !RouteWebView.IsShellOverlay() || !RouteBrowser.IsBrowser() || !RouteBrowser.IsShellOverlay() {
		t.Fatal("shell overlay predicates mismatched")
	}
	if !RouteAssistant.IsAssistant() || !RouteAssistant.IsExclusive() || RouteAssistant.IsNonAssistantExclusive() {
		t.Fatal("RouteAssistant predicates mismatched")
	}

	cases := map[string]Route{
		"market":    RouteMarket,
		"plugins":   RoutePlugins,
		"schedule":  RouteSchedule,
		"assistant": RouteAssistant,
		"":          RouteConversation,
		"unknown":   RouteConversation,
	}
	for panel, want := range cases {
		if got := RouteForPanel(panel); got != want {
			t.Fatalf("RouteForPanel(%q) = %v, want %v", panel, got, want)
		}
	}
}

func TestTopCaptionModeForOS(t *testing.T) {
	for _, route := range []Route{RouteBrowser, RouteIM, RouteRemote, RouteUsage} {
		if got := TopCaptionModeForOS("windows", true, route); got != TopCaptionWindowsStandaloneStrip {
			t.Fatalf("windows standalone route %v = %v, want TopCaptionWindowsStandaloneStrip", route, got)
		}
	}
	for _, route := range []Route{RouteWebView, RouteConversation, RouteSettings, RouteMarket, RoutePlugins, RouteSchedule, RouteAssistant, RouteComponents} {
		if got := TopCaptionModeForOS("windows", true, route); got != TopCaptionNone {
			t.Fatalf("windows ready route %v = %v, want TopCaptionNone", route, got)
		}
	}
	for _, route := range []Route{RouteComponents, RouteImport, RouteStartupDiagnostics, RouteUpdatePreferences} {
		if got := TopCaptionModeForOS("windows", false, route); got != TopCaptionWindowsStandaloneStrip {
			t.Fatalf("windows offline maintenance route %v = %v, want TopCaptionWindowsStandaloneStrip", route, got)
		}
	}
	if got := TopCaptionModeForOS("darwin", true, RouteBrowser); got != TopCaptionNonWindowsLocked {
		t.Fatalf("darwin RouteBrowser = %v, want TopCaptionNonWindowsLocked", got)
	}
	if got := TopCaptionModeForOS("darwin", true, RouteConversation); got != TopCaptionNonWindowsDragStrip {
		t.Fatalf("darwin RouteConversation = %v, want TopCaptionNonWindowsDragStrip", got)
	}
	if got := TopCaptionModeForOS("linux", true, RouteSettings); got != TopCaptionNonWindowsDragStrip {
		t.Fatalf("linux RouteSettings = %v, want TopCaptionNonWindowsDragStrip", got)
	}
}

func TestRouterTokenRejectsLateAndReopenedDestination(t *testing.T) {
	var quitting atomic.Bool
	r := NewRouter(HostDeps{Quitting: quitting.Load})
	r.Navigate(RouteWebView)
	ticket := r.Capture()
	if !r.Current(ticket) || !r.Matches(ticket) {
		t.Fatal("current route rejected")
	}
	r.Navigate(RouteSettings)
	r.Navigate(RouteWebView)
	if r.Current(ticket) || r.Matches(ticket) {
		t.Fatal("a late operation can hijack a reopened destination")
	}
	fresh := r.Capture()
	quitting.Store(true)
	if r.Current(fresh) {
		t.Fatal("Current admitted a route token while quitting")
	}
}

func TestRouterNavigateDisposesPriorSurfacesAndDispatchesOnMain(t *testing.T) {
	var (
		runOnMainCalls int
		updateCalls    int
		clearEmbedded  int
		detachedClosed int
		cancelImport   int
		suspendBrowser int
		retireVisuals  int
		closeOpenUI    int
		assistantOpen  bool
		noted          []Route
	)
	r := NewRouter(HostDeps{
		HasWindow:                    func() bool { return true },
		RunOnMain:                    func(fn func()) { runOnMainCalls++; fn() },
		UpdateWindow:                 func() { updateCalls++ },
		ClearEmbeddedSettingsSection: func() { clearEmbedded++ },
		DetachWebView:                func(Token) func() { return func() { detachedClosed++ } },
		CancelImportCatalogScan:      func() { cancelImport++ },
		NoteRouteUse:                 func(route Route) { noted = append(noted, route) },
		SetAssistantOpen:             func(open bool) { assistantOpen = open },
		SuspendBrowser:               func() { suspendBrowser++ },
		StopInteractiveVisualReply:   func() { retireVisuals++ },
		CloseOpenUIWorkbench:         func() { closeOpenUI++ },
	})

	r.Navigate(RouteAssistant)
	if r.Route() != RouteAssistant || !assistantOpen || runOnMainCalls != 1 || updateCalls != 1 || clearEmbedded != 1 || detachedClosed != 1 || cancelImport != 1 || suspendBrowser != 1 || retireVisuals != 1 || closeOpenUI != 1 {
		t.Fatalf("RouteAssistant navigation side effects wrong: route=%v asst=%v main=%d upd=%d clear=%d detach=%d import=%d browser=%d visual=%d openui=%d",
			r.Route(), assistantOpen, runOnMainCalls, updateCalls, clearEmbedded, detachedClosed, cancelImport, suspendBrowser, retireVisuals, closeOpenUI)
	}

	// Navigating to RouteWebView must not detach the WebView itself and clears assistantOpen.
	r.Navigate(RouteWebView)
	if r.Route() != RouteWebView || assistantOpen || detachedClosed != 1 {
		t.Fatalf("RouteWebView navigation detached itself or kept assistant open: route=%v asst=%v detach=%d", r.Route(), assistantOpen, detachedClosed)
	}

	// Navigating to RouteSettings preserves embedded section clearing suppression and detaches WebView.
	r.Navigate(RouteSettings)
	if r.Route() != RouteSettings || clearEmbedded != 2 || detachedClosed != 2 {
		t.Fatalf("RouteSettings navigation unexpected clear=%d detach=%d", clearEmbedded, detachedClosed)
	}

	// Navigating to RouteBrowser must not suspend browser; RouteImport must not cancel import scan.
	prevSuspend := suspendBrowser
	r.Navigate(RouteBrowser)
	if suspendBrowser != prevSuspend {
		t.Fatal("RouteBrowser suspended itself")
	}
	prevImport := cancelImport
	r.Navigate(RouteImport)
	if cancelImport != prevImport {
		t.Fatal("RouteImport cancelled its own import scan")
	}

	// Navigating back to RouteConversation must not stop interactive visual replies or close OpenUI workbench.
	prevVisuals := retireVisuals
	prevOpenUI := closeOpenUI
	r.Navigate(RouteConversation)
	if retireVisuals != prevVisuals {
		t.Fatal("RouteConversation stopped its own interactive visual reply")
	}
	if closeOpenUI != prevOpenUI {
		t.Fatal("RouteConversation closed its own OpenUI workbench")
	}

	// Idempotent SyncResources when not dirty is a no-op.
	prevMain := runOnMainCalls
	r.SyncResources()
	if runOnMainCalls != prevMain {
		t.Fatal("clean SyncResources dispatched RunOnMain unnecessarily")
	}
	if len(noted) != 6 {
		t.Fatalf("noted routes = %v, want 6 entries", noted)
	}
}

func TestNilRouterToleratesCalls(t *testing.T) {
	var r *Router
	if r.Route() != RouteConversation || r.Current(Token{}) || r.Matches(Token{}) {
		t.Fatal("nil Router returned unexpected active state")
	}
	r.SyncResources()
	r.ApplyResources()
	_ = r.Capture()
	_ = r.Set(RouteSettings)
	_ = r.Navigate(RouteMarket)
}
