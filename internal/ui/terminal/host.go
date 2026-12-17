package terminal

import (
	"fmt"
	"whaleisle/internal/errcopy"

	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/hostterminal"
	"whaleisle/internal/ui/theme"
)

func HostTitle() string { return terminalLabel("Host 终端", "Host terminal") }

// HostState owns only the native renderer. Host process and hold ownership live
// in the Store, independently of this view or the local PTY drawer.
// All HostState methods run on the UI thread.
type HostState struct {
	occurrences          map[string]*HostState
	terminal             *myterm.Terminal
	attachment           *hostterminal.Attachment
	closeTarget          string
	confirmClose         bool
	manageOpen           bool
	renderError          string
	selectionNotice      string
	find                 terminalFindState
	focused              bool
	focusTerminalPending bool
	focusBinding         *string
	focusValue           string
}

func (h *HostState) drop() {
	if h.terminal != nil {
		_ = h.terminal.Close()
	}
	h.terminal = nil
	h.attachment = nil
	h.renderError = ""
	h.selectionNotice = ""
	h.find.reset(nil)
	h.focused = false
	h.focusTerminalPending = false
	if h.focusBinding != nil && *h.focusBinding == h.focusBindValue() {
		*h.focusBinding = ""
	}
}

// OpenFind opens and focuses the inline find bar for this Host terminal.
func (h *HostState) OpenFind() {
	if h == nil || h.terminal == nil {
		return
	}
	h.find.openBar()
}

// FindTarget returns the HostState (this state or one of its pane occurrences)
// that currently holds focus or has an open find bar.
func (h *HostState) FindTarget() *HostState {
	if h == nil {
		return nil
	}
	if h.terminal != nil && h.focused {
		return h
	}
	for _, child := range h.occurrences {
		if target := child.FindTarget(); target != nil && target.focused {
			return target
		}
	}
	if h.terminal != nil && h.find.open {
		return h
	}
	for _, child := range h.occurrences {
		if target := child.FindTarget(); target != nil {
			return target
		}
	}
	return nil
}

// CanFind reports whether any active Host terminal view holds focus or has an
// open inline find bar.
func (h *HostState) CanFind() bool {
	return h.FindTarget() != nil
}
func (h *HostState) Observe(store *hostterminal.Store, session string, visible bool) {
	if store == nil {
		return
	}
	store.Show(session, visible)
	if !visible {
		h.hideOccurrences(store, nil)
		h.drop()
		h.confirmClose = false
		h.manageOpen = false
		h.closeTarget = ""
	}
}

// HostView offers list/create/connect/close actions. Only StartFresh, carried
// from an explicit new-tab action, creates on mount; ordinary recovery does not.
// Options.Conn prevents a local PTY fallback.
func HostView(c *ui.Context, h *HostState, store *hostterminal.Store, session, themeID string, dark bool, actionOptions ...HostActions) {
	var actions HostActions
	if len(actionOptions) > 0 {
		actions = actionOptions[0]
	}
	if h == nil || store == nil {
		return
	}
	h.Observe(store, session, true)
	v := store.Snapshot(session).Value
	if actions.StartFresh != nil && *actions.StartFresh && store.StartFresh(v.Owner, session) {
		*actions.StartFresh = false
		v = store.Snapshot(session).Value
	}
	colors := theme.Resolve(themeID).ActiveFor(c, dark)
	target := fmt.Sprintf("%d:%s:%s", v.Owner, session, v.ActiveID)
	if target != h.closeTarget {
		h.closeTarget = target
		h.confirmClose = false
	}
	if h.attachment != v.Attachment {
		h.drop()
		h.attachment = v.Attachment
	}
	if v.Render != nil && v.Attachment != nil {
		r := v.Render
		if r.Snapshot && h.terminal == nil {
			if err := prepareNativeRuntime(); err != nil {
				h.renderError = errcopy.Sentence(err)
				store.RenderFailed(v.Attachment, err)
			} else {
				scrollback := -1
				if v.Environment.Scrollback > 0 {
					scrollback = min(20<<20, v.Environment.Scrollback*max(80, v.Environment.MaxCols)*4)
				}
				themed := terminalTheme(colors, dark)
				copyOwner, copyID, copyAttachment := v.Owner, v.ActiveID, v.Attachment
				opts := myterm.Options{Conn: v.Attachment, ReadOnly: true, CanCopy: func() bool { return store.CanCopySelection(copyOwner, session, copyID, copyAttachment) }, Theme: themed, DarkTheme: themed, Scrollback: scrollback, Font: terminalFont(theme.RenderPreferences().Terminal), Transparent: true}
				opts.LinkAt = TargetAt
				opts.OnLinkActivate = func(target string) bool {
					if !store.CanCopySelection(copyOwner, session, copyID, copyAttachment) {
						h.selectionNotice = "Terminal target is no longer available"
						return true
					}
					if actions.OpenTarget == nil {
						h.selectionNotice = terminalLabel("此终端没有可用的打开方式。", "Nothing is set up to open terminal targets here.")
						return true
					}
					if err := actions.OpenTarget(target, store.Snapshot(session).Value.Info.Cwd); err != nil {
						h.selectionNotice = errcopy.Sentence(err)
					} else {
						h.selectionNotice = ""
					}
					return true
				}
				var err error
				h.terminal, err = myterm.New(opts)
				if err != nil {
					h.renderError = errcopy.Sentence(err)
					store.RenderFailed(v.Attachment, err)
				}
			}
		}
		if h.terminal != nil {
			h.terminal.SetReadOnly(!v.Writable)
			if r.Snapshot {
				h.terminal.Resize(r.Cols, r.Rows)
			}
			h.terminal.Feed([]byte(r.Data))
			store.Acknowledge(v.Attachment, r.Revision)
		}
		v = store.Snapshot(session).Value
	}
	hostSurface(c, h, store, session, colors, v, actions)
}

func (h *HostState) focusBindingField() *string {
	if h.focusBinding == nil {
		focused := ""
		h.focusBinding = &focused
	}
	return h.focusBinding
}

func (h *HostState) focusBindValue() string {
	if h.focusValue != "" {
		return h.focusValue
	}
	return "host:root"
}

// LeaveKeyboardFocus clears keyboard focus from a root Host terminal on the
// next frame. Workspace occurrences focus their pane chip instead.
func (h *HostState) LeaveKeyboardFocus() bool {
	if h == nil || h.terminal == nil || !h.focused {
		return false
	}
	*h.focusBindingField() = ""
	return true
}

// ScrollPrompt scrolls the focused Host terminal occurrence to its previous
// or next shell command prompt. It reports whether a focused terminal exists.
func (h *HostState) ScrollPrompt(previous bool) bool {
	_, target := h.FocusedOccurrence()
	if target == nil || target.terminal == nil {
		return false
	}
	target.terminal.ScrollToPrompt(previous)
	return true
}

// FocusedOccurrence returns the occurrence key whose terminal owns keyboard focus.
// The root surface has the empty key.
func (h *HostState) FocusedOccurrence() (string, *HostState) {
	if h == nil {
		return "", nil
	}
	if h.terminal != nil && h.focused {
		return "", h
	}
	for key, child := range h.occurrences {
		if child != nil && child.terminal != nil && child.focused {
			return key, child
		}
	}
	return "", nil
}
