package main

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestBackgroundProbeServesLastAnswerAndRefreshesOffThread(t *testing.T) {
	var p backgroundProbe[int]
	var calls atomic.Int32
	answer := atomic.Int32{}
	answer.Store(1)
	probe := func() int { calls.Add(1); return int(answer.Load()) }
	changed := make(chan struct{}, 4)
	notify := func() { changed <- struct{}{} }

	if got := p.get("k", time.Hour, probe, notify); got != 1 || calls.Load() != 1 {
		t.Fatalf("first answer %d after %d probes", got, calls.Load())
	}
	if got := p.get("k", time.Hour, probe, notify); got != 1 || calls.Load() != 1 {
		t.Fatal("a fresh answer was probed again")
	}

	answer.Store(2)
	if got := p.get("k", 0, probe, notify); got != 1 {
		t.Fatalf("a stale read waited for the probe: %d", got)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("a changed answer did not notify")
	}
	if got := p.get("k", time.Hour, probe, notify); got != 2 {
		t.Fatalf("the refreshed answer was not kept: %d", got)
	}

	before := calls.Load()
	if got := p.get("other", time.Hour, probe, notify); got != 2 || calls.Load() != before+1 {
		t.Fatal("a new key was not probed synchronously")
	}
	p.put("other", 7)
	if got := p.get("other", time.Hour, probe, notify); got != 7 {
		t.Fatalf("put answer not served: %d", got)
	}
	select {
	case <-changed:
		t.Fatal("an unchanged or synchronous answer notified")
	default:
	}
}

// slowRefresh starts a stale refresh of key whose probe blocks until release is
// closed and then reports answer, and returns once the probe is running.
func slowRefresh(t *testing.T, p *backgroundProbe[int], key string, answer int, release <-chan struct{}, notify func()) {
	t.Helper()
	started := make(chan struct{})
	p.get(key, 0, func() int {
		close(started)
		<-release
		return answer
	}, notify)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh did not start")
	}
}

func waitProbeIdle(t *testing.T, p *backgroundProbe[int]) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.mu.Lock()
		idle := !p.probing
		p.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the refresh did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBackgroundProbeRefreshDoesNotOverwriteANewerPut(t *testing.T) {
	var p backgroundProbe[int]
	changed := make(chan struct{}, 4)
	notify := func() { changed <- struct{}{} }
	p.put("k", 1)

	release := make(chan struct{})
	slowRefresh(t, &p, "k", 2, release, notify) // began before the fresh read below
	p.put("k", 9)                               // an action read the file system after the refresh began
	close(release)
	waitProbeIdle(t, &p)

	if got := p.get("k", time.Hour, func() int { t.Fatal("served answer was probed again"); return 0 }, notify); got != 9 {
		t.Fatalf("an older refresh replaced the fresher put: %d", got)
	}
	select {
	case <-changed:
		t.Fatal("a discarded refresh notified")
	default:
	}
}

func TestBackgroundProbeRefreshDoesNotSurviveAKeyRoundTrip(t *testing.T) {
	var p backgroundProbe[int]
	changed := make(chan struct{}, 4)
	notify := func() { changed <- struct{}{} }
	p.put("a", 1)

	release := make(chan struct{})
	slowRefresh(t, &p, "a", 2, release, notify)
	// Away to another key and back: each first question is answered afresh, so the
	// refresh that began under the first "a" is out of date.
	if got := p.get("b", time.Hour, func() int { return 5 }, notify); got != 5 {
		t.Fatalf("other key: %d", got)
	}
	if got := p.get("a", time.Hour, func() int { return 3 }, notify); got != 3 {
		t.Fatalf("returning to the key did not probe it again: %d", got)
	}
	close(release)
	waitProbeIdle(t, &p)

	if got := p.get("a", time.Hour, func() int { t.Fatal("served answer was probed again"); return 0 }, notify); got != 3 {
		t.Fatalf("an out-of-date refresh replaced the answer: %d", got)
	}
	select {
	case <-changed:
		t.Fatal("a discarded refresh notified")
	default:
	}
}

func TestBackgroundProbeObservationsAreMonotonicAndRejectSupersededUpdates(t *testing.T) {
	var p backgroundProbe[int]
	var sharedSeq atomic.Uint64
	nextSeq := func() uint64 { return sharedSeq.Add(1) }
	type obsEvent struct {
		val     int
		obs     uint64
		changed bool
	}
	events := make(chan obsEvent, 8)

	val, obs1, fresh := p.getObserved("k", time.Hour, func() (int, uint64) { return 1, nextSeq() }, func(v int, obs uint64, valueChanged bool) {
		events <- obsEvent{v, obs, valueChanged}
	})
	if !fresh || val != 1 || obs1 == 0 {
		t.Fatalf("initial getObserved = (%d, %d, %v)", val, obs1, fresh)
	}

	release := make(chan struct{})
	started := make(chan struct{})
	p.getObserved("k", 0, func() (int, uint64) {
		seq := nextSeq()
		close(started)
		<-release
		return 2, seq
	}, func(v int, obs uint64, valueChanged bool) {
		events <- obsEvent{v, obs, valueChanged}
	})
	<-started

	vRef, obs2, freshRef := p.refreshObserved("k", func() (int, uint64) { return 9, nextSeq() })
	if !freshRef || vRef != 9 || obs2 <= obs1 {
		t.Fatalf("refreshObserved = (%d, %d, %v), want val=9 obs>%d", vRef, obs2, freshRef, obs1)
	}
	close(release)
	waitProbeIdle(t, &p)

	select {
	case got := <-events:
		t.Fatalf("superseded async refresh fired callback: %+v", got)
	default:
	}

	// A blocking older refreshObserved whose sequence was captured before a newer
	// refreshObserved must be rejected before publication.
	oldStarted := make(chan struct{})
	oldRelease := make(chan struct{})
	type refreshRes struct {
		val   int
		obs   uint64
		fresh bool
	}
	oldDone := make(chan refreshRes, 1)
	go func() {
		v, obs, ok := p.refreshObserved("k", func() (int, uint64) {
			seq := nextSeq()
			close(oldStarted)
			<-oldRelease
			return 4, seq
		})
		oldDone <- refreshRes{v, obs, ok}
	}()
	<-oldStarted
	vNew, obs3, freshNew := p.refreshObserved("k", func() (int, uint64) { return 11, nextSeq() })
	if !freshNew || vNew != 11 || obs3 <= obs2 {
		t.Fatalf("newer refreshObserved = (%d, %d, %v), want val=11 obs>%d", vNew, obs3, freshNew, obs2)
	}
	close(oldRelease)
	if old := <-oldDone; old.fresh {
		t.Fatalf("older refreshObserved committed after newer refresh: %+v", old)
	}
	if cur, _, _ := p.getObserved("k", time.Hour, func() (int, uint64) { t.Fatal("unexpected reprobe"); return 0, 0 }, nil); cur != 11 {
		t.Fatalf("cache lost newer refreshObserved value: %d", cur)
	}

	// Even when the disk read returns the same value as the cache (changed=false),
	// getObserved must still deliver the accepted observation so callers can sync
	// independent direct overrides.
	p.getObserved("k", 0, func() (int, uint64) { return 11, nextSeq() }, func(v int, obs uint64, valueChanged bool) {
		events <- obsEvent{v, obs, valueChanged}
	})
	waitProbeIdle(t, &p)
	var obs4 uint64
	select {
	case got := <-events:
		if got.val != 11 || got.obs <= obs3 || got.changed {
			t.Fatalf("unchanged async refresh callback = %+v, want val=11 obs>%d changed=false", got, obs3)
		}
		obs4 = got.obs
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for unchanged getObserved callback")
	}

	p.getObserved("k", 0, func() (int, uint64) { return 12, nextSeq() }, func(v int, obs uint64, valueChanged bool) {
		events <- obsEvent{v, obs, valueChanged}
	})
	waitProbeIdle(t, &p)
	select {
	case got := <-events:
		if got.val != 12 || got.obs <= obs4 || !got.changed {
			t.Fatalf("fresh async refresh callback = %+v, want val=12 obs>%d changed=true", got, obs4)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for fresh getObserved callback")
	}
}
