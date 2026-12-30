package composer

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

const promptHistoryCapacity = 50

// promptHistoryState holds per-session prompt recall state on DraftState.
// Its zero value is inactive (live draft, cursor == -1), and it is never
// serialized into SaveDraft crash-recovery snapshots.
type promptHistoryState struct {
	local             []string
	active            bool
	cursor            int
	stashedText       string
	stashedReferences []draftReference
	appliedText       string
	appliedRevision   uint64
}

func (h *promptHistoryState) exit() {
	h.active = false
	h.cursor = 0
	h.stashedText = ""
	h.stashedReferences = nil
	h.appliedText = ""
	h.appliedRevision = 0
}

// RecordPromptHistory appends a sent prompt to the local 50-entry ring buffer
// (skipping whitespace-only inputs and consecutive duplicates) and resets any
// active history browsing cursor.
func (d *DraftState) RecordPromptHistory(text string) {
	if d == nil {
		return
	}
	d.promptHistory.exit()
	if strings.TrimSpace(text) == "" {
		return
	}
	if n := len(d.promptHistory.local); n > 0 && d.promptHistory.local[n-1] == text {
		return
	}
	d.promptHistory.local = append(d.promptHistory.local, text)
	if len(d.promptHistory.local) > promptHistoryCapacity {
		d.promptHistory.local = append([]string(nil), d.promptHistory.local[len(d.promptHistory.local)-promptHistoryCapacity:]...)
	}
}

// promptHistoryEntries merges loaded user text messages with the local sent
// ring buffer in reverse chronological order (index 0 = most recent), folding
// Host-echoed suffix-prefix overlaps, adjacent duplicates, and blank entries.
func (d *DraftState) promptHistoryEntries(messages []session.Message) []string {
	if d == nil {
		return nil
	}
	var loaded []string
	for _, msg := range messages {
		if msg.Kind != session.MessageKindText || msg.Role != "user" {
			continue
		}
		if strings.TrimSpace(msg.Body) == "" {
			continue
		}
		if len(loaded) > 0 && loaded[len(loaded)-1] == msg.Body {
			continue
		}
		loaded = append(loaded, msg.Body)
	}

	local := d.promptHistory.local
	overlap := 0
	maxOverlap := min(len(loaded), len(local))
	for k := maxOverlap; k > 0; k-- {
		match := true
		for i := 0; i < k; i++ {
			if loaded[len(loaded)-k+i] != local[i] {
				match = false
				break
			}
		}
		if match {
			overlap = k
			break
		}
	}

	combined := make([]string, 0, len(loaded)+len(local)-overlap)
	combined = append(combined, loaded...)
	for _, entry := range local[overlap:] {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		if len(combined) > 0 && combined[len(combined)-1] == entry {
			continue
		}
		combined = append(combined, entry)
	}
	if len(combined) == 0 {
		return nil
	}

	out := make([]string, 0, len(combined))
	for i := len(combined) - 1; i >= 0; i-- {
		if len(out) > 0 && out[len(out)-1] == combined[i] {
			continue
		}
		out = append(out, combined[i])
	}
	return out
}

func (d *DraftState) promptHistoryBrowsing() bool {
	return d != nil && d.promptHistory.active
}

func (d *DraftState) exitPromptHistory() {
	if d == nil {
		return
	}
	d.promptHistory.exit()
}

// syncPromptHistory detects any edit made to a recalled prompt (typing, IME,
// paste, undo/redo, chip edits, or external mutations) and automatically exits
// history browsing while keeping the edited content as the live draft.
func (d *DraftState) syncPromptHistory(messages []session.Message) {
	if d == nil || !d.promptHistory.active {
		return
	}
	if d.Text != d.promptHistory.appliedText {
		d.promptHistory.exit()
		return
	}
	if d.Client != nil && d.Client.Revision() != d.promptHistory.appliedRevision {
		d.promptHistory.exit()
		return
	}
	entries := d.promptHistoryEntries(messages)
	if len(entries) == 0 {
		d.promptHistory.exit()
		return
	}
	if d.promptHistory.cursor >= len(entries) {
		d.promptHistory.cursor = len(entries) - 1
	}
}

// PromptHistoryPosition returns the 1-based position (current, total) and
// whether the draft is currently browsing prompt history.
func (d *DraftState) PromptHistoryPosition(messages []session.Message) (current, total int, active bool) {
	if d == nil {
		return 0, 0, false
	}
	d.syncPromptHistory(messages)
	if !d.promptHistory.active {
		return 0, 0, false
	}
	entries := d.promptHistoryEntries(messages)
	if len(entries) == 0 {
		d.promptHistory.exit()
		return 0, 0, false
	}
	if d.promptHistory.cursor < 0 {
		d.promptHistory.cursor = 0
	} else if d.promptHistory.cursor >= len(entries) {
		d.promptHistory.cursor = len(entries) - 1
	}
	return d.promptHistory.cursor + 1, len(entries), true
}

func (d *DraftState) applyPromptHistoryText(text string, refs []draftReference, preserveRefs bool) {
	d.Text = text
	c := d.Client
	if c == nil {
		return
	}
	if c.Draft != nil {
		*c.Draft = text
	}
	if c.lastText != text {
		c.revision++
	}
	c.lastText = text
	if preserveRefs {
		c.references = append(c.references[:0], refs...)
	} else {
		c.references = draftReferences(text)
	}
	c.cancelComposition()
	c.typingUndoAt = time.Time{}
	end := ui.UTF16Len(text)
	c.selection = ui.TextInputSelection{Range: ui.TextInputRange{Start: end, End: end}}
	c.shape()
	c.revealCaret = true
	c.revealCaretInViewport()
}

func (d *DraftState) stepPromptHistory(messages []session.Message, older bool) bool {
	if d == nil {
		return false
	}
	d.syncPromptHistory(messages)
	entries := d.promptHistoryEntries(messages)
	if older {
		if len(entries) == 0 {
			return false
		}
		if !d.promptHistory.active {
			if d.Client != nil {
				d.Client.Sync()
				d.promptHistory.stashedReferences = append([]draftReference(nil), d.Client.references...)
			} else {
				d.promptHistory.stashedReferences = nil
			}
			d.promptHistory.stashedText = d.Text
			d.promptHistory.active = true
			d.promptHistory.cursor = 0
		} else if d.promptHistory.cursor < len(entries)-1 {
			d.promptHistory.cursor++
		} else {
			return true
		}
		target := entries[d.promptHistory.cursor]
		d.applyPromptHistoryText(target, nil, false)
		d.promptHistory.appliedText = d.Text
		if d.Client != nil {
			d.promptHistory.appliedRevision = d.Client.Revision()
		}
		return true
	}

	if !d.promptHistory.active {
		return false
	}
	if d.promptHistory.cursor > 0 && len(entries) > 0 {
		d.promptHistory.cursor--
		if d.promptHistory.cursor >= len(entries) {
			d.promptHistory.cursor = len(entries) - 1
		}
		target := entries[d.promptHistory.cursor]
		d.applyPromptHistoryText(target, nil, false)
		d.promptHistory.appliedText = d.Text
		if d.Client != nil {
			d.promptHistory.appliedRevision = d.Client.Revision()
		}
		return true
	}
	return d.RestorePromptHistoryDraft()
}

// RestorePromptHistoryDraft exits history browsing and losslessly restores the
// stashed live draft text and inline @ references.
func (d *DraftState) RestorePromptHistoryDraft() bool {
	if d == nil || !d.promptHistory.active {
		return false
	}
	text := d.promptHistory.stashedText
	refs := append([]draftReference(nil), d.promptHistory.stashedReferences...)
	d.promptHistory.exit()
	d.applyPromptHistoryText(text, refs, true)
	return true
}

// handlePromptHistoryKey arbitrates Up/Down prompt history recall strictly after
// IME composition, native command popups, suggestion menus, message re-edit
// protection, and multiline internal line navigation.
func handlePromptHistoryKey(client *DraftClient, m Model, ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown || ev.Mods != 0 || client == nil || m.State == nil {
		return false
	}
	if ev.Key != ui.KeyUp && ev.Key != ui.KeyDown {
		return false
	}
	if client.composing() {
		return false
	}
	if m.State.ModelCommand.Visible(m.Snapshot.SelectedID) || m.State.PermissionCommand.Visible(m.Snapshot.SelectedID) {
		return false
	}
	if m.State.EditSeq > 0 || (!m.Child && m.Editing) {
		return false
	}
	m.State.syncPromptHistory(m.Snapshot.Messages)
	client.ensure()
	if client.layout == nil {
		client.shape()
	}
	sel := client.Selection()
	if sel.Range.Start != sel.Range.End {
		return false
	}
	b := client.visualCaret(sel.Caret())
	if ev.Key == ui.KeyUp {
		if b.Y-client.lineHeight() >= 0 {
			return false
		}
		return m.State.stepPromptHistory(m.Snapshot.Messages, true)
	}
	if b.Y+client.lineHeight() < client.visualHeight() {
		return false
	}
	if !m.State.promptHistoryBrowsing() {
		return false
	}
	return m.State.stepPromptHistory(m.Snapshot.Messages, false)
}

func paintPromptHistoryIndicator(c *ui.Context, d *DraftState, messages []session.Message, disabled bool) {
	if d == nil {
		return
	}
	current, total, active := d.PromptHistoryPosition(messages)
	if !active {
		return
	}
	t := design.For(c)
	ui.Row(c.Key("composer-prompt-history")).Gap(design.Sp(1.5)).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, FormatPromptHistoryCounter(current, total)).
			Font(theme.RenderPreferences().Code.Family).
			FontSize(design.TextXS.Size).
			SingleLine().
			TextColor(t.MutedForeground)
		if coss.Button(c, PromptHistoryRestoreLabel(), coss.ButtonOptions{
			Variant:  coss.ButtonGhost,
			Size:     coss.ButtonXS,
			Disabled: disabled,
		}).Radius(design.RadiusSM).Clicked() {
			if d.RestorePromptHistoryDraft() {
				d.EditFocus = true
			}
		}
	})
}

// FormatPromptHistoryCounter formats the localized history position label.
func FormatPromptHistoryCounter(current, total int) string {
	return FormatConversationLocale("composer.history.counter", map[string]string{
		"current": fmt.Sprintf("%d", current),
		"total":   fmt.Sprintf("%d", total),
	})
}

// PromptHistoryRestoreLabel returns the localized restore-draft button label.
func PromptHistoryRestoreLabel() string {
	return ConversationLocaleText("composer.history.restore")
}
