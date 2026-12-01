package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeTinyPNG(t *testing.T, dir, name string, r uint8) string {
	t.Helper()
	p := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: r, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocalImagePathCacheSingleflightNegativeAndReset(t *testing.T) {
	dir := t.TempDir()
	okPath := writeTinyPNG(t, dir, "ok.png", 12)
	missingPath := filepath.Join(dir, "missing.png")

	cache := NewLocalImagePathCache(4)
	var statCalls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	restore := cache.SetStatFn(func(name string) (os.FileInfo, error) {
		if name == okPath && statCalls.Add(1) == 1 {
			close(entered)
			<-release
		} else if name != okPath {
			statCalls.Add(1)
		}
		return os.Stat(name)
	})
	defer restore()

	done := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, pending := cache.Cached(okPath, func() {
				select {
				case done <- struct{}{}:
				default:
				}
			})
			if got != "" || !pending {
				t.Errorf("expected pending miss, got (%q, %v)", got, pending)
			}
		}()
	}
	wg.Wait()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("stat worker did not start")
	}
	if statCalls.Load() != 1 {
		t.Fatalf("expected singleflight stat count 1, got %d", statCalls.Load())
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("invalidate callback not invoked")
	}

	if got, pending := cache.Cached(okPath, nil); got != okPath || pending {
		t.Fatalf("expected cached hit %q, got (%q, %v)", okPath, got, pending)
	}
	if got := cache.Resolve(missingPath); got != "" {
		t.Fatalf("expected empty for missing path, got %q", got)
	}
	if got, pending := cache.Cached(missingPath, nil); got != "" || pending {
		t.Fatalf("expected cached negative miss, got (%q, %v)", got, pending)
	}
	if statCalls.Load() != 2 {
		t.Fatalf("expected 2 total stats, got %d", statCalls.Load())
	}

	cache.Reset()
	if cache.Len() != 0 {
		t.Fatalf("expected empty cache after Reset, got %d", cache.Len())
	}
}

func TestChatBitmapCacheSingleflightReloadFetchedAndBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recover.png")

	cache := NewChatBitmapCache(2, 1024)
	if bmp := cache.Load(path); bmp != nil {
		t.Fatal("missing file should return nil")
	}
	if count, totalBytes := cache.Stats(); count != 1 || totalBytes != 0 {
		t.Fatalf("unexpected negative cache stats: count=%d bytes=%d", count, totalBytes)
	}

	// Write valid PNG and confirm negative cache stays sticky for Load,
	// while ReloadFetched retires the negative slot and decodes cleanly.
	writeTinyPNG(t, dir, "recover.png", 55)
	if bmp := cache.Load(path); bmp != nil {
		t.Fatal("negative cache should suppress repeat read")
	}
	bmp := cache.ReloadFetched(path)
	if bmp == nil {
		t.Fatal("ReloadFetched should decode freshly written file")
	}

	p2 := writeTinyPNG(t, dir, "two.png", 66)
	p3 := writeTinyPNG(t, dir, "three.png", 77)
	if cache.Load(p2) == nil || cache.Load(p3) == nil {
		t.Fatal("subsequent PNGs failed to decode")
	}
	if count, _ := cache.Stats(); count > 2 {
		t.Fatalf("cache exceeded bound 2: %d", count)
	}
}

func TestAttachmentLoadCacheEnsureRetryAndResetIsolation(t *testing.T) {
	cache := NewAttachmentLoadCache()

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	inv := make(chan struct{}, 2)

	state := cache.Ensure("k1", func(_ context.Context, _ string) (string, error) {
		calls.Add(1)
		close(started)
		<-release
		return "", errors.New("boom")
	}, func() {
		select {
		case inv <- struct{}{}:
		default:
		}
	})
	if state.Path != "" || state.Err != nil {
		t.Fatalf("expected empty pending state, got %+v", state)
	}
	<-started

	// Reset while old fetch is in flight: stale result must NOT poison new state or invalidate.
	cache.Reset()
	close(release)

	done2 := make(chan struct{}, 1)
	_ = cache.Ensure("k1", func(_ context.Context, _ string) (string, error) {
		return "/tmp/fresh.png", nil
	}, func() {
		select {
		case done2 <- struct{}{}:
		default:
		}
	})
	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("fresh fetch did not settle")
	}
	got := cache.Ensure("k1", func(_ context.Context, _ string) (string, error) {
		t.Error("unexpected extra fetch after settle")
		return "", nil
	}, nil)
	if got.Path != "/tmp/fresh.png" || got.Err != nil {
		t.Fatalf("expected settled fresh path, got %+v", got)
	}

	cache.Retry("k1")
	cache.Seed("k1", "/tmp/seeded.png", nil)
	got = cache.Ensure("k1", nil, nil)
	if got.Path != "/tmp/seeded.png" || got.Err != nil {
		t.Fatalf("expected seeded state, got %+v", got)
	}
}
