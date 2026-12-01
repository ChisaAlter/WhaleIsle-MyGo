package main

import (
	"github.com/egoist/mygo"
	"whaleisle/internal/app/workbench"
)

type (
	mainRoute      = workbench.Route
	mainRouteToken = workbench.Token
)

const (
	routeConversation       = workbench.RouteConversation
	routeComponents         = workbench.RouteComponents
	routeImport             = workbench.RouteImport
	routeStartupDiagnostics = workbench.RouteStartupDiagnostics
	routeUpdatePreferences  = workbench.RouteUpdatePreferences
	routeSettings           = workbench.RouteSettings
	routeMarket             = workbench.RouteMarket
	routePlugins            = workbench.RoutePlugins
	routeSchedule           = workbench.RouteSchedule
	routeAssistant          = workbench.RouteAssistant
	routeUsage              = workbench.RouteUsage
	routeIM                 = workbench.RouteIM
	routeRemote             = workbench.RouteRemote
	routeBrowser            = workbench.RouteBrowser
	routeWebView            = workbench.RouteWebView
)

func (s *mainState) workbenchRouter() *workbench.Router {
	if s == nil {
		return workbench.NewRouter(workbench.HostDeps{})
	}
	s.initCtrlMu.Lock()
	if s.workbenchCtl == nil {
		s.workbenchCtl = workbench.NewRouter(mainWorkbenchDeps{s: s}.hostDeps())
	}
	r := s.workbenchCtl
	s.initCtrlMu.Unlock()
	return r
}

func (s *mainState) currentRoute() mainRoute {
	if s == nil {
		return routeConversation
	}
	s.initCtrlMu.Lock()
	r := s.workbenchCtl
	s.initCtrlMu.Unlock()
	if r == nil {
		return routeConversation
	}
	return r.Route()
}

type mainWorkbenchDeps struct{ s *mainState }

func (d mainWorkbenchDeps) hostDeps() workbench.HostDeps {
	return workbench.HostDeps{
		Quitting: func() bool {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.quitting
		},
		HasWindow: func() bool {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.win != nil
		},
		RunOnMain: mygo.RunOnMain,
		UpdateWindow: func() {
			d.s.mu.Lock()
			win := d.s.win
			d.s.mu.Unlock()
			if win != nil {
				win.Update(func() {})
			}
		},
		ClearEmbeddedSettingsSection: func() {
			d.s.mu.Lock()
			if !d.s.currentRoute().IsSettings() {
				d.s.settingsEmbeddedSection = ""
			}
			d.s.mu.Unlock()
		},
		DetachWebView: func(_ workbench.Token) func() {
			d.s.mu.Lock()
			var retired retiredWebView
			if !d.s.currentRoute().IsWebView() {
				retired = d.s.detachWebViewLocked()
			}
			d.s.mu.Unlock()
			return retired.close
		},
		CancelImportCatalogScan: d.s.cancelImportCatalogScan,
		NoteRouteUse:            d.s.noteRouteUse,
		SetAssistantOpen: func(open bool) {
			d.s.assistantService().SetOpen(open)
		},
		SuspendBrowser: func() {
			d.s.mu.Lock()
			browser := d.s.browserController
			d.s.mu.Unlock()
			if browser != nil {
				browser.Suspend()
			}
		},
		RetireStaleInlineVisualPages: retireStaleInlineVisualPages,
	}
}

func (s *mainState) captureMainRoute() mainRouteToken {
	return s.workbenchRouter().Capture()
}

func (s *mainState) mainRouteCurrent(token mainRouteToken) bool {
	return s.workbenchRouter().Current(token)
}

func (s *mainState) mainRouteCurrentLocked(token mainRouteToken) bool {
	return !s.quitting && s.workbenchRouter().Matches(token)
}

// setMainRouteLocked commits navigation only. It performs no I/O or callbacks
// under the state lock; syncMainRouteResources releases the prior surface.
func (s *mainState) setMainRouteLocked(route mainRoute) {
	s.workbenchRouter().Set(route)
	if !route.IsSettings() {
		s.settingsEmbeddedSection = ""
	}
}

// syncMainRouteResources is also called after frame callbacks, so locked
// platform/startup transitions have the same disposal path as user navigation.
func (s *mainState) syncMainRouteResources() {
	if s == nil {
		return
	}
	s.initCtrlMu.Lock()
	r := s.workbenchCtl
	s.initCtrlMu.Unlock()
	if r == nil {
		return
	}
	r.SyncResources()
}

// applyMainRouteResources reconciles retired native surfaces on the UI owner
// thread.
func (s *mainState) applyMainRouteResources() {
	if s == nil {
		return
	}
	s.initCtrlMu.Lock()
	r := s.workbenchCtl
	s.initCtrlMu.Unlock()
	if r == nil {
		return
	}
	r.ApplyResources()
}

func (s *mainState) navigateMainRoute(route mainRoute) {
	s.workbenchRouter().Navigate(route)
}
