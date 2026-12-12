//go:build !windows && !linux && !darwin

package networkstatus

import (
	"context"
	"errors"
	"testing"
)

func TestWatchNonWindowsFallback(t *testing.T) {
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
		if stop == nil {
			t.Fatal("Watch(cancelled) returned nil stop")
		}
		if err := stop(); err != nil {
			t.Fatalf("stop() = %v, want nil", err)
		}
	})

	t.Run("active context reports unknown", func(t *testing.T) {
		var got []Availability
		stop, err := Watch(context.Background(), func(a Availability) { got = append(got, a) })
		if err == nil {
			t.Fatal("Watch(active) err = nil, want unsupported platform error")
		}
		if len(got) != 1 || got[0] != Unknown {
			t.Fatalf("emitted = %v, want [%v]", got, Unknown)
		}
		if stop == nil {
			t.Fatal("Watch(active) returned nil stop")
		}
		if err := stop(); err != nil {
			t.Fatalf("stop() = %v, want nil", err)
		}
	})
}
