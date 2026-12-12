package browserpreview

import (
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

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
func (t *Tab) handleAddressInput(address, goButton ui.Element) (cancelled bool) {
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
