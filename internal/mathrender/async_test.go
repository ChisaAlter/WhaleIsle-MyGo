package mathrender

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRenderAsyncDeliversResultAndErrors(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		workers := make(chan struct{}, 2)
		done := make(chan struct{})
		var got Result
		var gotErr error
		renderAsyncWith(
			workers,
			func() (string, error) { return "/bundled/node", nil },
			func(_ context.Context, node string, f Formula) (Result, error) {
				if node != "/bundled/node" || f.TeX != "x^2" || !f.Display {
					return Result{}, errors.New("unexpected args")
				}
				return Result{SVG: "<svg/>", WidthEm: 2, HeightEm: 1, DepthEm: 0.2}, nil
			},
			Formula{TeX: "x^2", Display: true},
			time.Second,
			func(res Result, err error) {
				got, gotErr = res, err
				close(done)
			},
		)
		<-done
		if gotErr != nil || got.SVG != "<svg/>" || got.WidthEm != 2 {
			t.Fatalf("got (%+v, %v)", got, gotErr)
		}
	})

	t.Run("missing node short-circuits render", func(t *testing.T) {
		workers := make(chan struct{}, 2)
		done := make(chan error, 1)
		renderCalled := false
		wantErr := errors.New("no bundled node")
		renderAsyncWith(
			workers,
			func() (string, error) { return "", wantErr },
			func(_ context.Context, _ string, _ Formula) (Result, error) {
				renderCalled = true
				return Result{}, nil
			},
			Formula{TeX: "x"},
			time.Second,
			func(_ Result, err error) {
				done <- err
			},
		)
		if err := <-done; !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
		if renderCalled {
			t.Fatal("renderFn must not run when findNode fails")
		}
	})
}

func TestRenderAsyncBoundsConcurrencyAndTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		workers := make(chan struct{}, 2)
		release := make(chan struct{})
		var active atomic.Int32
		var maxActive atomic.Int32
		started := make(chan struct{}, 3)
		done := make(chan error, 3)

		blockRender := func(_ context.Context, _ string, _ Formula) (Result, error) {
			n := active.Add(1)
			for {
				prev := maxActive.Load()
				if n <= prev || maxActive.CompareAndSwap(prev, n) {
					break
				}
			}
			started <- struct{}{}
			<-release
			active.Add(-1)
			return Result{SVG: "<svg/>", WidthEm: 1, HeightEm: 1}, nil
		}

		for i := 0; i < 2; i++ {
			renderAsyncWith(workers, func() (string, error) { return "/node", nil }, blockRender, Formula{TeX: "a"}, 10*time.Second, func(_ Result, err error) {
				done <- err
			})
		}
		<-started
		<-started

		// Third request arrives while both worker slots are busy and must time out
		// waiting on the semaphore without exceeding the pool capacity.
		timedOut := make(chan error, 1)
		renderAsyncWith(workers, func() (string, error) { return "/node", nil }, blockRender, Formula{TeX: "b"}, 2*time.Second, func(_ Result, err error) {
			timedOut <- err
		})
		synctest.Wait()
		if got := maxActive.Load(); got != 2 {
			t.Fatalf("max concurrent workers = %d, want 2", got)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if err := <-timedOut; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timedOut err = %v, want %v", err, context.DeadlineExceeded)
		}

		close(release)
		for i := 0; i < 2; i++ {
			if err := <-done; err != nil {
				t.Fatalf("worker %d failed: %v", i, err)
			}
		}
	})
}
