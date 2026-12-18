package frame

import termui "whaleisle/internal/ui/terminal"

func hostTerminalKeyboardFocused(h *termui.HostState) bool {
	if h == nil {
		return false
	}
	_, target := h.FocusedOccurrence()
	return target != nil
}

func leaveTerminalFocus(m *Model) {
	if m == nil {
		return
	}
	if m.Terminal != nil && m.Terminal.LeaveFocus() {
		return
	}
	if m.HostTerminalUI == nil {
		return
	}
	key, target := m.HostTerminalUI.FocusedOccurrence()
	if target == nil {
		return
	}
	if key == "" {
		target.LeaveKeyboardFocus()
	} else {
		if m.Sizes == nil || m.Sizes.Workspace == nil || m.Sizes.Workspace.Root.find(key) == nil {
			return
		}
		m.Sizes.Workspace.chromeFocusPending = key
	}
	if c := m.invalidate; c != nil {
		c()
	}
}
