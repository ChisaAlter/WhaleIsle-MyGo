//go:build windows && (amd64 || arm64)

package windows

import (
	"syscall"
	"unsafe"

	"github.com/egoist/mygo/internal/platform"
)

func currentThreadDesktopName() string {
	objectName := func(handle uintptr) string {
		if handle == 0 {
			return ""
		}
		var buf [256]uint16
		var needed uint32
		ok, _, _ := procGetUserObjectInformationW.Call(
			handle, 2, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&needed)),
		)
		if ok == 0 {
			return ""
		}
		return syscall.UTF16ToString(buf[:])
	}
	winsta, _, _ := procGetProcessWindowStation.Call()
	desk, _, _ := procGetThreadDesktop.Call(uintptr(currentThreadID()))
	stationName := objectName(winsta)
	desktopName := objectName(desk)
	if stationName == "" || desktopName == "" {
		return ""
	}
	return stationName + `\` + desktopName
}

// AttachBrowserSeat binds this owned frameless child window to its parent's
// client coordinate system so SetBrowserSeatBounds converts logical DIPs to
// physical pixels in a single pass using the parent HWND's DPI and ClientToScreen
// origin. This eliminates the double DIP rounding and mixed-DPI origin drift of
// ContentBounds() -> toDIP -> SetBounds() -> toPx at 150% and multi-monitor DPI.
func (w *window) AttachBrowserSeat(parent platform.Window) bool {
	p, ok := parent.(*window)
	if !ok || p == nil || p.closed || p.hwnd == 0 || w.closed || w.hwnd == 0 {
		return false
	}
	w.browserSeatParent = p
	return true
}

// browserSeatScreenRect computes the physical screen rectangle for a
// parent-client-relative logical seat rect at parentDPI, clamped to the
// parent's physical client size so fractional scaling (e.g. 150% / 144 DPI)
// never overflows the parent frame by a rounded pixel.
func browserSeatScreenRect(origin point, parentClient rect, parentDPI int, seat platform.Rect) (x, y, width, height int32) {
	if parentDPI <= 0 {
		parentDPI = 96
	}
	clientW := max(int32(1), parentClient.Right-parentClient.Left)
	clientH := max(int32(1), parentClient.Bottom-parentClient.Top)
	localX := max(int32(0), min(toPx(seat.X, parentDPI), clientW-1))
	localY := max(int32(0), min(toPx(seat.Y, parentDPI), clientH-1))
	width = max(int32(1), min(toPx(seat.Width, parentDPI), clientW-localX))
	height = max(int32(1), min(toPx(seat.Height, parentDPI), clientH-localY))
	return origin.X + localX, origin.Y + localY, width, height
}

// SetBrowserSeatBounds positions the attached browser host window directly in
// physical screen pixels derived once from the parent HWND's client origin and DPI.
func (w *window) SetBrowserSeatBounds(r platform.Rect) bool {
	p := w.browserSeatParent
	if p == nil || p.closed || p.hwnd == 0 || w.closed || w.hwnd == 0 {
		return false
	}
	var client rect
	if ok, _, _ := procGetClientRect.Call(p.hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return false
	}
	var origin point
	if ok, _, _ := procClientToScreen.Call(p.hwnd, uintptr(unsafe.Pointer(&origin))); ok == 0 {
		return false
	}
	dpi := dpiOf(p.hwnd)
	x, y, width, height := browserSeatScreenRect(origin, client, dpi, r)
	procSetWindowPos.Call(w.hwnd, 0, uintptr(x), uintptr(y), uintptr(width), uintptr(height), swpNoZOrder|swpNoActivate)
	if w.controller != 0 {
		w.resizeWebView()
		comCall(w.controller, ctlNotifyParentWindowPositionChanged)
	}
	return true
}
