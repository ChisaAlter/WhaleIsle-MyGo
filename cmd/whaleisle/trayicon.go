package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/egoist/mygo"
	"golang.org/x/image/draw"
)

// Icon rasters, matching the native shell:
//   - tray.js:19-21 resizes the tray image to 24x24 on win32 only;
//   - window.js:177-188 resizes the window/app icon to 48x48 on win32 (it
//     prefers icon.ico when one ships, else the PNG at 48).
const (
	trayIconSize     = 24
	windowIconSize   = 48
	resourceIconFile = "icon.png"
	windowIconFile   = "icon-48.png"
	trayIconFile     = "icon-24.png"
)

// scalePNG downscales or upscales PNG bytes to a square size×size RGBA PNG.
// Uses Catmull-Rom interpolation for smoother icons than nearest-neighbor. The
// source bytes are never modified: an already square image is returned as is.
func scalePNG(data []byte, size int) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return scaleDecodedPNG(src, data, size)
}

func scaleImage(src image.Image, size int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	return dst
}

func encodePNGImage(img image.Image) ([]byte, error) {
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, fmt.Errorf("encode tray icon: %w", err)
	}
	return out.Bytes(), nil
}

func scaleDecodedPNG(src image.Image, data []byte, size int) ([]byte, error) {
	b := src.Bounds()
	if b.Dx() == size && b.Dy() == size && len(data) > 0 {
		return data, nil
	}
	return encodePNGImage(scaleImage(src, size))
}

// resizeTrayIcon returns the native tray raster: Windows gets 24x24
// (tray.js:20), every other platform keeps the source image, as tray.js:19 only
// resizes on win32.
func resizeTrayIcon(platform string, data []byte) ([]byte, error) {
	if platform != "windows" {
		return data, nil
	}
	return scalePNG(data, trayIconSize)
}

// windowIconPNG returns the native window icon raster: Windows gets 48x48
// (window.js:185), other platforms draw the application icon themselves and
// return nil. An already-right-sized source is passed through untouched.
func windowIconPNG(platform string, data []byte) ([]byte, error) {
	if platform != "windows" {
		return nil, nil
	}
	return scalePNG(data, windowIconSize)
}

func readPrebuiltIcon(readFile func(string) ([]byte, bool), name string, size int) ([]byte, bool) {
	data, ok := readFile(name)
	if !ok || len(data) == 0 {
		return nil, false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != size || cfg.Height != size {
		return nil, false
	}
	return data, true
}

type iconLoader struct {
	platform string
	readFile func(name string) ([]byte, bool)

	resourceOnce sync.Once
	resourceImg  image.Image
	resourceData []byte

	windowFallbackOnce sync.Once
	windowFallbackImg  image.Image
	windowFallbackPNG  []byte

	windowOnce sync.Once
	windowData []byte

	trayOnce sync.Once
	trayData []byte
}

func (l *iconLoader) resourceIcon() (image.Image, []byte) {
	l.resourceOnce.Do(func() {
		data, ok := l.readFile(resourceIconFile)
		if !ok {
			return
		}
		l.resourceData = data
		src, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return
		}
		l.resourceImg = src
	})
	return l.resourceImg, l.resourceData
}

func (l *iconLoader) windowFallback() (image.Image, []byte) {
	l.windowFallbackOnce.Do(func() {
		src, data := l.resourceIcon()
		if len(data) == 0 {
			return
		}
		if src == nil {
			icon, err := windowIconPNG(l.platform, data)
			if err != nil {
				log.Println("window icon:", err)
				return
			}
			l.windowFallbackPNG = icon
			return
		}
		b := src.Bounds()
		if b.Dx() == windowIconSize && b.Dy() == windowIconSize {
			l.windowFallbackImg = src
			l.windowFallbackPNG = data
			return
		}
		scaled := scaleImage(src, windowIconSize)
		encoded, err := encodePNGImage(scaled)
		if err != nil {
			log.Println("window icon:", err)
			return
		}
		l.windowFallbackImg = scaled
		l.windowFallbackPNG = encoded
	})
	return l.windowFallbackImg, l.windowFallbackPNG
}

func (l *iconLoader) windowIcon() []byte {
	l.windowOnce.Do(func() {
		if l.platform != "windows" {
			return
		}
		if data, ok := readPrebuiltIcon(l.readFile, windowIconFile, windowIconSize); ok {
			l.windowData = data
			return
		}
		_, l.windowData = l.windowFallback()
	})
	return l.windowData
}

func (l *iconLoader) trayIcon() []byte {
	l.trayOnce.Do(func() {
		if l.platform == "windows" {
			if data, ok := readPrebuiltIcon(l.readFile, trayIconFile, trayIconSize); ok {
				l.trayData = data
				return
			}
		}
		src, data := l.resourceIcon()
		if len(data) == 0 {
			log.Println("tray icon not found; running without one")
			return
		}
		if l.platform != "windows" {
			l.trayData = data
			return
		}
		if src == nil {
			icon, err := resizeTrayIcon(l.platform, data)
			if err != nil {
				l.trayData = data
				return
			}
			l.trayData = icon
			return
		}
		b := src.Bounds()
		if b.Dx() == trayIconSize && b.Dy() == trayIconSize {
			l.trayData = data
			return
		}
		winImg, _ := l.windowFallback()
		scaleSrc := src
		if winImg != nil {
			scaleSrc = winImg
		}
		icon, err := scaleDecodedPNG(scaleSrc, nil, trayIconSize)
		if err != nil {
			l.trayData = data
			return
		}
		l.trayData = icon
	})
	return l.trayData
}

var defaultIconLoader = &iconLoader{
	platform: runtime.GOOS,
	readFile: readResourceFile,
}

var windowIconCached = defaultIconLoader.windowIcon

var trayIconCached = defaultIconLoader.trayIcon

// applyWindowIcon gives a window the native 48 DIP Windows icon. It is best
// effort: the window keeps the application icon when the asset or the native
// call is unavailable, exactly as the shell runs without a tray icon.
func applyWindowIcon(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	icon := windowIcon()
	if len(icon) == 0 {
		return
	}
	if err := win.SetIcon(icon); err != nil {
		log.Println("window icon:", err)
	}
}

// windowIcon loads the native window raster from resources/.
func windowIcon() []byte {
	return windowIconCached()
}

// readResourceFile reads resources/<name> from the working directory or the
// executable's directory, as the tray icon always has.
func readResourceFile(name string) ([]byte, bool) {
	for _, base := range []string{".", filepath.Dir(os.Args[0])} {
		data, err := os.ReadFile(filepath.Join(base, "resources", name))
		if err != nil {
			continue
		}
		return data, true
	}
	return nil, false
}
