package webview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSaveAndRemoveBrowserScreenshotArtifact(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if path, err := SaveBrowserScreenshot(ctx, []byte("png")); err != context.Canceled || path != "" {
		t.Fatalf("cancelled SaveBrowserScreenshot = %q, %v", path, err)
	}

	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	path, err := SaveBrowserScreenshot(context.Background(), buf.Bytes())
	if err != nil {
		t.Fatalf("SaveBrowserScreenshot: %v", err)
	}
	t.Cleanup(func() { RemoveBrowserArtifact(path) })
	rel, err := filepath.Rel(cache, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("screenshot path %q escaped isolated cache root %q (rel=%q, err=%v)", path, cache, rel, err)
	}
	if !RegularFileExists(path) {
		t.Fatalf("expected saved screenshot to exist at %q", path)
	}
	RemoveBrowserArtifact(path)
	if RegularFileExists(path) {
		t.Fatalf("expected removed screenshot to be absent at %q", path)
	}
}

func TestDecodePictureInPictureFrameScalesLargeFramesAndRejectsOversized(t *testing.T) {
	var buf bytes.Buffer
	large := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	if err := png.Encode(&buf, large); err != nil {
		t.Fatal(err)
	}
	got, err := DecodePictureInPictureFrame(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodePictureInPictureFrame: %v", err)
	}
	b := got.Bounds()
	if b.Dx() != 960 || b.Dy() != 540 {
		t.Fatalf("scaled size = %dx%d, want 960x540", b.Dx(), b.Dy())
	}

	var hugeBuf bytes.Buffer
	huge := image.NewRGBA(image.Rect(0, 0, 2500, 2000)) // 5M pixels > 4M cap
	if err := png.Encode(&hugeBuf, huge); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodePictureInPictureFrame(hugeBuf.Bytes()); !errors.Is(err, ErrPictureInPictureFrameTooLarge) {
		t.Fatalf("oversized frame err = %v, want ErrPictureInPictureFrameTooLarge", err)
	}
}

func TestReclaimTimerAndStartDocumentRead(t *testing.T) {
	t.Run("stopped-reclaim-timer-never-fires", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var fired atomic.Int32
			timer := ScheduleReclaim(30*time.Millisecond, func() { fired.Add(1) })
			timer.Stop()
			time.Sleep(60 * time.Millisecond)
			synctest.Wait()
			if got := fired.Load(); got != 0 {
				t.Fatalf("stopped ReclaimTimer fired %d times, want 0", got)
			}
		})
	})

	t.Run("armed-reclaim-timer-fires-once-at-ttl", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var fired atomic.Int32
			timer := ScheduleReclaim(30*time.Millisecond, func() { fired.Add(1) })
			defer timer.Stop()
			time.Sleep(29 * time.Millisecond)
			synctest.Wait()
			if got := fired.Load(); got != 0 {
				t.Fatalf("ReclaimTimer fired early: %d", got)
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			if got := fired.Load(); got != 1 {
				t.Fatalf("ReclaimTimer fired %d times at TTL, want 1", got)
			}
		})
	})

	t.Run("start-document-read-delivers-and-cancels", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			done := make(chan int, 1)
			StartDocumentRead(context.Background(), func(context.Context) int { return 42 }, nil, func(v int) {
				done <- v
			})
			synctest.Wait()
			select {
			case v := <-done:
				if v != 42 {
					t.Fatalf("got %d, want 42", v)
				}
			default:
				t.Fatal("StartDocumentRead did not deliver result")
			}

			ctx, cancel := context.WithCancel(context.Background())
			canceled := make(chan int, 1)
			StartDocumentRead(ctx, func(context.Context) int {
				cancel()
				return 99
			}, func(v int) {
				canceled <- v
			}, func(int) {
				t.Error("onDone called for cancelled document read")
			})
			synctest.Wait()
			select {
			case v := <-canceled:
				if v != 99 {
					t.Fatalf("canceled value = %d, want 99", v)
				}
			default:
				t.Fatal("StartDocumentRead did not invoke onCanceled")
			}
		})
	})
}
