// Package workbench owns the single mutually exclusive workbench destination
// route, navigation epoch tokens, top-caption layout mode, and surface resource
// synchronization.
package workbench

import (
	"sync"
	"sync/atomic"
)

// Route is the single selection for mutually exclusive main destinations.
// File docks, terminal panels, and transient confirmation modals are orthogonal.
type Route uint8

const (
	RouteConversation Route = iota
	RouteComponents
	RouteImport
	RouteStartupDiagnostics
	RouteUpdatePreferences
	RouteSettings
	RouteMarket
	RoutePlugins
	RouteSchedule
	RouteAssistant
	RouteUsage
	RouteIM
	RouteRemote
	RouteBrowser
	RouteWebView
)

// IsConversation reports whether r is the primary conversation destination.
func (r Route) IsConversation() bool { return r == RouteConversation }

// IsMaintenance reports whether r is one of the maintenance/recovery destinations.
func (r Route) IsMaintenance() bool {
	return r == RouteComponents || r == RouteImport || r == RouteStartupDiagnostics || r == RouteUpdatePreferences
}

// IsSettings reports whether r is the Settings destination.
func (r Route) IsSettings() bool { return r == RouteSettings }

// IsMarket reports whether r is either the featured Marketplace or the
// installed Plugins manager destination.
func (r Route) IsMarket() bool { return r == RouteMarket || r == RoutePlugins }

// IsPlugins reports whether r is the installed Plugins manager destination.
func (r Route) IsPlugins() bool { return r == RoutePlugins }

// IsSchedule reports whether r is the Schedule destination.
func (r Route) IsSchedule() bool { return r == RouteSchedule }

// IsAssistant reports whether r is the Assistant destination.
func (r Route) IsAssistant() bool { return r == RouteAssistant }

// IsUsage reports whether r is the Usage destination.
func (r Route) IsUsage() bool { return r == RouteUsage }

// IsIM reports whether r is the IM destination.
func (r Route) IsIM() bool { return r == RouteIM }

// IsRemote reports whether r is the Remote workspace destination.
func (r Route) IsRemote() bool { return r == RouteRemote }

// IsBrowser reports whether r is the embedded browser preview destination.
func (r Route) IsBrowser() bool { return r == RouteBrowser }

// IsWebView reports whether r is the plugin/account WebView destination.
func (r Route) IsWebView() bool { return r == RouteWebView }

// IsShellOverlay reports whether r hosts a native shell child surface
// (WebView or embedded browser preview).
func (r Route) IsShellOverlay() bool { return r == RouteWebView || r == RouteBrowser }

// IsExclusive reports whether r replaces the primary conversation canvas.
func (r Route) IsExclusive() bool { return r != RouteConversation }

// IsNonAssistantExclusive reports whether r is an exclusive destination other
// than Assistant.
func (r Route) IsNonAssistantExclusive() bool {
	return r != RouteConversation && r != RouteAssistant
}

// RouteForPanel maps a sidebar panel identifier to its workbench Route.
func RouteForPanel(panel string) Route {
	switch panel {
	case "market":
		return RouteMarket
	case "plugins":
		return RoutePlugins
	case "schedule":
		return RouteSchedule
	case "assistant":
		return RouteAssistant
	default:
		return RouteConversation
	}
}

// TopCaptionMode describes how the outer frame reserves top caption chrome for
// a given platform, readiness state, and active Route.
type TopCaptionMode uint8

const (
	// TopCaptionNone reserves 0 DIP because the route paints its own full
	// native caption band (Workspace shell or Windows RouteWebView).
	TopCaptionNone TopCaptionMode = iota
	// TopCaptionWindowsStandaloneStrip reserves a borderless, gitBadge-free
	// transparent draggable strip for Windows standalone routes (RouteBrowser,
	// RouteIM, RouteRemote, RouteUsage, and offline maintenance).
	TopCaptionWindowsStandaloneStrip
	// TopCaptionNonWindowsLocked keeps the macOS/Linux titlebar strip with
	// actions for locked non-conversation routes.
	TopCaptionNonWindowsLocked
	// TopCaptionNonWindowsDragStrip keeps the macOS/Linux draggable caption
	// strip for conversation and settings routes.
	TopCaptionNonWindowsDragStrip
)

// TopCaptionModeForOS computes the outer top-caption mode for goos, Host
// readiness, and the active destination route.
func TopCaptionModeForOS(goos string, ready bool, route Route) TopCaptionMode {
	standalone := route == RouteUsage || route == RouteIM || route == RouteRemote || route == RouteBrowser
	if goos == "windows" {
		if route == RouteWebView {
			return TopCaptionNone
		}
		if standalone {
			return TopCaptionWindowsStandaloneStrip
		}
		if !ready && route.IsMaintenance() {
			return TopCaptionWindowsStandaloneStrip
		}
		return TopCaptionNone
	}
	if route != RouteConversation && route != RouteSettings {
		return TopCaptionNonWindowsLocked
	}
	return TopCaptionNonWindowsDragStrip
}

// Token pins a specific destination visit by route and monotonic epoch.
type Token struct {
	Route Route
	Epoch uint64
}

// HostDeps supplies host shell lifecycle callbacks to Router without coupling
// internal/app/workbench to mygo windowing or mainState internals.
type HostDeps struct {
	Quitting                     func() bool
	HasWindow                    func() bool
	RunOnMain                    func(fn func())
	UpdateWindow                 func()
	ClearEmbeddedSettingsSection func()
	DetachWebView                func(token Token) func()
	CancelImportCatalogScan      func()
	NoteRouteUse                 func(route Route)
	SetAssistantOpen             func(open bool)
	SuspendBrowser               func()
	StopInteractiveVisualReply   func()
	CloseOpenUIWorkbench         func()
}

// Router owns the active workbench destination, navigation epoch, and resource
// disposal synchronization.
//
// Lock ordering rule: mu is a strict leaf lock. Never hold mu while invoking
// HostDeps callbacks or disposing native surfaces.
type Router struct {
	deps HostDeps

	dirty atomic.Bool

	mu      sync.Mutex
	route   Route
	epoch   uint64
	applied uint64
}

// NewRouter constructs a workbench Router backed by HostDeps.
func NewRouter(deps HostDeps) *Router {
	return &Router{deps: deps}
}

// Route returns the active workbench destination.
func (r *Router) Route() Route {
	if r == nil {
		return RouteConversation
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.route
}

// Capture returns a Token identifying the current destination visit.
func (r *Router) Capture() Token {
	if r == nil {
		return Token{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return Token{Route: r.route, Epoch: r.epoch}
}

// Matches reports whether token still matches the router's active route and
// epoch without consulting HostDeps (safe to call while holding an outer lock).
func (r *Router) Matches(token Token) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.route == token.Route && r.epoch == token.Epoch
}

// Current reports whether the application is not quitting and token still
// identifies the active destination visit.
func (r *Router) Current(token Token) bool {
	if r == nil {
		return false
	}
	if r.deps.Quitting != nil && r.deps.Quitting() {
		return false
	}
	return r.Matches(token)
}

// Set commits a new destination and advances the navigation epoch without
// invoking HostDeps callbacks. Callers must follow up with SyncResources once
// any outer locks are released.
func (r *Router) Set(route Route) Token {
	if r == nil {
		return Token{Route: route}
	}
	r.mu.Lock()
	r.route = route
	r.epoch++
	token := Token{Route: r.route, Epoch: r.epoch}
	r.dirty.Store(true)
	r.mu.Unlock()
	return token
}

// SyncResources disposes surfaces retired by prior route transitions on the UI
// thread when a window is attached, or synchronously in headless environments.
func (r *Router) SyncResources() {
	if r == nil || !r.dirty.Load() {
		return
	}
	if r.deps.HasWindow != nil && r.deps.HasWindow() && r.deps.RunOnMain != nil {
		r.deps.RunOnMain(r.ApplyResources)
		return
	}
	r.ApplyResources()
}

// ApplyResources reconciles native surfaces, browser tabs, assistant visibility,
// and import scans with the current destination on the UI owner thread.
func (r *Router) ApplyResources() {
	if r == nil {
		return
	}
	r.mu.Lock()
	route, epoch := r.route, r.epoch
	changed := epoch != r.applied
	r.applied = epoch
	r.dirty.Store(false)
	r.mu.Unlock()

	token := Token{Route: route, Epoch: epoch}
	if route != RouteWebView && r.deps.DetachWebView != nil {
		if closeRetired := r.deps.DetachWebView(token); closeRetired != nil {
			closeRetired()
		}
	}
	if changed && r.Current(token) {
		if route != RouteImport && r.deps.CancelImportCatalogScan != nil {
			r.deps.CancelImportCatalogScan()
		}
		if r.deps.NoteRouteUse != nil {
			r.deps.NoteRouteUse(route)
		}
		if r.deps.SetAssistantOpen != nil {
			r.deps.SetAssistantOpen(route == RouteAssistant)
		}
		if route != RouteBrowser && r.deps.SuspendBrowser != nil {
			r.deps.SuspendBrowser()
		}
		if route != RouteConversation {
			if r.deps.StopInteractiveVisualReply != nil {
				r.deps.StopInteractiveVisualReply()
			}
			if r.deps.CloseOpenUIWorkbench != nil {
				r.deps.CloseOpenUIWorkbench()
			}
		}
	}
}

// Navigate switches the active destination, clears embedded settings sections
// when leaving Settings, synchronizes retired surfaces, and triggers a window
// update.
func (r *Router) Navigate(route Route) Token {
	if r == nil {
		return Token{Route: route}
	}
	token := r.Set(route)
	if route != RouteSettings && r.deps.ClearEmbeddedSettingsSection != nil {
		r.deps.ClearEmbeddedSettingsSection()
	}
	r.SyncResources()
	if r.deps.UpdateWindow != nil {
		r.deps.UpdateWindow()
	}
	return token
}
