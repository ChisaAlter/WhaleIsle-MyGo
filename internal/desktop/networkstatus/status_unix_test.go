//go:build linux || darwin

package networkstatus

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestWatchRouteSocketInitialSnapshotDeduplicationAndStop(t *testing.T) {
	var eventPipe [2]int
	if err := unix.Pipe(eventPipe[:]); err != nil {
		t.Fatalf("unix.Pipe: %v", err)
	}
	eventR, eventW := eventPipe[0], eventPipe[1]
	unix.CloseOnExec(eventR)
	unix.CloseOnExec(eventW)
	if err := unix.SetNonblock(eventR, true); err != nil {
		_ = unix.Close(eventR)
		_ = unix.Close(eventW)
		t.Fatalf("SetNonblock: %v", err)
	}
	t.Cleanup(func() { _ = unix.Close(eventW) })

	var current atomic.Uint32
	current.Store(uint32(Online))

	emitted := make(chan Availability, 8)
	stop, err := watchRouteSocket(
		context.Background(),
		func(a Availability) { emitted <- a },
		func() (int, error) { return eventR, nil },
		func() (Availability, error) { return Availability(current.Load()), nil },
	)
	if err != nil {
		t.Fatalf("watchRouteSocket returned error: %v", err)
	}

	// Initial snapshot must be emitted synchronously before Watch returns.
	select {
	case got := <-emitted:
		if got != Online {
			t.Fatalf("initial snapshot = %v, want Online", got)
		}
	default:
		t.Fatal("initial snapshot was not emitted synchronously")
	}

	trigger := func() {
		t.Helper()
		if _, err := unix.Write(eventW, []byte{1}); err != nil {
			t.Fatalf("write event pipe: %v", err)
		}
	}

	// Unchanged state must be deduplicated.
	trigger()
	select {
	case got := <-emitted:
		t.Fatalf("unexpected duplicate emission %v", got)
	case <-time.After(50 * time.Millisecond):
	}

	// Transition Online -> Offline.
	current.Store(uint32(Offline))
	trigger()
	select {
	case got := <-emitted:
		if got != Offline {
			t.Fatalf("transition 1 = %v, want Offline", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Offline transition")
	}

	// Transition Offline -> Online.
	current.Store(uint32(Online))
	trigger()
	select {
	case got := <-emitted:
		if got != Online {
			t.Fatalf("transition 2 = %v, want Online", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Online transition")
	}

	// Deterministic, idempotent stop.
	if err := stop(); err != nil {
		t.Fatalf("stop() returned error: %v", err)
	}
	if err := stop(); err != nil {
		t.Fatalf("second stop() returned error: %v", err)
	}
}

func TestWatchRouteSocketContextCancel(t *testing.T) {
	var eventPipe [2]int
	if err := unix.Pipe(eventPipe[:]); err != nil {
		t.Fatalf("unix.Pipe: %v", err)
	}
	eventR, eventW := eventPipe[0], eventPipe[1]
	unix.CloseOnExec(eventR)
	unix.CloseOnExec(eventW)
	_ = unix.SetNonblock(eventR, true)
	t.Cleanup(func() { _ = unix.Close(eventW) })

	ctx, cancel := context.WithCancel(context.Background())
	stop, err := watchRouteSocket(
		ctx,
		func(Availability) {},
		func() (int, error) { return eventR, nil },
		func() (Availability, error) { return Offline, nil },
	)
	if err != nil {
		t.Fatalf("watchRouteSocket: %v", err)
	}

	cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- stop() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("stop after cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not return promptly after context cancellation")
	}
}

func TestWatchCanceledContextDoesNotEmit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	called := false
	stop, err := Watch(ctx, func(Availability) { called = true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch(canceled) err = %v, want context.Canceled", err)
	}
	if called {
		t.Fatal("emit must not be called when ctx is already canceled")
	}
	if err := stop(); err != nil {
		t.Fatalf("stop() = %v, want nil", err)
	}
}

func TestWatchLiveStartsAndStops(t *testing.T) {
	emitted := make(chan Availability, 4)
	stop, err := Watch(context.Background(), func(a Availability) {
		emitted <- a
	})
	if err != nil {
		t.Fatalf("Watch() error: %v", err)
	}
	select {
	case got := <-emitted:
		if got != Online && got != Offline {
			t.Fatalf("initial live snapshot = %v, want Online or Offline", got)
		}
	default:
		t.Fatal("Watch() did not emit initial snapshot before returning")
	}
	if err := stop(); err != nil {
		t.Fatalf("stop() error: %v", err)
	}
}
