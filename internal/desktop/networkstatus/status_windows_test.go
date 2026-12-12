//go:build windows

package networkstatus

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestAvailabilityForLevel(t *testing.T) {
	cases := []struct {
		level uint32
		want  Availability
	}{
		{0, Unknown},
		{1, Offline},
		{2, Online},
		{3, Online},
		{4, Online},
		{5, Offline},
		{6, Unknown},
		{99, Unknown},
	}
	for _, tc := range cases {
		if got := availabilityForLevel(tc.level); got != tc.want {
			t.Errorf("availabilityForLevel(%d) = %v, want %v", tc.level, got, tc.want)
		}
	}
}

func TestSignalHint(t *testing.T) {
	token := nextSubscription.Add(1)
	wake := make(chan struct{}, 1)
	subscriptions.Store(token, wake)
	t.Cleanup(func() { subscriptions.Delete(token) })

	// First signal delivers into buffered channel.
	signalHint(token)
	select {
	case <-wake:
	default:
		t.Fatal("expected wake signal on registered token")
	}

	// Repeated signals when buffer is full must not block.
	signalHint(token)
	signalHint(token)
	select {
	case <-wake:
	default:
		t.Fatal("expected buffered wake signal")
	}

	// Unknown token must be a safe no-op.
	signalHint(nextSubscription.Add(1))
}

func TestWatchWindowsCancelledAndCleanup(t *testing.T) {
	t.Run("cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		emitted := false
		stop, err := Watch(ctx, func(Availability) { emitted = true })
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Watch(cancelled) err = %v, want %v", err, context.Canceled)
		}
		if emitted {
			t.Fatal("Watch(cancelled) unexpectedly called emit")
		}
		if err := stop(); err != nil {
			t.Fatalf("stop() = %v, want nil", err)
		}
	})

	t.Run("live watch emits initial state and cleans up on stop", func(t *testing.T) {
		var mu sync.Mutex
		var got []Availability
		before := nextSubscription.Load()
		stop, err := Watch(context.Background(), func(a Availability) {
			mu.Lock()
			got = append(got, a)
			mu.Unlock()
		})
		if err != nil {
			t.Fatalf("Watch() error: %v", err)
		}
		mu.Lock()
		n := len(got)
		first := Unknown
		if n > 0 {
			first = got[0]
		}
		mu.Unlock()
		if n == 0 {
			t.Fatal("Watch() did not emit initial availability")
		}
		if first != Unknown && first != Offline && first != Online {
			t.Fatalf("unexpected initial Availability %v", first)
		}
		if err := stop(); err != nil {
			t.Fatalf("stop() error: %v", err)
		}
		token := nextSubscription.Load()
		if token > before {
			if _, ok := subscriptions.Load(token); ok {
				t.Fatalf("subscription token %d still registered after stop()", token)
			}
		}
	})
}
