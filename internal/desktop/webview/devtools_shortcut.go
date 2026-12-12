package webview

import (
	"sync"

	"github.com/egoist/mygo"
)

// DevToolsShortcutAllowed mirrors reference/electron/src/main/devtools-shortcut.js:16-19:
// development builds always allow the chord; packaged builds only when the user
// turned on the openDevTools setting.
func DevToolsShortcutAllowed(packaged, openDevTools bool) bool {
	return !packaged || openDevTools
}

// IsDevToolsToggle matches reference/electron/src/main/devtools-shortcut.js:22-32:
// Ctrl+Shift+I (Windows/Linux) or Cmd+Alt+I (macOS), key press only, with no
// other modifier held.
func IsDevToolsToggle(in mygo.KeyInput) bool {
	if !in.Down || in.Key != "i" {
		return false
	}
	ctrlShift := in.Control && in.Shift && !in.Meta && !in.Alt
	metaAlt := in.Meta && in.Alt && !in.Control && !in.Shift
	return ctrlShift || metaAlt
}

// devToolsShortcutAllowed reports whether the chord may act in this process. The
// shell replaces it with its own openDevTools setting (SetDevToolsShortcutAllowed).
var devToolsShortcutAllowed = func() bool { return DevToolsShortcutAllowed(mygo.App.IsPackaged(), false) }

// SetDevToolsShortcutAllowed lets the shell apply its configuration; nil keeps
// the default (development always allowed, packaged builds never).
func SetDevToolsShortcutAllowed(fn func() bool) {
	if fn == nil {
		return
	}
	devToolsShortcutAllowed = fn
	// Pages that already exist must follow the setting too: their WebView2
	// AreDevToolsEnabled is what the built-in Ctrl+Shift+I accelerator checks.
	applyDevToolsGate()
}

// IsAddressFocusShortcut matches Ctrl+L / Cmd+L / Alt+D (key press only) so
// keyboard users inside an embedded web page can jump directly back to the
// native address bar.
func IsAddressFocusShortcut(in mygo.KeyInput) bool {
	if !in.Down {
		return false
	}
	if in.Key == "l" && !in.Shift && !in.Alt {
		return (in.Control && !in.Meta) || (in.Meta && !in.Control)
	}
	if in.Key == "d" && in.Alt && !in.Control && !in.Meta && !in.Shift {
		return true
	}
	return false
}

// installDevToolsShortcut gives one page the window-scoped chords: devtools
// toggle (when allowed) and browser address-bar focus handoff (Ctrl+L/Alt+D).
// Both share Page.OnBeforeInput so installing one never overwrites the other.
func (h *Host) installDevToolsShortcut(pg *mygo.Page) {
	if h == nil || pg == nil {
		return
	}
	allowDevTools := devToolsShortcutAllowed()
	hasFocusExit := h.onFocusExit != nil
	if !allowDevTools && !hasFocusExit {
		return
	}
	h.devToolsMu.Lock()
	if h.devToolsShortcutPage == pg {
		h.devToolsMu.Unlock()
		return
	}
	h.devToolsShortcutPage = pg
	h.devToolsMu.Unlock()
	pg.OnBeforeInput(func(in mygo.KeyInput) bool {
		if hasFocusExit && IsAddressFocusShortcut(in) {
			if h.parent != nil && !h.parent.IsDestroyed() {
				h.parent.Focus()
			}
			h.onFocusExit(mygo.FocusExitProgrammatic)
			return true
		}
		if !allowDevTools || !IsDevToolsToggle(in) {
			return false
		}
		h.devToolsMu.Lock()
		open := h.devToolsOpen
		h.devToolsOpen = !open
		h.devToolsMu.Unlock()
		if open {
			pg.CloseDevTools()
		} else {
			pg.OpenDevTools()
		}
		return true
	})
}

func (h *Host) installFocusExitHandler(pg *mygo.Page) {
	if h == nil || pg == nil || h.onFocusExit == nil {
		return
	}
	onExit := h.onFocusExit
	parent := h.parent
	pg.OnFocusExit(func(reason mygo.FocusExitReason) {
		if parent != nil && !parent.IsDestroyed() {
			parent.Focus()
		}
		onExit(reason)
	})
}

func (h *Host) trackDevToolsPage(pg *mygo.Page) {
	if h == nil || pg == nil {
		return
	}
	h.devToolsMu.Lock()
	prev := h.devToolsTracked
	if prev != pg {
		h.devToolsTracked = pg
	} else {
		prev = nil
	}
	h.devToolsMu.Unlock()
	if prev != nil {
		unregisterDevToolsPage(prev)
	}
	registerDevToolsPage(pg)
}

// devToolsPage is the runtime inspector switch a page exposes.
type devToolsPage interface {
	SetDevToolsEnabled(enabled bool) bool
}

var (
	devToolsMu    sync.Mutex
	devToolsPages []devToolsPage
)

// registerDevToolsPage applies the current gate to pg and keeps it in the list
// once so a later setting change reaches pages that already exist.
func registerDevToolsPage(pg devToolsPage) {
	if pg == nil {
		return
	}
	allowed := devToolsShortcutAllowed()
	pg.SetDevToolsEnabled(allowed)
	devToolsMu.Lock()
	for _, existing := range devToolsPages {
		if existing == pg {
			devToolsMu.Unlock()
			return
		}
	}
	devToolsPages = append(devToolsPages, pg)
	devToolsMu.Unlock()
}

// unregisterDevToolsPage removes a closed or replaced page from devToolsPages.
func unregisterDevToolsPage(pg devToolsPage) {
	if pg == nil {
		return
	}
	devToolsMu.Lock()
	for i, existing := range devToolsPages {
		if existing == pg {
			copy(devToolsPages[i:], devToolsPages[i+1:])
			devToolsPages[len(devToolsPages)-1] = nil
			devToolsPages = devToolsPages[:len(devToolsPages)-1]
			break
		}
	}
	devToolsMu.Unlock()
}

// applyDevToolsGate pushes the current gate to every registered page.
func applyDevToolsGate() {
	allowed := devToolsShortcutAllowed()
	devToolsMu.Lock()
	pages := append([]devToolsPage(nil), devToolsPages...)
	devToolsMu.Unlock()
	for _, pg := range pages {
		pg.SetDevToolsEnabled(allowed)
	}
}
