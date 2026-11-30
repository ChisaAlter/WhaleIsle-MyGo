package gitpr

import (
	"testing"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
)

func TestRefreshAdmissionAndPublication(t *testing.T) {
	var c Controller
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if !c.BeginRefresh("/repo", false, time.Minute, now) {
		t.Fatal("first refresh was not admitted")
	}
	if c.BeginRefresh("/repo", true, time.Minute, now) {
		t.Fatal("concurrent refresh was admitted")
	}
	report := desktopgit.PRReport{OK: true}
	c.FinishRefresh("/repo", report, now)
	snap := c.Snapshot()
	if snap.Busy || !snap.Report.OK || snap.Root != "/repo" || !snap.At.Equal(now) {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if c.BeginRefresh("/repo", false, time.Minute, now.Add(time.Second)) {
		t.Fatal("fresh cache refreshed again")
	}
	if !c.BeginRefresh("/repo", true, time.Minute, now.Add(time.Second)) {
		t.Fatal("forced refresh was not admitted")
	}
}

func TestRefreshRootAndIntervalStaleness(t *testing.T) {
	var c Controller
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if !c.BeginRefresh("/one", false, time.Minute, now) {
		t.Fatal("initial refresh was not admitted")
	}
	c.FinishRefresh("/one", desktopgit.PRReport{OK: true}, now)
	if !c.BeginRefresh("/two", false, time.Minute, now.Add(time.Second)) {
		t.Fatal("root change did not invalidate the cache")
	}
	c.FinishRefresh("/two", desktopgit.PRReport{OK: true}, now.Add(time.Second))
	if !c.BeginRefresh("/two", false, time.Minute, now.Add(2*time.Minute)) {
		t.Fatal("expired cache did not refresh")
	}
}

func TestOpenStateAndInvalidate(t *testing.T) {
	var c Controller
	if c.ToggleOpen() != true {
		t.Fatal("toggle did not open")
	}
	c.Close()
	if c.Snapshot().Open {
		t.Fatal("close left panel open")
	}
	c.SetOpen(true)
	if !c.Snapshot().Open {
		t.Fatal("set open was not published")
	}
	now := time.Now()
	c.BeginRefresh("/repo", false, time.Minute, now)
	c.FinishRefresh("/repo", desktopgit.PRReport{OK: true}, now)
	c.Invalidate()
	if c.Snapshot().At != (time.Time{}) {
		t.Fatal("invalidate did not clear cache timestamp")
	}
	if !c.BeginRefresh("/repo", false, time.Minute, now) {
		t.Fatal("invalidated cache did not refresh")
	}
}
