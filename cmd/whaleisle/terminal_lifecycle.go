package main

import (
	"context"
	"time"

	termui "whaleisle/internal/ui/terminal"
)

const terminalCloseTimeout = 3 * time.Second

// closeTerminalSessionsWait is a package seam so lifecycle tests can assert
// lock-free bounded teardown ordering without spawning native Ghostty PTYs.
var closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
	sessions.CloseWait(ctx)
}

// registerTerminalShutdownHooks attaches idempotent terminal teardown to both
// window-closed and app-quit callbacks so alternate exit paths cannot bypass it.
func registerTerminalShutdownHooks(onWindowClosed, onAppQuit func(func()) func(), state *mainState) {
	if state == nil {
		return
	}
	if onWindowClosed != nil {
		onWindowClosed(state.closeTerminal)
	}
	if onAppQuit != nil {
		onAppQuit(state.closeTerminal)
	}
}

// flushTerminalResizeLocked preserves the last visible grid before a drawer
// hide or workspace switch. The caller already holds mainState.mu, like the
// terminal session lifecycle. It never creates, restarts or closes a shell.
func (s *mainState) flushTerminalResizeLocked() {
	if s.terminalPanel != nil {
		s.terminalPanel.FlushResize()
	}
}
