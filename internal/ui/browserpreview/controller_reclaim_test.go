package browserpreview

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/desktop/htmldocument"
	"whaleisle/internal/errcopy"

	desktop "whaleisle/internal/desktop/webview"
)

func TestControllerHideReclaimsHostImmediatelyAndResumesOnSelect(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)

	var closes atomic.Int32
	var resumedURL string
	var resumedPartition string
	b.closeHostFn = func(h *desktop.Host) error {
		closes.Add(1)
		return nil
	}
	b.newHostFn = func(opts desktop.HostOptions) (*desktop.Host, error) {
		resumedURL = opts.URL
		resumedPartition = opts.BrowserPartition
		return &desktop.Host{}, nil
	}

	firstHost := &desktop.Host{}
	secondHost := &desktop.Host{}
	first := &Tab{
		ID:          1,
		workspace:   browserWorkspace{key: "ws-alpha"},
		Draft:       "https://example.com/docs",
		resumeTitle: "Example Docs",
		Host:        firstHost,
	}
	second := &Tab{
		ID:        2,
		workspace: browserWorkspace{key: "ws-alpha"},
		Draft:     "https://example.com/other",
		Host:      secondHost,
	}
	b.Tabs = []*Tab{first, second}
	b.Active = 0

	// Switching to tab 1 immediately closes background tab 0 while keeping active tab 1 live.
	b.Select(1)
	if hostNow, reclaimedNow := b.tabHostSnapshot(first); hostNow != nil || !reclaimedNow {
		t.Fatalf("Select(1) did not reclaim background host immediately: host=%v reclaimed=%v", hostNow, reclaimedNow)
	}
	if got := closes.Load(); got != 1 {
		t.Fatalf("expected 1 immediate close call, got %d", got)
	}
	if host1, rec1 := b.tabHostSnapshot(second); host1 != secondHost || rec1 {
		t.Fatalf("active tab was unexpectedly reclaimed: host=%v reclaimed=%v", host1, rec1)
	}
	if first.resumeURL != "https://example.com/docs" || first.Draft != "https://example.com/docs" {
		t.Fatalf("resume state lost after reclaim: resumeURL=%q Draft=%q", first.resumeURL, first.Draft)
	}
	if title := browserTabDisplayTitle(first, false); title != "Example Docs" {
		t.Fatalf("tab title after reclaim = %q, want %q", title, "Example Docs")
	}

	// Re-selecting reclaimed tab recreates Host on demand with original URL and partition,
	// and immediately closes the outgoing tab 1 host.
	b.Select(0)
	recreatedHost, recAfter := b.tabHostSnapshot(first)
	if recreatedHost == nil || recreatedHost == firstHost || recAfter {
		t.Fatalf("reclaimed tab did not recreate Host cleanly: host=%p reclaimed=%v", recreatedHost, recAfter)
	}
	if resumedURL != "https://example.com/docs" || resumedPartition != "ws-alpha" {
		t.Fatalf("unexpected resume opts: url=%q partition=%q", resumedURL, resumedPartition)
	}
	if first.resumeURL != "" {
		t.Fatalf("resumeURL not cleared after recreate: %q", first.resumeURL)
	}
	if host1, rec1 := b.tabHostSnapshot(second); host1 != nil || !rec1 || closes.Load() != 2 {
		t.Fatalf("outgoing tab 1 was not reclaimed immediately on Select(0): host=%v rec=%v closes=%d", host1, rec1, closes.Load())
	}

	// Hide entire controller immediately closes even the active tab without waiting on a timer.
	b.Hide()
	if h0, rec0 := b.tabHostSnapshot(first); h0 != nil || !rec0 {
		t.Fatalf("Hide did not reclaim active tab immediately: host=%v reclaimed=%v", h0, rec0)
	}
	if got := closes.Load(); got != 3 {
		t.Fatalf("expected 3 total closes after Hide, got %d", got)
	}
}

func TestControllerCloseMiniPlayerImmediatelyReclaimsHostAndNoDoubleClose(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)

	var closes atomic.Int32
	b.closeHostFn = func(h *desktop.Host) error {
		closes.Add(1)
		return nil
	}

	miniHost := &desktop.Host{}
	otherHost := &desktop.Host{}
	first := &Tab{ID: 1, Draft: "https://example.com/video", resumeTitle: "Video", Host: miniHost}
	second := &Tab{ID: 2, Draft: "https://example.com/chat", Host: otherHost}
	b.Tabs = []*Tab{first, second}
	b.Active = 1
	b.mini = &browserMiniPlayer{tab: first, host: miniHost}
	b.setMiniTab(first)

	// Hide closes non-mini tab immediately while leaving active mini-player live.
	b.Hide()
	if h, r := b.tabHostSnapshot(first); h != miniHost || r {
		t.Fatalf("mini-player tab was reclaimed on Hide: host=%v reclaimed=%v", h, r)
	}
	if h, r := b.tabHostSnapshot(second); h != nil || !r || closes.Load() != 1 {
		t.Fatalf("non-mini tab was not reclaimed immediately on Hide: host=%v reclaimed=%v closes=%d", h, r, closes.Load())
	}

	// Closing mini-player destroys its host immediately and preserves resume metadata.
	b.CloseMiniPlayer()
	if h, r := b.tabHostSnapshot(first); h != nil || !r {
		t.Fatalf("tab did not reclaim immediately on CloseMiniPlayer: host=%v reclaimed=%v", h, r)
	}
	if closes.Load() != 2 {
		t.Fatalf("expected 2 closes after CloseMiniPlayer, got %d", closes.Load())
	}
	if first.resumeURL != "https://example.com/video" || first.resumeTitle != "Video" {
		t.Fatalf("mini-player resume metadata lost: url=%q title=%q", first.resumeURL, first.resumeTitle)
	}

	// CloseTab and Close do not double-close already-reclaimed hosts.
	b.CloseTab(1)
	b.Close()
	if closes.Load() != 2 {
		t.Fatalf("expected no double-close on CloseTab/Close, got %d", closes.Load())
	}
}

func TestControllerResumeFailureClearsReclaimedAndRestoredTabStaysLazy(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)

	var attempts atomic.Int32
	b.newHostFn = func(opts desktop.HostOptions) (*desktop.Host, error) {
		attempts.Add(1)
		return nil, errors.New("webview unavailable")
	}

	failed := &Tab{ID: 1, Draft: "https://example.com/a", resumeURL: "https://example.com/a", reclaimed: true}
	diskRestored := &Tab{ID: 2, Draft: "https://example.com/b", resumeURL: "https://example.com/b", reclaimed: false}
	b.Tabs = []*Tab{failed, diskRestored}
	b.Active = 1

	// Restored-from-disk tab (reclaimed == false) must stay lazy on Select.
	b.Select(1)
	if attempts.Load() != 0 {
		t.Fatalf("disk-restored tab triggered unexpected auto-navigation attempts=%d", attempts.Load())
	}

	// Reclaimed tab attempts recreation once and records Error instead of looping.
	b.Select(0)
	b.Select(0)
	if attempts.Load() != 1 {
		t.Fatalf("expected single recreate attempt on failure, got %d", attempts.Load())
	}
	if strings.Contains(failed.Error, "webview unavailable") || failed.Error != errcopy.Sentence(errors.New("webview unavailable")) || failed.reclaimed {
		t.Fatalf("unexpected failed state: Error=%q reclaimed=%v", failed.Error, failed.reclaimed)
	}
	if failed.resumeURL != "https://example.com/a" {
		t.Fatalf("expected resumeURL preserved for manual refresh retry, got %q", failed.resumeURL)
	}
}

func TestControllerSuspendImmediatelyReleasesHostsAndRetainsTabs(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	closes := 0
	b.closeHostFn = func(*desktop.Host) error { closes++; return nil }
	var resumed desktop.HostOptions
	b.newHostFn = func(opts desktop.HostOptions) (*desktop.Host, error) {
		resumed = opts
		return &desktop.Host{}, nil
	}
	firstHost, secondHost := &desktop.Host{}, &desktop.Host{}
	first := &Tab{ID: 1, Host: firstHost, Draft: "https://example.com/a", resumeTitle: "Page A", workspace: browserWorkspace{key: "workspace-a"}}
	second := &Tab{ID: 2, Host: secondHost, Draft: "https://example.com/b"}
	b.Tabs, b.Active = []*Tab{first, second}, 0
	b.Suspend()
	if closes != 2 || len(b.Tabs) != 2 || first.Host != nil || second.Host != nil || !first.reclaimed || !second.reclaimed {
		t.Fatalf("route exit retained native hosts or discarded tabs: closes=%d tabs=%d", closes, len(b.Tabs))
	}
	if first.Draft != "https://example.com/a" || first.resumeURL != "https://example.com/a" || first.resumeTitle != "Page A" || second.Draft != "https://example.com/b" {
		t.Fatal("route exit discarded tab drafts or resume metadata")
	}
	b.Select(0)
	if first.Host == nil || resumed.URL != "https://example.com/a" || resumed.BrowserPartition != "workspace-a" {
		t.Fatal("explicit return failed to recreate the selected tab")
	}
}

func TestControllerSuspendClosesDetachedMiniPlayerImmediately(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	closes := 0
	b.closeHostFn = func(*desktop.Host) error { closes++; return nil }
	var resumed desktop.HostOptions
	b.newHostFn = func(opts desktop.HostOptions) (*desktop.Host, error) {
		resumed = opts
		return &desktop.Host{}, nil
	}
	host := &desktop.Host{}
	tab := &Tab{ID: 1, Host: host, Draft: "https://example.com/video", resumeTitle: "Demo Video", workspace: browserWorkspace{key: "workspace-v"}}
	b.Tabs, b.Active = []*Tab{tab}, 0
	b.mini = &browserMiniPlayer{tab: tab, host: host}
	b.setMiniTab(tab)

	b.Suspend()

	if b.mini != nil || b.miniTab != nil {
		t.Fatal("Suspend left detached mini-player state active")
	}
	if tab.Host != nil || !tab.reclaimed || closes != 1 {
		t.Fatalf("Suspend did not close detached mini-player host immediately: host=%v reclaimed=%v closes=%d", tab.Host, tab.reclaimed, closes)
	}
	if tab.resumeURL != "https://example.com/video" || tab.resumeTitle != "Demo Video" {
		t.Fatalf("Suspend lost mini-player resume metadata: url=%q title=%q", tab.resumeURL, tab.resumeTitle)
	}
	b.Select(0)
	if tab.Host == nil || resumed.URL != "https://example.com/video" || resumed.BrowserPartition != "workspace-v" {
		t.Fatal("re-selecting former mini-player tab failed to recreate host on demand")
	}
}

func TestControllerSuspendClosesFloatingDocumentAndPictureInPictureImmediately(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	var closes atomic.Int32
	b.closeHostFn = func(*desktop.Host) error {
		closes.Add(1)
		return nil
	}

	normalHost := &desktop.Host{}
	miniHost := &desktop.Host{}
	normalTab := &Tab{ID: 1, Host: normalHost, Draft: "https://example.com/docs", resumeTitle: "Docs"}
	miniTab := &Tab{ID: 2, Host: miniHost, Draft: "https://example.com/video", resumeTitle: "Video"}
	b.Tabs, b.Active = []*Tab{normalTab, miniTab}, 0
	b.mini = &browserMiniPlayer{tab: miniTab, host: miniHost}
	b.setMiniTab(miniTab)

	floating := &floatingDocumentWindow{tab: normalTab, done: make(chan struct{})}
	b.floatingDocument = floating

	pipCtx, pipCancel := context.WithCancel(context.Background())
	b.pip = &browserPictureInPicture{tab: normalTab, host: normalHost, cancel: pipCancel}

	b.Suspend()

	if b.mini != nil || b.miniTab != nil {
		t.Fatal("Suspend left mini-player active")
	}
	if b.floatingDocument != nil || !floating.closed {
		t.Fatal("Suspend left floating document window open")
	}
	select {
	case <-floating.done:
	default:
		t.Fatal("Suspend did not cancel floating document watcher")
	}
	if b.pip != nil || pipCtx.Err() == nil {
		t.Fatal("Suspend left picture-in-picture active")
	}
	if normalTab.Host != nil || !normalTab.reclaimed || miniTab.Host != nil || !miniTab.reclaimed {
		t.Fatal("Suspend did not reclaim all tab hosts")
	}
	if closes.Load() != 2 {
		t.Fatalf("expected 2 tab host closes, got %d", closes.Load())
	}
	if normalTab.resumeURL != "https://example.com/docs" || normalTab.resumeTitle != "Docs" ||
		miniTab.resumeURL != "https://example.com/video" || miniTab.resumeTitle != "Video" {
		t.Fatalf("Suspend lost tab recovery metadata: normal=(%q,%q) mini=(%q,%q)",
			normalTab.resumeURL, normalTab.resumeTitle, miniTab.resumeURL, miniTab.resumeTitle)
	}
}

func TestControllerHideClosesFloatingDocumentImmediatelyWhileSelectRetainsIt(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "snapshot.html"), []byte("<!doctype html><p>Floating</p>"), 0600); err != nil {
		t.Fatal(err)
	}
	var current atomic.Bool
	current.Store(true)
	doc, err := htmldocument.OpenWorkspace(root, "snapshot.html", current.Load)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()

	b := NewController(nil)
	t.Cleanup(b.Close)

	closedHosts := map[*desktop.Host]int{}
	b.closeHostFn = func(h *desktop.Host) error {
		closedHosts[h]++
		return nil
	}

	docHost := &desktop.Host{}
	otherHost := &desktop.Host{}
	miniHost := &desktop.Host{}
	floatingHost := &desktop.Host{}

	docTab := &Tab{ID: 1, HTML: doc, Draft: "snapshot.html", Host: docHost}
	otherTab := &Tab{ID: 2, Draft: "https://example.com/other", Host: otherHost}
	miniTab := &Tab{ID: 3, Draft: "https://example.com/video", Host: miniHost}
	b.Tabs, b.Active = []*Tab{docTab, otherTab, miniTab}, 0
	b.mini = &browserMiniPlayer{tab: miniTab, host: miniHost}
	b.setMiniTab(miniTab)

	floating := &floatingDocumentWindow{
		tab:  docTab,
		html: doc,
		host: floatingHost,
		done: make(chan struct{}),
	}
	b.floatingDocument = floating

	// Switching tabs inside the browser panel must keep the floating document open.
	b.Select(1)
	if b.floatingDocument != floating || floating.closed {
		t.Fatal("Select unexpectedly closed floatingDocument")
	}
	if closedHosts[floatingHost] != 0 {
		t.Fatalf("Select unexpectedly closed floatingDocument host (%d times)", closedHosts[floatingHost])
	}
	if closedHosts[docHost] != 1 {
		t.Fatalf("Select did not reclaim outgoing tab host immediately: closes=%d", closedHosts[docHost])
	}
	if !doc.Valid() {
		t.Fatal("Select invalidated source document lease")
	}

	// Hiding the browser panel must immediately close the floating document and its host,
	// while keeping the source document lease valid and preserving the detached mini-player.
	b.Hide()
	if b.floatingDocument != nil || !floating.closed {
		t.Fatal("Hide did not close floatingDocument immediately")
	}
	select {
	case <-floating.done:
	default:
		t.Fatal("Hide did not cancel floatingDocument watcher")
	}
	if closedHosts[floatingHost] != 1 {
		t.Fatalf("Hide did not close floatingDocument host exactly once: got %d", closedHosts[floatingHost])
	}
	if closedHosts[otherHost] != 1 {
		t.Fatalf("Hide did not reclaim active tab host: got %d", closedHosts[otherHost])
	}
	if !doc.Valid() {
		t.Fatal("Hide destroyed source document lease")
	}
	if b.mini == nil || miniTab.Host != miniHost || closedHosts[miniHost] != 0 {
		t.Fatalf("Hide unexpectedly reclaimed mini-player: mini=%v host=%v closes=%d", b.mini, miniTab.Host, closedHosts[miniHost])
	}
}
