package interaction

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/interaction"
)

// Only the explicitly focused approval body and its buttons install this
// handler. Editors, terminal/web guests and modal focus keep their own keys.
// The state and node identity belong to the request, never its list position.
type approvalKeys struct{ composing, compositionEnded bool }

func approvalHandler(keys *approvalKeys, pending interaction.Pending, store CardStore, button bool) func(ui.InputEvent) bool {
	return func(ev ui.InputEvent) bool {
		return keys.handle(ev, pending, button, func() interaction.ViewState { return store.SnapshotForAgent(pending.AgentID) }, store.ResolveAllow, store.ResolveDeny)
	}
}

func (s *approvalKeys) observe(ev ui.InputEvent) {
	switch ev.Kind {
	case ui.InputBlur:
		*s = approvalKeys{}
	case ui.InputCompose:
		s.composing = ev.Text != ""
		s.compositionEnded = !s.composing
	case ui.InputText:
		if s.composing {
			s.composing, s.compositionEnded = false, true
		}
	case ui.InputKeyUp:
		s.compositionEnded = false
	}
}

func (s *approvalKeys) suppressesActivation(ev ui.InputEvent) bool {
	return ev.Repeat || ev.ShortcutBlocked || s.composing || s.compositionEnded
}

func (s *approvalKeys) planAction(ev ui.InputEvent) bool {
	s.observe(ev)
	return ev.Kind == ui.InputKeyDown && ev.Mods == 0 && (ev.Key == ui.KeyEnter || ev.Key == ui.KeySpace) && s.suppressesActivation(ev)
}

func (s *approvalKeys) handle(ev ui.InputEvent, pending interaction.Pending, button bool, snapshot func() interaction.ViewState, allow, deny func(string)) bool {
	s.observe(ev)
	if ev.Kind != ui.InputKeyDown || ev.Mods != 0 {
		return false
	}
	buttonActivation := button && (ev.Key == ui.KeyEnter || ev.Key == ui.KeySpace)
	if ev.Key != ui.KeyEnter && ev.Key != ui.KeyEscape && !buttonActivation {
		return false
	}
	if s.suppressesActivation(ev) {
		return true
	}
	// Once composition is over, keep the native activation of a focused
	// action. Enter on Deny, Copy or Retry must not be reinterpreted as Allow.
	if buttonActivation {
		return false
	}
	if pending.Event != interaction.EventApproval || pending.EventID == "" || pending.AgentID == "" {
		return true
	}
	if approvalAwaitsDecision(pending, snapshot()) {
		if ev.Key == ui.KeyEnter {
			allow(pending.EventID)
		} else {
			deny(pending.EventID)
		}
	}
	return true
}

// Pointer and keyboard input can both arrive after the frame that showed
// fresh choices. A delivery failure leaves only a retry of the stored choice.
func approvalAwaitsDecision(p interaction.Pending, live interaction.ViewState) bool {
	if p.Event != interaction.EventApproval || p.EventID == "" || p.AgentID == "" {
		return false
	}
	for _, current := range live.Pending {
		if current.EventID == p.EventID && current.AgentID == p.AgentID && current.Event == interaction.EventApproval {
			return !current.Sending && current.Error == nil && !current.Continued
		}
	}
	return false
}

// Page shortcuts use the previously rendered target so a queued key cannot
// approve a replacement request or another session during a view change.
func approvalPageShortcuts(c *ui.Context, previous *interaction.Pending, view interaction.ViewState, snapshot func() interaction.ViewState, allow, deny func(string)) {
	var current interaction.Pending
	for _, pending := range view.Pending {
		if pending.Event == interaction.EventApproval {
			current = pending
			break
		}
	}
	if current.EventID != "" {
		for _, key := range []ui.Key{ui.KeyEnter, ui.KeyEscape} {
			if c.PageShortcut(0, key) && previous.EventID == current.EventID && previous.AgentID == current.AgentID {
				var keys approvalKeys
				keys.handle(ui.InputEvent{Kind: ui.InputKeyDown, Key: key}, *previous, false, snapshot, allow, deny)
			}
		}
	}
	*previous = current
}
