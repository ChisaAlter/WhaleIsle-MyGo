package webview

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"whaleisle/internal/desktop/pluginslots"
	"whaleisle/internal/product"
	"whaleisle/internal/shortcutprefs"
	"whaleisle/internal/ui/i18n"
)

// HostOptions configure a borderless WebView2 child window.
type HostOptions struct {
	DisplayURL       string
	TransientProfile bool
	PreloadScript    string
	AllowNavigation  func(string) bool
	// OnExternalWindow is an opt-in popup handoff; it never creates a child WebView.
	OnExternalWindow func(string)
	// The isolated Browser may ask its native tab owner for a new page. It does
	// not create an engine popup, transfer an opener, or navigate the source.
	OnBrowserWindow     func(*Host, string)
	ShortcutPreferences *shortcutprefs.Store
	// Exact product shortcut owner; the caller must recheck current before Close.
	OnShortcutCloseWindow func(owner *mygo.Window, current func() bool)
	// BrowserProfile selects the persistent Browser-only login/storage area.
	// It cannot be combined with an authenticated Host session or local preview.
	BrowserProfile bool
	// BrowserPartition is a stable opaque Host/workspace digest, never a path.
	BrowserPartition string
	// LocalPDFURL is a single read-only local PDF capability. It uses the
	// dedicated isolated WebView profile and exact-resource deny-by-default policy.
	LocalPDFViewerURL string
	LocalPDFURL       string
	// LocalHTMLURL is one sandboxed local HTML capability. It is mutually
	// exclusive with PDF and Host sessions and uses a private preview profile.
	LocalHTMLURL string
	// LocalMediaURL is a fixed player plus exactly one derived media route.
	LocalMediaURL string
	// OnClosed releases the local document lease, including creation failures.
	OnClosed func()
	// OnFailure owns product recovery UI. This is an actual engine failure,
	// not a claim that a blocked native main loop can report its own hang.
	OnFailure func(PageFailure)

	// SessionOrigin/SessionCookie reuse one exact loopback Host session through a
	// temporary transport. This always disables all native bindings.
	SessionOrigin string
	SessionCookie string
	// Untrusted disables all native bindings and app events for browsing.
	Untrusted   bool
	OnChange    func()
	OnFocus     func()
	OnFocusExit func(mygo.FocusExitReason)
	// Parent is the main Content window the host stays above.
	Parent *mygo.Window
	// URL is loaded on create (http/https only).
	URL string
	// Title shown in the OS window list (frameless chrome is hidden). An empty
	// title becomes the product's own name: an unnamed window in the Alt-Tab and
	// taskbar list is worse than a generic one.
	Title string
	// PinTitle keeps the window's title ours. A hosted page renames the window
	// from its <title> by default (mygo window.go, TitleChanged), and the page
	// this shell loads for a plugin or the Harness is the upstream product's page:
	// its title says Whale Isle, which is not this product's identity. The page's
	// own title still reaches the panel chrome through State().Title.
	PinTitle bool
	// TopInset DIPs reserved above the webview (main title bar + panel chrome).
	TopInset int
	// TrustedOrigins passed to PageOptions (defaults to the URL origin).
	TrustedOrigins []string
	// PermissionPolicy narrows what this page may use; nil keeps the engine
	// default, and a transient profile always denies everything.
	PermissionPolicy func(mygo.PermissionRequest) bool
}

// windowTitle is the caption a hosted page window carries. A page can no longer
// rename it (PinTitle), and a caller that names no page still gets a caption: an
// empty label in the taskbar and Alt-Tab list is worse than a generic one.
func windowTitle(title string) string {
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		return trimmed
	}
	return product.Name
}

// Host is a MyGo URL window (WebView2 on Windows) owned by the main window.
// Native ui.Content cannot embed a webview; this child covers the panel area.
type Host struct {
	devToolsMu           sync.Mutex
	devToolsOpen         bool
	devToolsShortcutPage *mygo.Page
	devToolsTracked      *mygo.Page
	// mediaSeat is opt-in for a trusted native paint-owned, clipped surface.
	// Its geometry must never be replaced by the ordinary whole-panel sync.
	mediaSeat             bool
	mediaPlacement        *mediaPlacement
	transient             bool
	browserProfile        bool
	initialHTML           string // fixed product-owned document; never renderer-supplied
	initialBaseURL        string // immutable identity base, separate from the display URL
	displayURL            string
	allowNavigation       func(string) bool
	viewport              *mygo.Rectangle
	localPDFViewerURL     string
	localPDFURL           string
	localHTMLURL          string
	localMediaURL         string
	onClosed              func()
	onShortcutCloseWindow func(*mygo.Window, func() bool)

	gateway          *pluginslots.Gateway
	mu               sync.Mutex
	parent           *mygo.Window
	win              *mygo.Window
	topInset         int
	url              string
	offResize        func()
	offMove          func()
	offParentShow    func()
	offParentHide    func()
	visibleRequested bool
	navigationEpoch  uint64
	capturePending   bool
	loading          bool
	stopped          bool
	err              string
	title            string
	changed          func()
	onFocusExit      func(mygo.FocusExitReason)
	pinTitle         bool
	failure          func(PageFailure)
	failureEpoch     uint64
}

// NewHost creates a hidden frameless child WebView2 window. Call
// SyncBounds then SetVisible(true) after the parent has a real size.
func NewHost(opts HostOptions) (*Host, error) {
	return newHost(opts, "")
}

// initialHTML is used only by the fixed private YouTube constructor. It is not
// an option exposed to the renderer or an arbitrary remote document transport.
func newHost(opts HostOptions, initialHTML string) (*Host, error) {
	localPreview := opts.LocalPDFViewerURL != "" || opts.LocalPDFURL != "" || opts.LocalHTMLURL != "" || opts.LocalMediaURL != ""
	if opts.BrowserPartition != "" && !opts.BrowserProfile {
		return nil, errors.New("Browser partition requires a dedicated Browser profile")
	}
	if opts.BrowserProfile {
		if len(opts.BrowserPartition) != 64 || strings.Trim(opts.BrowserPartition, "0123456789abcdef") != "" {
			return nil, errors.New("Browser requires a stable workspace partition")
		}
		if localPreview || opts.SessionOrigin != "" || opts.SessionCookie != "" {
			return nil, errors.New("Browser profile cannot use local previews or Host sessions")
		}
		opts.Untrusted = true
	}
	if opts.TransientProfile && (opts.BrowserProfile || localPreview || opts.SessionOrigin != "" || opts.SessionCookie != "") {
		return nil, errors.New("private account view cannot share another profile")
	}
	if opts.TransientProfile {
		opts.Untrusted = true
	}
	created := false
	if localPreview || opts.TransientProfile {
		// The lease is released exactly once, even if creation fails before a
		// Host exists or native destruction follows a load/process failure.
		callback := opts.OnClosed
		var closeOnce sync.Once
		opts.OnClosed = func() {
			closeOnce.Do(func() {
				if callback != nil {
					callback()
				}
			})
		}
		defer func() {
			if !created {
				opts.OnClosed()
			}
		}()
	}
	if opts.Parent == nil {
		return nil, errors.New("webview: parent window is required")
	}
	raw := strings.TrimSpace(opts.URL)
	if raw == "" {
		return nil, errors.New("webview: empty URL")
	}
	if err := validateHTTPURL(raw); err != nil {
		return nil, err
	}
	if opts.BrowserProfile && opts.AllowNavigation != nil && !opts.AllowNavigation(raw) {
		return nil, errors.New("Browser navigation outside this view is blocked")
	}
	if localPreview && (opts.SessionOrigin != "" || opts.SessionCookie != "") {
		return nil, errors.New("local document previews cannot use Host sessions or cookies")
	}
	if opts.LocalPDFViewerURL != "" {
		if runtime.GOOS != "windows" || opts.LocalPDFURL != "" || opts.LocalHTMLURL != "" || opts.LocalMediaURL != "" || strings.SplitN(raw, "#", 2)[0] != opts.LocalPDFViewerURL || !validLocalPDFViewerURL(opts.LocalPDFViewerURL) {
			return nil, errors.New("invalid PDF reader capability or unavailable WebView2 runtime")
		}
		opts.Untrusted = true
	}
	if opts.LocalMediaURL != "" {
		if runtime.GOOS != "windows" || opts.LocalPDFURL != "" || opts.LocalHTMLURL != "" || opts.LocalMediaURL != raw || !validLocalMediaURL(raw) {
			return nil, errors.New("invalid media capability or unavailable WebView2 runtime")
		}
		opts.Untrusted = true
	}
	if opts.LocalPDFURL != "" && opts.LocalHTMLURL != "" {
		return nil, errors.New("local PDF and HTML previews are mutually exclusive")
	}
	if opts.LocalHTMLURL != "" {
		if runtime.GOOS != "windows" {
			return nil, errors.New("HTML WebView preview is unavailable on this platform; use system open")
		}
		if opts.LocalHTMLURL != raw || !validLocalHTMLURL(raw) {
			return nil, errors.New("invalid local HTML view")
		}
		opts.Untrusted = true
	}
	if opts.LocalPDFURL != "" {
		if runtime.GOOS != "windows" {
			return nil, errors.New("PDF WebView preview is unavailable on this platform; use system open")
		}
		if opts.LocalPDFURL != strings.SplitN(raw, "#", 2)[0] || opts.SessionOrigin != "" {
			return nil, errors.New("invalid local PDF view")
		}
		opts.Untrusted = true
	}
	if opts.TopInset < 0 {
		opts.TopInset = 0
	}
	title := windowTitle(opts.Title)
	var gateway *pluginslots.Gateway
	pageURL := raw
	if opts.SessionOrigin != "" {
		var err error
		gateway, err = pluginslots.NewGateway(opts.SessionOrigin, opts.SessionCookie)
		if err != nil {
			return nil, err
		}
		pageURL, err = gateway.EntryURL(raw)
		if err != nil {
			gateway.Close()
			return nil, err
		}
		opts.Untrusted = true
		gateway.SetClientModulesChanged(opts.OnChange)
		if target, parseErr := url.Parse(raw); parseErr == nil {
			gateway.ConfigureDocumentViewer(target.Query().Get("desktopDocumentSession"), target.Query().Get("desktopDocumentPath"))
		}
		gateway.SetShortcutPreferences(opts.ShortcutPreferences)
	}
	trusted := append([]string(nil), opts.TrustedOrigins...)
	if !opts.Untrusted && len(trusted) == 0 {
		if o := urlOrigin(raw); o != "" {
			trusted = []string{o}
		}
	}

	h := &Host{pinTitle: opts.PinTitle, initialHTML: initialHTML, initialBaseURL: pageURL, transient: opts.TransientProfile, displayURL: opts.DisplayURL, allowNavigation: opts.AllowNavigation, localPDFViewerURL: opts.LocalPDFViewerURL, localPDFURL: opts.LocalPDFURL, localHTMLURL: opts.LocalHTMLURL, localMediaURL: opts.LocalMediaURL, onClosed: opts.OnClosed, gateway: gateway, parent: opts.Parent, topInset: opts.TopInset, url: raw, changed: opts.OnChange, onFocusExit: opts.OnFocusExit, loading: true}
	h.browserProfile = opts.BrowserProfile
	h.failure = opts.OnFailure
	h.onShortcutCloseWindow = opts.OnShortcutCloseWindow
	initialURL := pageURL
	if localPreview || opts.TransientProfile || opts.BrowserProfile || gateway != nil || opts.OnFailure != nil {
		// Register lifecycle and failure handlers before asynchronous load.
		initialURL = ""
	}
	child, createErr := createBrowserHostWindow(mygo.WindowOptions{
		Title:           title,
		URL:             initialURL,
		Parent:          opts.Parent,
		Frameless:       true,
		Hidden:          true,
		DisableMinimize: true,
		SkipTaskbar:     true,
		Width:           800,
		Height:          600,
		Page: mygo.PageOptions{
			TransientProfile:  opts.TransientProfile,
			BrowserProfile:    opts.BrowserProfile,
			PreloadScript:     opts.PreloadScript + gateway.ShortcutProviderScript(),
			BrowserPartition:  opts.BrowserPartition,
			LocalPDFViewerURL: opts.LocalPDFViewerURL,
			LocalPDFURL:       opts.LocalPDFURL,
			LocalHTMLURL:      opts.LocalHTMLURL,
			LocalMediaURL:     opts.LocalMediaURL,
			TrustedOrigins:    trusted,
			DisableBindings:   opts.Untrusted,
			DevTools:          mygo.DevToolsDisabled,
		},
	})
	if createErr != nil {
		gateway.Close()
		return nil, createErr
	}
	if child == nil || child.IsDestroyed() {
		gateway.Close()
		return nil, errors.New("webview: failed to create WebView2 window")
	}
	h.win = child
	// Explicit opt-in; ordinary Parent/Frameless windows retain their semantics.
	child.AttachBrowserSeat()
	h.installProductKeyboard()
	if !localPreview && (opts.BrowserProfile || opts.SessionOrigin != "") {
		child.Page().UseWebApplicationShortcuts(opts.Parent)
	}
	if opts.OnFocus != nil {
		child.OnFocus(opts.OnFocus)
	}
	pg := child.Page()
	h.installDevToolsShortcut(pg)
	h.installFocusExitHandler(pg)
	h.trackDevToolsPage(pg)
	pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if (opts.AllowNavigation != nil && !opts.AllowNavigation(e.URL)) || (gateway != nil && !gateway.AllowsBrowserURL(e.URL)) || (opts.Untrusted && validateHTTPURL(e.URL) != nil) {
			e.PreventDefault()
			h.setError("Navigation outside this view is blocked")
			return
		}
		h.disconnectClientModulesForNavigation(e.URL)
		if opts.BrowserProfile {
			h.mu.Lock()
			h.url = e.URL
			h.mu.Unlock()
		}
		h.beginLoad()
	})
	pg.OnDidNavigate(func(raw string) {
		if opts.BrowserProfile && validateHTTPURL(raw) != nil {
			return // Keep the requested address through an internal error document.
		}
		h.mu.Lock()
		h.navigationEpoch++
		h.url = h.logicalURL(raw)
		h.err = ""
		h.mu.Unlock()
		h.notify()
	})
	pg.OnDidFinishLoad(func() { h.mu.Lock(); h.loading = false; h.mu.Unlock(); h.notify() })
	pg.OnDidFailLoad(func(err *mygo.LoadError) {
		h.mu.Lock()
		stopped := h.stopped
		h.mu.Unlock()
		if !stopped {
			h.reportFailure("load", fmt.Sprintf("Page load failed (engine code %d)", err.Code))
			if localPreview {
				if opts.LocalHTMLURL != "" {
					h.setError("HTML preview failed; use system open")
				} else if opts.LocalMediaURL != "" {
					h.setError("Media preview failed; use system open")
				} else {
					h.setError("PDF preview failed; use system open")
				}
				_ = h.Close()
			} else if opts.TransientProfile {
				h.setError("Private account page failed to load")
				_ = h.Close()
			} else if opts.BrowserProfile {
				h.setError(err.Error())
				if !pg.BrowserToolsAvailable() {
					// Environment creation failed; allow a fresh Host on retry.
					_ = h.Close()
				}
			} else if gateway != nil {
				gateway.DisconnectClientModules()
				h.setError("Plugin Host page failed to load")
			} else {
				h.setError(err.Error())
			}
		}
	})
	pg.OnRenderProcessGone(h.handleRenderProcessGone)
	pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		h.mu.Lock()
		h.title = e.Title
		h.mu.Unlock()
		if h.pinTitle {
			// The page title names the page, not this product.
			e.PreventDefault()
		}
		h.notify()
	})
	if opts.Untrusted {
		pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			if opts.BrowserProfile {
				dispatchBrowserPopup(opts, h, req.URL)
				return nil
			}
			if opts.TransientProfile {
				if opts.OnExternalWindow != nil && !localPreview {
					opts.OnExternalWindow(req.URL)
				}
				return nil
			}
			if opts.OnExternalWindow != nil && !localPreview && (opts.AllowNavigation == nil || !opts.AllowNavigation(req.URL)) && (strings.HasPrefix(req.URL, "https://") || strings.HasPrefix(req.URL, "http://")) {
				opts.OnExternalWindow(req.URL)
				return nil
			}
			// Keep popups inside the same isolated page; never create a privileged child.
			if err := h.Navigate(req.URL); err != nil {
				h.setError(err.Error())
			}
			return nil
		})
	}
	pg.OnWillDownload(hostDownloadPolicy(opts))
	if opts.TransientProfile {
		pg.SetPermissionHandler(DenyAllPermissions)
		h.url = opts.DisplayURL
	} else if opts.PermissionPolicy != nil {
		// Keep the narrow, explicit policy of authenticated product surfaces.
		pg.SetPermissionHandler(opts.PermissionPolicy)
	}
	h.offMove = opts.Parent.OnMove(h.SyncBounds)
	h.offResize = opts.Parent.OnResize(func() {
		h.SyncBounds()
	})
	h.offParentShow = opts.Parent.OnShow(h.syncVisibility)
	h.offParentHide = opts.Parent.OnHide(h.syncVisibility)
	child.OnClose(h.handleChildClose)
	child.OnClosed(h.handleChildClosed)
	h.SyncBounds()
	if initialURL == "" {
		if initialHTML != "" {
			pg.LoadHTML(initialHTML, pageURL)
		} else if err := pg.LoadURL(pageURL); err != nil {
			_ = h.Close()
			return nil, err
		}
		if !h.Alive() {
			if opts.BrowserProfile {
				return nil, errors.New("webview: Browser profile failed to start")
			}
			return nil, errors.New("webview: local document preview failed to start")
		}
	}
	created = true
	return h, nil
}

// Navigate loads an http(s) URL in the host page.
func (h *Host) Navigate(raw string) error {
	if h == nil {
		return errors.New("webview: nil host")
	}
	raw = strings.TrimSpace(raw)
	if h.allowNavigation != nil && !h.allowNavigation(raw) {
		return errors.New("Account navigation outside this session is blocked")
	}
	if h.localPDFViewerURL != "" && strings.SplitN(raw, "#", 2)[0] != h.localPDFViewerURL {
		return errors.New("PDF reader navigation outside this document is blocked")
	}
	if h.localPDFURL != "" && strings.SplitN(raw, "#", 2)[0] != h.localPDFURL {
		return errors.New("PDF navigation outside this document is blocked")
	}
	if h.localHTMLURL != "" && strings.SplitN(raw, "#", 2)[0] != h.localHTMLURL {
		return errors.New("HTML navigation outside this document is blocked")
	}
	if h.localMediaURL != "" && strings.SplitN(raw, "#", 2)[0] != h.localMediaURL {
		return errors.New("Media navigation outside this file is blocked")
	}
	if err := validateHTTPURL(raw); err != nil {
		return err
	}
	h.mu.Lock()
	win := h.win
	h.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return errors.New("webview: host closed")
	}
	pg := win.Page()
	h.installDevToolsShortcut(pg)
	h.installFocusExitHandler(pg)
	h.trackDevToolsPage(pg)
	if pg == nil {
		return errors.New("webview: no page")
	}
	pageURL := raw
	if h.gateway != nil {
		var err error
		pageURL, err = h.gateway.EntryURL(h.logicalURL(raw))
		if err != nil {
			return err
		}
	}
	h.disconnectClientModulesForNavigation(raw)
	h.beginLoad()
	if h.browserProfile {
		h.mu.Lock()
		h.url = raw
		h.mu.Unlock()
	}
	if err := pg.LoadURL(pageURL); err != nil {
		if h.gateway != nil {
			err = errors.New("Plugin Host navigation failed")
		}
		h.setError(err.Error())
		if h.localPDFViewerURL != "" || h.localPDFURL != "" || h.localHTMLURL != "" || h.localMediaURL != "" {
			_ = h.Close()
		}
		return err
	}
	if (h.localPDFViewerURL != "" || h.localPDFURL != "" || h.localHTMLURL != "" || h.localMediaURL != "") && !h.Alive() {
		return errors.New("webview: local document preview closed")
	}
	h.mu.Lock()
	h.url = h.logicalURL(raw)
	h.mu.Unlock()
	h.notify()
	return nil
}

// URL returns the last navigated URL.
func (h *Host) URL() string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.url
}

// SetVisible shows or hides the child window.
func (h *Host) SetVisible(visible bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.visibleRequested = visible
	h.mu.Unlock()
	h.syncVisibility()
}

func (h *Host) syncVisibility() {
	h.mu.Lock()
	win, parent, visible := h.win, h.parent, h.visibleRequested
	h.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}
	visible = visible && parent != nil && !parent.IsDestroyed() && parent.IsVisible()
	if visible {
		h.SyncBounds()
		if !win.IsVisible() {
			win.ShowInactive()
		}
	} else {
		win.Hide()
	}
}

// SetBounds moves the child in screen DIPs.
func (h *Host) SetBounds(r mygo.Rectangle) {
	if h == nil {
		return
	}
	h.mu.Lock()
	win := h.win
	h.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}
	if r.Width < 1 {
		r.Width = 1
	}
	if r.Height < 1 {
		r.Height = 1
	}
	win.SetBounds(r)
}

// SyncBounds aligns the host to the parent content area below TopInset.
func (h *Host) SyncBounds() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.mediaSeat {
		h.mu.Unlock()
		return
	}
	parent := h.parent
	win := h.win
	inset := h.topInset
	var seat *mygo.Rectangle
	if h.viewport != nil {
		r := *h.viewport
		seat = &r
	}
	h.mu.Unlock()
	if parent == nil || parent.IsDestroyed() || win == nil || win.IsDestroyed() {
		return
	}
	cb := parent.ContentBounds()
	local := viewportBounds(mygo.Rectangle{Width: cb.Width, Height: cb.Height}, inset, seat)
	if !win.SetBrowserSeatBounds(local) {
		win.SetBounds(viewportBounds(cb, inset, seat))
	}
}

var destroyHostWindow = func(win *mygo.Window) {
	win.Destroy()
}

func (h *Host) handleRenderProcessGone(reason string) {
	if h.gateway != nil {
		h.gateway.DisconnectClientModules()
	}
	h.setError("Page process exited: " + reason)
	h.reportFailure("process", "Page process exited: "+reason)
	_ = h.Close()
}

func (h *Host) handleChildClose(e *mygo.CloseEvent) {
	if e != nil {
		e.PreventDefault()
	}
	_ = h.Close()
}

func (h *Host) handleChildClosed() {
	_ = h.Close()
}

// Close destroys the child window and unregisters resize sync.
func (h *Host) Close() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	off := h.offResize
	offMove := h.offMove
	h.offMove = nil
	offShow, offHide := h.offParentShow, h.offParentHide
	h.offParentShow, h.offParentHide = nil, nil
	win := h.win
	h.offResize = nil
	h.win = nil
	onClosed := h.onClosed
	h.onClosed = nil
	h.mu.Unlock()
	h.devToolsMu.Lock()
	tracked := h.devToolsTracked
	h.devToolsTracked = nil
	h.devToolsShortcutPage = nil
	h.devToolsMu.Unlock()
	if tracked != nil {
		unregisterDevToolsPage(tracked)
	}
	if win != nil && !win.IsDestroyed() {
		if pg := win.Page(); pg != nil && pg != tracked {
			unregisterDevToolsPage(pg)
		}
	}
	h.gateway.Close()
	if onClosed != nil {
		onClosed()
	}
	if offMove != nil {
		offMove()
	}
	if offShow != nil {
		offShow()
	}
	if offHide != nil {
		offHide()
	}
	if off != nil {
		off()
	}
	if win != nil && !win.IsDestroyed() {
		destroyHostWindow(win)
	}
	return nil
}

// Alive reports whether the host window still exists.
func (h *Host) Alive() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.win != nil && !h.win.IsDestroyed()
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Hostname() == "" || u.User != nil {
			return errors.New("webview: invalid host or URL credentials")
		}
		return nil
	default:
		return errors.New("webview: only http(s) URLs are allowed")
	}
}

// validLocalHTMLURL mirrors the framework's narrow capability shape before
// NewWindow, whose invalid-option contract is to panic. Never accept an origin,
// directory, query, escaped path, credentials or an arbitrary loopback URL.
func validLocalHTMLURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Opaque != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.String() != raw {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 || u.Host != "127.0.0.1:"+strconv.Itoa(port) {
		return false
	}
	parts := strings.Split(u.Path, "/")
	return len(parts) == 3 && parts[0] == "" && len(parts[1]) == 64 && strings.Trim(parts[1], "0123456789abcdefABCDEF") == "" && parts[2] == "document.html"
}

func validLocalMediaURL(raw string) bool {
	if !strings.HasSuffix(raw, "/player.html") {
		return false
	}
	return validLocalHTMLURL(strings.TrimSuffix(raw, "player.html") + "document.html")
}

func urlOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// State reads native navigation state, including link clicks and redirects.
type State struct {
	URL, Title, Error            string
	Loading, CanBack, CanForward bool
}

func (h *Host) State() State {
	if h == nil {
		return State{}
	}
	h.mu.Lock()
	s := State{URL: h.url, Title: h.title, Error: h.err, Loading: h.loading}
	w := h.win
	stopped := h.stopped
	h.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		p := w.Page()
		s.Loading = s.Loading || (!stopped && p.IsLoading())
		s.CanBack = p.CanGoBack()
		s.CanForward = p.CanGoForward()
		if u := p.URL(); u != "" && (!h.browserProfile || (!s.Loading && s.Error == "" && validateHTTPURL(u) == nil)) {
			s.URL = h.logicalURL(u)
		}
		if h.browserProfile && s.Error != "" {
			s.Loading = false
		}
	}
	return s
}
func (h *Host) notify() {
	if h.changed != nil {
		h.changed()
	}
}
func (h *Host) setError(err string) {
	h.mu.Lock()
	h.err = err
	if err != "" {
		h.loading = false
	}
	h.mu.Unlock()
	h.notify()
}
func (h *Host) pageAction(fn func(*mygo.Page)) {
	if h == nil {
		return
	}
	h.mu.Lock()
	w := h.win
	h.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		fn(w.Page())
		h.notify()
	}
}
func (h *Host) Back()    { h.pageAction(func(p *mygo.Page) { p.GoBack() }) }
func (h *Host) Forward() { h.pageAction(func(p *mygo.Page) { p.GoForward() }) }
func (h *Host) Reload() {
	h.beginLoad()
	h.pageAction(func(p *mygo.Page) {
		if h.initialHTML != "" {
			p.LoadHTML(h.initialHTML, h.initialBaseURL)
		} else {
			p.Reload()
		}
	})
}
func (h *Host) Stop() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.stopped = true
	h.loading = false
	h.err = ""
	h.mu.Unlock()
	h.pageAction(func(p *mygo.Page) { p.Stop() })
}

func (h *Host) beginLoad() {
	h.mu.Lock()
	h.navigationEpoch++
	h.loading = true
	h.stopped = false
	h.err = ""
	h.mu.Unlock()
	h.notify()
}

// MatchesSession prevents reusing a page after Host restart or credential change.
func (h *Host) MatchesSession(origin, cookie string) bool {
	if h == nil {
		return false
	}
	if h.transient {
		return false
	}
	if h.gateway == nil {
		return origin == ""
	}
	return h.gateway.Matches(origin, cookie)
}
func (h *Host) HasSession() bool { return h != nil && h.gateway != nil }
func (h *Host) logicalURL(raw string) string {
	if h.displayURL != "" {
		return h.displayURL
	}
	if h.gateway != nil {
		return h.gateway.LogicalURL(raw)
	}
	return raw
}

// IsHostURL requires an exact scheme, host and port, with no URL credentials.
func IsHostURL(raw, origin string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	return origin != "" && urlOrigin(raw) == strings.TrimRight(origin, "/")
}

// SetAccountLocale updates only the private account bridge, never general pages.
func (h *Host) SetAccountLocale(locale string) {
	if h == nil || !h.transient {
		return
	}
	value := "en_US"
	if i18n.Language(locale) == "zh" {
		value = "zh_CN"
	}
	h.pageAction(func(p *mygo.Page) {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		_, _ = p.EvalContext(ctx, "window.dispatchEvent(new CustomEvent('whale-platform-locale',{detail:'"+value+"'}))")
	})
}
