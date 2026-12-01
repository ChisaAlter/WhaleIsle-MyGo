package wallpapers

import (
	"context"
	"image"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartGradientRenderDeliversAndRespectsCancel(t *testing.T) {
	done := make(chan *image.RGBA, 1)
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	StartGradientRender(context.Background(), func(ctx context.Context) *image.RGBA {
		return img
	}, func(got *image.RGBA) {
		done <- got
	})
	select {
	case got := <-done:
		if got != img {
			t.Fatalf("unexpected image pointer: %p != %p", got, img)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("render worker did not finish")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var called atomic.Bool
	done2 := make(chan *image.RGBA, 1)
	StartGradientRender(ctx, func(context.Context) *image.RGBA {
		called.Store(true)
		return img
	}, func(got *image.RGBA) {
		done2 <- got
	})
	select {
	case got := <-done2:
		if got != nil || called.Load() {
			t.Fatalf("canceled worker should skip render: got=%v called=%v", got, called.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled worker did not notify onDone")
	}
}
