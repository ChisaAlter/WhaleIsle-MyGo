package browserpreview

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"time"
	"whaleisle/internal/errcopy"

	desktop "whaleisle/internal/desktop/webview"
)

func waitReclaimCond(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestControllerHideReclaimsHostAfterTTLAndResumesOnSelect(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	b.hideTTL = 25 * time.Millisecond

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

	// Switching to tab 1 hides tab 0 synchronously without immediately destroying it.
	b.Select(1)
	hostNow, reclaimedNow := b.tabHostSnapshot(first)
	if hostNow != firstHost || reclaimedNow {
		t.Fatalf("Select(1) destroyed background host synchronously: host=%v reclaimed=%v", hostNow, reclaimedNow)
	}
	if got := closes.Load(); got != 0 {
		t.Fatalf("unexpected immediate close calls = %d", got)
	}

	// After TTL, hidden tab 0 is reclaimed while active tab 1 stays untouched.
	waitReclaimCond(t, time.Second, func() bool {
		h, r := b.tabHostSnapshot(first)
		return h == nil && r && closes.Load() == 1
	}, "hidden tab host was not reclaimed after TTL")

	if host1, rec1 := b.tabHostSnapshot(second); host1 != secondHost || rec1 {
		t.Fatalf("active tab was unexpectedly reclaimed: host=%v reclaimed=%v", host1, rec1)
	}
	if first.resumeURL != "https://example.com/docs" || first.Draft != "https://example.com/docs" {
		t.Fatalf("resume state lost after reclaim: resumeURL=%q Draft=%q", first.resumeURL, first.Draft)
	}
	if title := browserTabDisplayTitle(first, false); title != "Example Docs" {
		t.Fatalf("tab title after reclaim = %q, want %q", title, "Example Docs")
	}

	// Re-selecting reclaimed tab recreates Host on demand with original URL and partition.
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

	// Hide entire controller reclaims even the active tab after TTL, then resumes on view/Select.
	b.Hide()
	waitReclaimCond(t, time.Second, func() bool {
		_, rec0 := b.tabHostSnapshot(first)
		_, rec1 := b.tabHostSnapshot(second)
		return rec0 && rec1 && closes.Load() == 3
	}, "hidden controller did not reclaim both tabs after TTL")
}

func TestControllerHideExemptsMiniPlayerAndCancelsOnCloseOrSelect(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	b.hideTTL = 30 * time.Millisecond

	var closes atomic.Int32
	b.closeHostFn = func(h *desktop.Host) error {
		closes.Add(1)
		return nil
	}

	miniHost := &desktop.Host{}
	otherHost := &desktop.Host{}
	first := &Tab{ID: 1, Draft: "https://example.com/video", Host: miniHost}
	second := &Tab{ID: 2, Draft: "https://example.com/chat", Host: otherHost}
	b.Tabs = []*Tab{first, second}
	b.Active = 0
	b.mini = &browserMiniPlayer{tab: first, host: miniHost}
	b.setMiniTab(first)

	// Re-selecting within TTL cancels the reclaim timer for second.
	b.Hide()
	b.Select(1)
	time.Sleep(60 * time.Millisecond)

	if h, r := b.tabHostSnapshot(first); h != miniHost || r {
		t.Fatalf("mini-player tab was reclaimed while active: host=%v reclaimed=%v", h, r)
	}
	if h, r := b.tabHostSnapshot(second); h != otherHost || r {
		t.Fatalf("re-selected active tab was reclaimed: host=%v reclaimed=%v", h, r)
	}
	if closes.Load() != 0 {
		t.Fatalf("expected 0 closes while mini-player and active tab stayed live, got %d", closes.Load())
	}

	// Closing mini-player while inactive starts TTL reclaim for first.
	b.CloseMiniPlayer()
	waitReclaimCond(t, time.Second, func() bool {
		h, r := b.tabHostSnapshot(first)
		return h == nil && r && closes.Load() == 1
	}, "tab did not reclaim after closing inactive mini-player")

	// CloseTab / Close cancel any pending timers without double-closing Host.
	b.Hide()
	b.CloseTab(1)
	if closes.Load() != 2 {
		t.Fatalf("expected CloseTab to close secondHost once (total=2), got %d", closes.Load())
	}
	time.Sleep(60 * time.Millisecond)
	if closes.Load() != 2 {
		t.Fatalf("stale reclaim timer fired after CloseTab/Close: closes=%d", closes.Load())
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
	b.hideTTL = time.Hour
	closes := 0
	b.closeHostFn = func(*desktop.Host) error { closes++; return nil }
	var resumed desktop.HostOptions
	b.newHostFn = func(opts desktop.HostOptions) (*desktop.Host, error) {
		resumed = opts
		return &desktop.Host{}, nil
	}
	firstHost, secondHost := &desktop.Host{}, &desktop.Host{}
	first := &Tab{ID: 1, Host: firstHost, Draft: "https://example.com/a", workspace: browserWorkspace{key: "workspace-a"}}
	second := &Tab{ID: 2, Host: secondHost, Draft: "https://example.com/b"}
	b.Tabs, b.Active = []*Tab{first, second}, 0
	b.Suspend()
	if closes != 2 || len(b.Tabs) != 2 || first.Host != nil || second.Host != nil || !first.reclaimed || first.hideTimer != nil || second.hideTimer != nil {
		t.Fatalf("route exit retained native hosts or discarded tabs: closes=%d tabs=%d", closes, len(b.Tabs))
	}
	if first.Draft != "https://example.com/a" || second.Draft != "https://example.com/b" {
		t.Fatal("route exit discarded tab drafts")
	}
	staleGeneration := first.hideGen
	b.Select(0)
	if first.Host == nil || resumed.URL != "https://example.com/a" || resumed.BrowserPartition != "workspace-a" {
		t.Fatal("explicit return failed to recreate the selected tab")
	}
	b.reclaimHiddenTab(first, firstHost, staleGeneration)
	if closes != 2 || first.Host == nil {
		t.Fatal("a stale hidden-tab timer closed the newly resumed page")
	}
}

func TestControllerSuspendKeepsExplicitMiniPlayerLease(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	closes := 0
	b.closeHostFn = func(*desktop.Host) error { closes++; return nil }
	host := &desktop.Host{}
	tab := &Tab{ID: 1, Host: host, Draft: "https://example.com/video"}
	b.Tabs, b.Active = []*Tab{tab}, 0
	b.mini = &browserMiniPlayer{tab: tab, host: host}
	b.setMiniTab(tab)
	b.Suspend()
	if tab.Host != host || tab.reclaimed || closes != 0 {
		t.Fatal("leaving the browser revoked its explicitly detached mini-player")
	}
}

func TestControllerHideIdempotentAcrossRepeatedFramesAndTripleHide(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	b.hideTTL = 25 * time.Millisecond

	var closes atomic.Int32
	b.closeHostFn = func(h *desktop.Host) error {
		closes.Add(1)
		return nil
	}

	host := &desktop.Host{}
	tab := &Tab{
		ID:        1,
		workspace: browserWorkspace{key: "ws-alpha"},
		Draft:     "https://example.com/app",
		Host:      host,
	}
	b.Tabs = []*Tab{tab}
	b.Active = 0

	// Simulate 15 UI frames at 10ms intervals (~150ms = 6x TTL) where each frame
	// invokes BeginFrame, two OnHideBrowser Hide() calls, and EndFrame (which also calls Hide()).
	for i := 0; i < 15; i++ {
		b.BeginFrame()
		b.Hide()
		b.Hide()
		b.EndFrame()
		time.Sleep(10 * time.Millisecond)
	}

	b.reclaimMu.Lock()
	gotGen := tab.hideGen
	gotHost := tab.Host
	gotReclaimed := tab.reclaimed
	b.reclaimMu.Unlock()
	gotCloses := closes.Load()
	t.Logf("after 15 triple-Hide frames (hideTTL=%v): closes=%d reclaimed=%v hostNil=%v hideGen=%d",
		b.hideTTL, gotCloses, gotReclaimed, gotHost == nil, gotGen)

	if gotCloses != 1 || !gotReclaimed || gotHost != nil {
		t.Fatalf("hidden tab failed to reclaim once under repeated Hide frames: closes=%d reclaimed=%v host=%v hideGen=%d",
			gotCloses, gotReclaimed, gotHost, gotGen)
	}
	if gotGen != 1 {
		t.Fatalf("hideGen = %d, want 1 (reclaim timer must not be reset on repeated Hide frames)", gotGen)
	}
}

func TestControllerSelectSwitchDoesNotResetHiddenTabReclaimTimer(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	b.hideTTL = 35 * time.Millisecond

	var closes atomic.Int32
	b.closeHostFn = func(h *desktop.Host) error {
		closes.Add(1)
		return nil
	}

	tab0 := &Tab{ID: 1, Draft: "https://example.com/0", Host: &desktop.Host{}}
	tab1 := &Tab{ID: 2, Draft: "https://example.com/1", Host: &desktop.Host{}}
	tab2 := &Tab{ID: 3, Draft: "https://example.com/2", Host: &desktop.Host{}}
	b.Tabs = []*Tab{tab0, tab1, tab2}
	b.Active = 0

	// Switching from Tab 0 -> Tab 1 arms Tab 0's reclaim timer once.
	b.Select(1)
	b.reclaimMu.Lock()
	genAfterFirstSwitch := tab0.hideGen
	timerAfterFirstSwitch := tab0.hideTimer
	b.reclaimMu.Unlock()
	if genAfterFirstSwitch != 1 || timerAfterFirstSwitch == nil {
		t.Fatalf("Select(1) did not arm Tab 0 reclaim timer once: hideGen=%d timer=%v", genAfterFirstSwitch, timerAfterFirstSwitch)
	}

	// Switching from Tab 1 -> Tab 2 must not reset Tab 0's already-armed reclaim timer.
	time.Sleep(15 * time.Millisecond)
	b.Select(2)
	b.reclaimMu.Lock()
	genAfterSecondSwitch := tab0.hideGen
	timerAfterSecondSwitch := tab0.hideTimer
	b.reclaimMu.Unlock()
	if genAfterSecondSwitch != 1 || timerAfterSecondSwitch != timerAfterFirstSwitch {
		t.Fatalf("Select(2) reset already-hidden Tab 0 timer: hideGen=%d (want 1) sameTimer=%v",
			genAfterSecondSwitch, timerAfterSecondSwitch == timerAfterFirstSwitch)
	}

	waitReclaimCond(t, time.Second, func() bool {
		h0, r0 := b.tabHostSnapshot(tab0)
		h1, r1 := b.tabHostSnapshot(tab1)
		return h0 == nil && r0 && h1 == nil && r1 && closes.Load() == 2
	}, "hidden background tabs were not reclaimed after Select switches")

	if h2, r2 := b.tabHostSnapshot(tab2); h2 == nil || r2 {
		t.Fatalf("active Tab 2 was unexpectedly reclaimed: host=%v reclaimed=%v", h2, r2)
	}
}

func TestControllerContinuousFramesKeepMiniPlayerAliveAndReclaimOthers(t *testing.T) {
	b := NewController(nil)
	t.Cleanup(b.Close)
	b.hideTTL = 25 * time.Millisecond

	var closes atomic.Int32
	b.closeHostFn = func(h *desktop.Host) error {
		closes.Add(1)
		return nil
	}

	miniHost := &desktop.Host{}
	otherHost := &desktop.Host{}
	miniTab := &Tab{ID: 1, Draft: "https://example.com/video", Host: miniHost}
	otherTab := &Tab{ID: 2, Draft: "https://example.com/docs", Host: otherHost}
	b.Tabs = []*Tab{miniTab, otherTab}
	b.Active = 0
	b.mini = &browserMiniPlayer{tab: miniTab, host: miniHost}
	b.setMiniTab(miniTab)

	// Continuous frames with main browser pane hidden (b.rendered=false) and mini-player
	// rendered: miniTab stays alive while otherTab reclaims once.
	for i := 0; i < 10; i++ {
		b.rendered = false
		b.mini.rendered = true
		b.EndFrame()
		b.Hide()
		time.Sleep(10 * time.Millisecond)
	}

	if h, r := b.tabHostSnapshot(miniTab); h != miniHost || r {
		t.Fatalf("active mini-player tab was reclaimed during continuous frames: host=%v reclaimed=%v", h, r)
	}
	if h, r := b.tabHostSnapshot(otherTab); h != nil || !r || closes.Load() != 1 {
		t.Fatalf("other hidden tab was not reclaimed once during continuous frames: host=%v reclaimed=%v closes=%d", h, r, closes.Load())
	}

	// Closing mini-player schedules reclaim once for miniTab; continued frames must not reset it.
	b.CloseMiniPlayer()
	b.reclaimMu.Lock()
	genAfterClose := miniTab.hideGen
	b.reclaimMu.Unlock()
	if genAfterClose != 1 {
		t.Fatalf("CloseMiniPlayer hideGen = %d, want 1", genAfterClose)
	}

	for i := 0; i < 10; i++ {
		b.BeginFrame()
		b.Hide()
		b.EndFrame()
		time.Sleep(10 * time.Millisecond)
	}

	b.reclaimMu.Lock()
	finalGen := miniTab.hideGen
	b.reclaimMu.Unlock()
	if h, r := b.tabHostSnapshot(miniTab); h != nil || !r || closes.Load() != 2 {
		t.Fatalf("mini-player tab failed to reclaim after CloseMiniPlayer under continuous frames: host=%v reclaimed=%v closes=%d", h, r, closes.Load())
	}
	if finalGen != 1 {
		t.Fatalf("miniTab hideGen = %d after continued frames, want 1", finalGen)
	}
}
