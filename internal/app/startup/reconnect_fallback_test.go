package startup

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestTierBFallbackIsRearmedOnCarrierReconnect(t *testing.T) {
	tr, s := newTestScheduler()
	s.Fallback = time.Hour // fire explicitly, without relying on test timing
	tr.Begin(1)
	var runs atomic.Int32
	s.AfterWorkbench(context.Background(), 1, "model.catalog", func() { runs.Add(1) })
	tr.Reach(1, EventsReady)
	first := tr.Current()
	s.mu.Lock()
	old := s.fallback[1]
	s.mu.Unlock()
	if old == nil {
		t.Fatal("first carrier has no fallback")
	}
	tr.Lose(1)
	tr.Reach(1, EventsReady)
	second := tr.Current()
	s.mu.Lock()
	fresh := s.fallback[1]
	s.mu.Unlock()
	if fresh == nil || fresh == old {
		t.Fatal("reconnect reused an expired fallback")
	}
	defer fresh.Stop()
	s.mu.Lock()
	s.fireFallbackLocked(first, old)
	s.mu.Lock()
	armed, draining := s.fallback[1] == fresh, s.draining[1]
	s.mu.Unlock()
	if !armed || draining || runs.Load() != 0 {
		t.Fatal("stale callback interfered with new carrier")
	}
	s.mu.Lock()
	s.fireFallbackLocked(second, fresh)
	eventually(t, "reconnect fallback", func() bool { return runs.Load() == 1 })
	s.mu.Lock()
	s.fireFallbackLocked(second, fresh)
	if s.Started("model.catalog") != 1 {
		t.Fatal("fallback released work more than once")
	}
}
