package webview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/image/draw"
)

// ErrPictureInPictureFrameTooLarge is returned when a captured picture-in-picture
// frame exceeds the bounded PNG size or pixel budget.
var ErrPictureInPictureFrameTooLarge = errors.New("picture-in-picture frame exceeds memory limit")

// RegularFileExists reports whether path currently refers to a regular file.
func RegularFileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// RemoveBrowserArtifact removes a temporary browser capture artifact when present.
func RemoveBrowserArtifact(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

// SaveBrowserScreenshot writes a validated browser PNG capture into an
// application-owned cache directory chosen locally, never by inspected page content.
func SaveBrowserScreenshot(ctx context.Context, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(data) == 0 || len(data) > MaxBrowserScreenshotBytes {
		return "", errors.New("browser: invalid screenshot size")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "WhaleIsle", "browser-screenshots")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, "browser-"+time.Now().Format("20060102-150405")+"-*.png")
	if err != nil {
		return "", err
	}
	path := file.Name()
	ok := false
	defer func() {
		_ = file.Close()
		if !ok {
			_ = os.Remove(path)
		}
	}()
	if n, err := file.Write(data); err != nil || n != len(data) {
		if err == nil {
			err = fmt.Errorf("short screenshot write: %d of %d bytes", n, len(data))
		}
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return "", errors.New("browser: screenshot path unavailable")
	}
	ok = true
	return path, nil
}

// ReclaimTimer schedules a single delayed hidden-host reclamation callback.
type ReclaimTimer struct {
	timer *time.Timer
}

// ScheduleReclaim arms a one-shot timer to run fn after ttl.
func ScheduleReclaim(ttl time.Duration, fn func()) *ReclaimTimer {
	return &ReclaimTimer{timer: time.AfterFunc(ttl, fn)}
}

// Stop cancels the pending reclamation callback if it has not fired yet.
func (r *ReclaimTimer) Stop() {
	if r != nil && r.timer != nil {
		r.timer.Stop()
	}
}

// StartPickElement runs Host.PickElement off the UI thread and invokes onDone
// with the resulting markdown and error.
func (h *Host) StartPickElement(ctx context.Context, onDone func(PickedElement, error)) {
	if h == nil || ctx == nil {
		return
	}
	go func() {
		picked, err := h.PickElement(ctx)
		if onDone != nil {
			onDone(picked, err)
		}
	}()
}

// StartCaptureScreenshot captures the visible webpage PNG off the UI thread
// and persists it via SaveBrowserScreenshot before invoking onDone.
func (h *Host) StartCaptureScreenshot(ctx context.Context, onDone func(path string, err error)) {
	if h == nil || ctx == nil {
		return
	}
	go func() {
		var path string
		data, err := h.CaptureBrowserScreenshot(ctx)
		if err == nil && ctx.Err() == nil {
			path, err = SaveBrowserScreenshot(ctx, data)
		}
		if onDone != nil {
			onDone(path, err)
		}
	}()
}

// StartAnnotate runs the webpage visual annotation flow off the UI thread and
// persists the resulting cropped PNG before invoking onDone.
func (h *Host) StartAnnotate(ctx context.Context, onDone func(BrowserAnnotation, string, error)) {
	if h == nil || ctx == nil {
		return
	}
	go func() {
		annotation, data, err := h.AnnotateBrowser(ctx)
		path := ""
		if err == nil && ctx.Err() == nil {
			path, err = SaveBrowserScreenshot(ctx, data)
		}
		if onDone != nil {
			onDone(annotation, path, err)
		}
	}()
}

// StartBrowserTool executes one browser profile data-clear or color-scheme
// command off the UI thread and reports completion through onDone.
func (h *Host) StartBrowserTool(ctx context.Context, kind, scheme string, epoch uint64, onDone func(error)) {
	if h == nil || ctx == nil {
		return
	}
	go func() {
		var err error
		switch kind {
		case "cache":
			err = h.ClearBrowserHTTPCache(ctx)
		case "cookies":
			err = h.ClearBrowserLoginCookies(ctx, epoch)
		case "site-data":
			err = h.ClearBrowserSiteData(ctx, epoch)
		default:
			err = h.SetBrowserColorScheme(ctx, mygo.BrowserColorScheme(scheme))
		}
		if onDone != nil {
			onDone(err)
		}
	}()
}

// DecodePictureInPictureFrame validates PNG bounds and downscales frames to fit
// within 960×720 so picture-in-picture memory stays bounded.
func DecodePictureInPictureFrame(data []byte) (image.Image, error) {
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if len(data) > 8*1024*1024 || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 4*1024*1024 {
		return nil, ErrPictureInPictureFrameTooLarge
	}
	source, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	width, height := config.Width, config.Height
	if width > 960 {
		height = max(1, height*960/width)
		width = 960
	}
	if height > 720 {
		width = max(1, width*720/height)
		height = 720
	}
	if width == config.Width && height == config.Height {
		return source, nil
	}
	target := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(target, target.Bounds(), source, source.Bounds(), draw.Src, nil)
	return target, nil
}

// StartPictureInPicture captures and decodes frames serially in the background
// with backpressure via done and a bounded inter-frame interval.
func (h *Host) StartPictureInPicture(ctx context.Context, epoch uint64, interval time.Duration, deliver func(img image.Image, err error, done func())) {
	if h == nil || ctx == nil || deliver == nil {
		return
	}
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	go func() {
		for {
			if ctx.Err() != nil {
				return
			}
			data, err := h.CaptureBrowserFrame(ctx, epoch)
			var img image.Image
			if err == nil && ctx.Err() == nil {
				img, err = DecodePictureInPictureFrame(data)
			}
			if ctx.Err() != nil {
				return
			}
			applied := make(chan struct{})
			deliver(img, err, func() {
				select {
				case <-applied:
				default:
					close(applied)
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-applied:
			}
			if err != nil {
				return
			}
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
}

// WatchCapability monitors a borrowed document capability in the background and
// invokes onExpired once when either docDone closes or valid reports false.
func WatchCapability(done <-chan struct{}, docDone <-chan struct{}, interval time.Duration, valid func() bool, onExpired func()) {
	if onExpired == nil {
		return
	}
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		WatchCapabilityLoop(done, docDone, ticker.C, valid, onExpired)
	}()
}

// WatchCapabilityLoop runs the capability expiry watcher synchronously.
func WatchCapabilityLoop(done <-chan struct{}, docDone <-chan struct{}, tick <-chan time.Time, valid func() bool, onExpired func()) {
	for {
		select {
		case <-done:
			return
		case <-docDone:
			onExpired()
			return
		case <-tick:
			if valid != nil && valid() {
				continue
			}
			onExpired()
			return
		}
	}
}

// StartDocumentRead executes a workspace document source read off the UI thread,
// invoking onCanceled when ctx is cancelled before handoff or onDone otherwise.
func StartDocumentRead[T any](ctx context.Context, read func(context.Context) T, onCanceled func(T), onDone func(T)) {
	if ctx == nil || read == nil {
		return
	}
	go func() {
		result := read(ctx)
		if ctx.Err() != nil {
			if onCanceled != nil {
				onCanceled(result)
			}
			return
		}
		if onDone != nil {
			onDone(result)
		}
	}()
}
