//go:build windows && (amd64 || arm64)

package windows

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func TestBrowserSeatScreenRectScalesOnceAt150PercentAndMixedOrigin(t *testing.T) {
	// Secondary monitor to the left of primary at 150% DPI (144): negative physical X.
	origin := point{X: -1920, Y: 100}
	parentClient := rect{Left: 0, Top: 0, Right: 1500, Bottom: 1080} // 1000x720 DIP @ 150%
	seat := platform.Rect{X: 360, Y: 68, Width: 640, Height: 652}

	x, y, w, h := browserSeatScreenRect(origin, parentClient, 144, seat)
	if x != -1920+540 || y != 100+102 || w != 960 || h != 978 {
		t.Fatalf("150%% seat rect = (%d,%d,%d,%d), want (-1380,202,960,978)", x, y, w, h)
	}

	// Oversized logical seat is clamped strictly inside parent physical client area.
	_, _, cw, ch := browserSeatScreenRect(origin, parentClient, 144, platform.Rect{X: 990, Y: 710, Width: 500, Height: 500})
	if cw != 15 || ch != 15 {
		t.Fatalf("clamped seat size = (%d,%d), want (15,15)", cw, ch)
	}
}

type seatTestHandler struct {
	previewNativeWindow
	loadFailed string
}

func (h *seatTestHandler) LoadFailed(_ string, _ int, description string) {
	h.loadFailed = description
}

func TestWebViewControllerInvalidArgIsTerminalWithDiagnostics(t *testing.T) {
	if !isTerminalWebViewControllerHR(eInvalidArg) {
		t.Fatal("E_INVALIDARG (0x80070057) must terminate without retries")
	}
	if !isTerminalWebViewControllerHR(errorInvalidState) {
		t.Fatal("ERROR_INVALID_STATE must remain terminal")
	}
	if isTerminalWebViewControllerHR(0x800700AA) { // ERROR_BUSY
		t.Fatal("transient ERROR_BUSY must remain retryable")
	}

	h := &seatTestHandler{}
	w := &window{h: h, opts: &platform.WindowOptions{BrowserProfile: true}}
	w.LoadURL("http://127.0.0.1:12345/alpha")
	w.creationFailed(eInvalidArg)
	if w.webViewFails != 1 {
		t.Fatalf("webViewFails = %d, want 1 (no retry timer)", w.webViewFails)
	}
	if w.webViewErr == nil || !strings.Contains(w.webViewErr.Error(), "0x80070057") || !strings.Contains(w.webViewErr.Error(), "desktop=") {
		t.Fatalf("missing E_INVALIDARG diagnostics: %v", w.webViewErr)
	}
	if h.loadFailed == "" || !strings.Contains(h.loadFailed, "0x80070057") {
		t.Fatalf("pending LoadURL did not receive LoadFailed callback: %q", h.loadFailed)
	}
}

func TestDefaultLoadURLAndLoadHTMLFailPendingOnWebViewError(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*window)
	}{
		{"default LoadURL", func(w *window) { w.LoadURL("http://127.0.0.1:12345/session") }},
		{"LoadHTML", func(w *window) { w.LoadHTML("<p>hi</p>", "http://127.0.0.1:12345/doc") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &seatTestHandler{}
			w := &window{h: h, opts: &platform.WindowOptions{}}
			tc.call(w)
			w.webViewFailed(errors.New("simulated controller error"))
			if h.loadFailed == "" || !strings.Contains(h.loadFailed, "simulated controller error") {
				t.Fatalf("%s did not propagate webViewFailed to LoadFailed, got %q", tc.name, h.loadFailed)
			}
		})
	}
}

func TestNormalizeFocusExitReason(t *testing.T) {
	for _, tc := range []struct {
		raw  int32
		want platform.FocusExitReason
		ok   bool
	}{
		{0, platform.FocusExitProgrammatic, true},
		{1, platform.FocusExitNext, true},
		{2, platform.FocusExitPrevious, true},
		{99, 0, false},
		{-1, 0, false},
	} {
		got, ok := normalizeFocusExitReason(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("normalizeFocusExitReason(%d) = (%v,%v), want (%v,%v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestFocusContentMovesKeyboardFocusToNativeSurface(t *testing.T) {
	prev := setKeyboardFocus
	defer func() { setKeyboardFocus = prev }()

	var focused []uintptr
	setKeyboardFocus = func(hwnd uintptr) { focused = append(focused, hwnd) }

	w := &window{surface: &surface{hwnd: 0x1234}}
	w.focusContent()
	if len(focused) != 1 || focused[0] != 0x1234 {
		t.Fatalf("focusContent() focused=%#x, want [0x1234]", focused)
	}

	// A window without a native surface must not call setKeyboardFocus.
	focused = nil
	(&window{}).focusContent()
	if len(focused) != 0 {
		t.Fatalf("focusContent() on non-surface window focused=%#x, want empty", focused)
	}
}
