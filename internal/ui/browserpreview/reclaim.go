package browserpreview

import (
	"strings"

	desktop "whaleisle/internal/desktop/webview"
	"whaleisle/internal/ui/chrome"
)

func (b *Controller) createHost(opts desktop.HostOptions) (*desktop.Host, error) {
	if b.newHostFn != nil {
		return b.newHostFn(opts)
	}
	return desktop.NewHost(opts)
}

func (b *Controller) closeHost(h *desktop.Host) error {
	if h == nil {
		return nil
	}
	if b.closeHostFn != nil {
		return b.closeHostFn(h)
	}
	return h.Close()
}

func (b *Controller) setMiniTab(t *Tab) {
	b.reclaimMu.Lock()
	b.miniTab = t
	b.reclaimMu.Unlock()
}

func (b *Controller) markShown() {
	b.reclaimMu.Lock()
	b.hidden = false
	b.reclaimMu.Unlock()
}

func (b *Controller) captureTabResumeStateLocked(t *Tab) {
	if t == nil || t.Host == nil {
		return
	}
	st := t.Host.State()
	url := strings.TrimSpace(st.URL)
	if url == "" {
		url = strings.TrimSpace(t.Draft)
	}
	if url == "" {
		url = strings.TrimSpace(t.lastURL)
	}
	if url != "" {
		t.resumeURL = url
		t.Draft = url
		t.lastURL = url
	}
	if title := strings.TrimSpace(st.Title); title != "" {
		t.resumeTitle = title
	}
}

func (b *Controller) reclaimTabNow(t *Tab) {
	if b == nil || t == nil {
		return
	}
	b.reclaimMu.Lock()
	if t.Host == nil {
		b.reclaimMu.Unlock()
		return
	}
	host := t.Host
	b.captureTabResumeStateLocked(t)
	t.Host = nil
	t.reclaimed = true
	b.reclaimMu.Unlock()

	_ = b.closeHost(host)
}

func (b *Controller) resumeReclaimedTab(t *Tab) {
	if t == nil {
		return
	}
	b.reclaimMu.Lock()
	shouldResume := t.reclaimed && t.Host == nil && t.resumeURL != "" && t.source == nil && t.Document == nil && t.HTML == nil && t.Media == nil
	targetURL := t.resumeURL
	if shouldResume {
		t.reclaimed = false
	}
	b.reclaimMu.Unlock()
	if !shouldResume {
		return
	}

	h, err := b.createHost(desktop.HostOptions{
		Parent:           b.parent,
		URL:              targetURL,
		Title:            "Browser",
		BrowserProfile:   true,
		BrowserPartition: t.workspace.key,
		TopInset:         chrome.TitleBarHeight + BrowserChromeHeight,
		Untrusted:        true,
		OnChange:         b.update,
		OnFocus:          b.focus,
		OnFailure:        b.pageFailure(t),
	})
	if err != nil {
		t.fail("", err)
		b.update()
		return
	}
	b.reclaimMu.Lock()
	t.Host = h
	t.resumeURL = ""
	t.Error = ""
	t.ActionMessage = ""
	b.reclaimMu.Unlock()
	b.showHost(h)
	b.update()
}

func (b *Controller) tabHostSnapshot(t *Tab) (host *desktop.Host, reclaimed bool) {
	b.reclaimMu.Lock()
	if t != nil {
		host = t.Host
		reclaimed = t.reclaimed
	}
	b.reclaimMu.Unlock()
	return host, reclaimed
}

// Suspend leaves the browser route or workspace session. Tab/source descriptors
// and drafts remain, while all live hosts—including any detached mini-player—
// are closed immediately.
func (b *Controller) Suspend() {
	if b == nil {
		return
	}
	b.reclaimMu.Lock()
	b.hidden = true
	b.reclaimMu.Unlock()
	b.CloseMiniPlayer()
	b.Hide()
}
