package main

import (
	"context"
	"net"
	"net/url"
	"testing"
	"time"

	"whaleisle/internal/app/dirpicker"
	"whaleisle/internal/desktop/deeplink"
	"whaleisle/internal/desktop/platformview"
	"whaleisle/internal/desktop/previewprocess"
	desktopwebview "whaleisle/internal/desktop/webview"
	"whaleisle/internal/harness"
	browserpreviewui "whaleisle/internal/ui/browserpreview"
)

func TestMainRoutePluginEntryReplacesExclusivePageAndPreservesDrafts(t *testing.T) {
	for _, prior := range []mainRoute{routeMarket, routeSchedule, routeSettings, routeAssistant} {
		s := &mainState{draft: "unsent", fileEditDraft: "unsaved file", filesPaneOpen: true, rightPaneTab: "files"}
		s.navigateMainRoute(prior)
		s.openMainWebViewPlugin("http://127.0.0.1:8080", "dsh-example")
		if !s.currentRoute().IsWebView() || s.assistantService().Open() {
			t.Fatalf("route %d still masks the explicit plugin page: route=%d", prior, s.currentRoute())
		}
		if s.draft != "unsent" || s.fileEditDraft != "unsaved file" || !s.filesPaneOpen || s.rightPaneTab != "files" {
			t.Fatal("navigation discarded conversation or dock state")
		}
		if s.webviewHost != nil {
			t.Fatal("a route selection without a native parent allocated a WebView")
		}
	}
}

func TestMainRouteTokenRejectsLateAndReopenedDestination(t *testing.T) {
	s := &mainState{}
	s.navigateMainRoute(routeWebView)
	ticket := s.captureMainRoute()
	if !s.mainRouteCurrent(ticket) {
		t.Fatal("current route rejected")
	}
	s.navigateMainRoute(routeSettings)
	s.navigateMainRoute(routeWebView)
	if s.mainRouteCurrent(ticket) {
		t.Fatal("a late platform or WebView creation can hijack a reopened destination")
	}
}

func routeTestGateway(t *testing.T) (*platformview.Gateway, string) {
	t.Helper()
	gateway, err := platformview.New(platformview.Session{Origin: "https://platform.invalid", Token: "fixture"}, platformview.ClientMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.Close)
	entry, err := gateway.Entry("usage")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(entry)
	if err != nil {
		t.Fatal(err)
	}
	return gateway, u.Host
}

func TestMainRouteExitRevokesAccountLeaseOnce(t *testing.T) {
	gateway, address := routeTestGateway(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancels := 0
	lease := &accountPlatformLease{cancel: func() { cancels++; cancel() }, gateway: gateway}
	s := &mainState{}
	s.navigateMainRoute(routeWebView)
	s.accountReturn.platform = lease
	connection, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = connection.Close()
	s.navigateMainRoute(routeSettings)
	s.syncMainRouteResources()
	closeAccountPlatformLease(lease)
	if ctx.Err() == nil || cancels != 1 || s.accountReturn.platform != nil || s.webviewHost != nil {
		t.Fatalf("account lease survived navigation or closed twice: cancels=%d", cancels)
	}
	connection, err = net.DialTimeout("tcp", address, time.Second)
	if err == nil {
		_ = connection.Close()
		t.Fatal("account transport still accepts connections after route exit")
	}
}

func TestMainRouteCancelledAccountLeaseRejectsLateGateway(t *testing.T) {
	lease := &accountPlatformLease{cancel: func() {}}
	closeAccountPlatformLease(lease)
	gateway, address := routeTestGateway(t)
	if lease.attachGateway(gateway) {
		t.Fatal("cancelled platform operation accepted a late gateway")
	}
	// Close stops the listener; the kernel is allowed to accept an in-flight
	// dial for a moment afterwards, so the guarantee under test is "stops
	// accepting", not "refuses the next syscall". The window stays bounded so a
	// gateway that is never released still fails this test.
	deadline := time.Now().Add(2 * time.Second)
	for {
		connection, err := net.DialTimeout("tcp", address, 200*time.Millisecond)
		if err != nil {
			return
		}
		_ = connection.Close()
		if time.Now().After(deadline) {
			t.Fatalf("late gateway still accepts connections %s after cancellation", 2*time.Second)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMainRouteTransientModalKeepsLeaseAndNavigationRetiresIt(t *testing.T) {
	s := &mainState{}
	s.navigateMainRoute(routeWebView)
	closed := false
	s.accountReturn.platform = &accountPlatformLease{cancel: func() { closed = true }}
	s.dirPickerController().SetState(dirpicker.State{Open: true})
	s.syncSettingsNativeSurfaces()
	if closed || !s.exclusiveSurfaceMask().transientModalMasked() {
		t.Fatal("transient modal was treated as navigation")
	}
	s.navigateMainRoute(routeConversation)
	if !closed {
		t.Fatal("actual navigation retained the modal's old account lease")
	}
}

func TestMainRouteOpenDeeplinkKeepsCurrentDestination(t *testing.T) {
	s := &mainState{}
	s.navigateMainRoute(routeSchedule)
	ticket := s.captureMainRoute()
	s.applyDeeplink(deeplink.Target{Action: deeplink.ActionOpen})
	if !s.mainRouteCurrent(ticket) || !s.currentRoute().IsSchedule() {
		t.Fatal("raise-only link changed the selected destination")
	}
	s.applyDeeplink(deeplink.Target{Action: deeplink.ActionMarket})
	if s.currentRoute() != routeMarket {
		t.Fatal("market link left an older destination selected")
	}
}

func TestMainRouteBootNotificationsDoNotStealNativePage(t *testing.T) {
	for _, route := range []mainRoute{routeConversation, routeSettings, routeImport, routeStartupDiagnostics} {
		s := &mainState{}
		s.navigateMainRoute(route)
		ticket := s.captureMainRoute()
		s.refreshBoot(harness.Status{State: harness.Starting})
		s.refreshBoot(harness.Status{State: harness.Ready})
		s.refreshBoot(harness.Status{State: harness.Failed})
		if !s.mainRouteCurrent(ticket) {
			t.Fatalf("Host status displaced route %v", route)
		}
	}
}

func TestMainRouteExitAndWindowReclaimCloseOpenUIWebViewAndBrowser(t *testing.T) {
	t.Cleanup(previewprocess.DefaultOpenUIWorkbench.Reset)

	for _, dest := range []mainRoute{routeMarket, routeSchedule} {
		t.Run("route-exit", func(t *testing.T) {
			previewprocess.DefaultOpenUIWorkbench.Reset()
			previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{InstanceID: "openui-route"})
			if previewprocess.DefaultOpenUIWorkbench.For("openui-route") == nil {
				t.Fatal("fixture OpenUI block not registered")
			}
			browser := browserpreviewui.NewController(nil)
			t.Cleanup(browser.Close)
			tab := &browserpreviewui.Tab{ID: 1, Host: &desktopwebview.Host{}, Draft: "https://example.com/route"}
			browser.Tabs, browser.Active = []*browserpreviewui.Tab{tab}, 0

			leaseClosed := false
			s := &mainState{
				browserController: browser,
				webviewHost:       &desktopwebview.Host{},
			}
			s.accountReturn.platform = &accountPlatformLease{cancel: func() { leaseClosed = true }}
			s.navigateMainRoute(dest)
			if previewprocess.DefaultOpenUIWorkbench.For("openui-route") != nil {
				t.Fatalf("navigating to route %v retained OpenUI workbench", dest)
			}
			if !leaseClosed || s.webviewHost != nil || s.accountReturn.platform != nil {
				t.Fatalf("navigating to route %v retained WebView host or account lease", dest)
			}
			if tab.Host != nil {
				t.Fatalf("navigating to route %v did not suspend browser controller", dest)
			}
		})
	}

	t.Run("window-hide-or-minimize", func(t *testing.T) {
		previewprocess.DefaultOpenUIWorkbench.Reset()
		previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{InstanceID: "openui-hide"})
		if previewprocess.DefaultOpenUIWorkbench.For("openui-hide") == nil {
			t.Fatal("fixture OpenUI block not registered")
		}
		browser := browserpreviewui.NewController(nil)
		t.Cleanup(browser.Close)
		tab := &browserpreviewui.Tab{ID: 1, Host: &desktopwebview.Host{}, Draft: "https://example.com/hide"}
		browser.Tabs, browser.Active = []*browserpreviewui.Tab{tab}, 0

		leaseClosed := false
		s := &mainState{
			browserController: browser,
			webviewHost:       &desktopwebview.Host{},
		}
		s.accountReturn.platform = &accountPlatformLease{cancel: func() { leaseClosed = true }}
		s.reclaimTransientWebSurfaces()
		if previewprocess.DefaultOpenUIWorkbench.For("openui-hide") != nil {
			t.Fatal("reclaimTransientWebSurfaces retained OpenUI workbench")
		}
		if !leaseClosed || s.webviewHost != nil || s.accountReturn.platform != nil {
			t.Fatal("reclaimTransientWebSurfaces retained WebView host or account lease")
		}
		if tab.Host != nil {
			t.Fatal("reclaimTransientWebSurfaces did not suspend browser controller")
		}
	})
}
