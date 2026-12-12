package browserpreview

import (
	desktop "whaleisle/internal/desktop/webview"
	"whaleisle/internal/ui/chrome"
)

// SetNavigationPolicy supplies product-owned exclusions for this Browser only,
// shared by address navigation, redirects, restores and native popup requests.
func (b *Controller) SetNavigationPolicy(allow func(string) bool) { b.allowNavigation = allow }

func (b *Controller) allowsBrowserNavigation(raw string) bool {
	return b.allowNavigation == nil || b.allowNavigation(raw)
}

func (b *Controller) createBrowserHost(tab *Tab, raw string) (*desktop.Host, error) {
	return b.createHost(desktop.HostOptions{
		Parent: b.parent, URL: raw, Title: "Browser",
		BrowserProfile: true, BrowserPartition: tab.workspace.key,
		TopInset: chrome.TitleBarHeight + BrowserChromeHeight, Untrusted: true,
		AllowNavigation: b.allowsBrowserNavigation,
		OnChange:        b.update, OnFocus: b.focus, OnFocusExit: b.handleHostFocusExit, OnFailure: b.pageFailure(tab),
		OnBrowserWindow: func(host *desktop.Host, raw string) {
			// Queue UI mutation after the engine rejects its window request.
			// Ownership must still match when the queued request is handled.
			if b.parent != nil && !b.parent.IsDestroyed() {
				b.parent.Update(func() {
					if !b.parent.IsDestroyed() && host.Alive() {
						b.openOwnedPopup(tab, host, raw)
					}
				})
			}
		},
	})
}

func (b *Controller) openOwnedPopup(tab *Tab, host *desktop.Host, raw string) {
	b.reclaimMu.Lock()
	current := !b.closed && !b.hidden && tab != nil && host != nil && host == tab.Host
	b.reclaimMu.Unlock()
	if !current || b.current() != tab || tab.workspace.key == "" {
		return
	}
	owner, err := b.browserWorkspace()
	if err != nil || tab.workspace.needsNewTab(owner) || !desktop.BrowserURLAllowed(raw, "") || !b.allowsBrowserNavigation(raw) {
		return
	}
	// This is an independent native Browser tab. Never replace the source,
	// borrow its native webview, or transfer a renderer-provided owner.
	b.NewTab(raw)
}
