package browserpreview

import (
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// FocusAddressBar schedules native address-bar focus for the active web tab
// (for example when WebView2 MoveFocusRequested or Ctrl+L/Alt+D hands focus
// back to the parent window).
func (b *Controller) FocusAddressBar() {
	if b == nil {
		return
	}
	t := b.current()
	if !browserWebTab(t) {
		return
	}
	t.pendingAddressFocus = true
	if b.parent != nil && !b.parent.IsDestroyed() {
		b.parent.Focus()
	}
	b.update()
}

func (b *Controller) handleHostFocusExit(_ mygo.FocusExitReason) {
	b.FocusAddressBar()
}

// observeAddress always records the current page for cancellation, but a
// redirect or a page-initiated navigation cannot replace a focused draft.
func (t *Tab) observeAddress(url string) {
	if url == "" || url == t.lastURL {
		return
	}
	t.lastURL = url
	if !t.addressFocused {
		t.Draft = url
	}
}

// handleAddressInput is local editing only. Neither focus nor Escape opens a
// URL, and the latter leaves keyboard focus on the adjacent Go control.
func (t *Tab) handleAddressInput(c *ui.Context, address, goButton ui.Element) (cancelled bool) {
	focusRequested := t.pendingAddressFocus || (c != nil && (c.Shortcut(ui.Cmd, ui.KeyL) || c.Shortcut(ui.Alt, ui.KeyD)))
	if focusRequested {
		t.pendingAddressFocus = false
		address.Focus()
		address.SetTextSelection(0, utf8.RuneCountInString(t.Draft))
		t.addressFocused = true
		return false
	}
	focused := address.Focused()
	composing := address.Composing()
	if focused && !t.addressFocused && !composing {
		address.SetTextSelection(0, utf8.RuneCountInString(t.Draft))
	}
	t.addressFocused = focused
	if !address.Shortcut(0, ui.KeyEscape) || composing {
		return false
	}
	t.Draft = t.lastURL
	if t.Draft == "" {
		t.Draft = t.resumeURL
	}
	goButton.Focus()
	t.addressFocused = false
	return true
}
