package main

import (
	"context"
	"sync"
	"time"

	termui "whaleisle/internal/ui/terminal"
)

const terminalCloseTimeout = 3 * time.Second

// terminalDetachMainTimeout bounds the UI-thread detach step so an unresponsive
// UI thread can never block application exit.
var terminalDetachMainTimeout = 500 * time.Millisecond

// closeTerminalSessionsWait is a package seam so lifecycle tests can assert
// lock-free bounded teardown ordering without spawning native Ghostty PTYs.
var closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
	sessions.CloseWait(ctx)
}

func (s *mainState) detachTerminalSessionsOnMain() *termui.Sessions {
	s.mu.Lock()
	detached := s.terminalSessions.Detach()
	s.terminalPanel = nil
	s.terminalShellsNote = ""
	s.mu.Unlock()
	if detached != nil {
		detached.DetachTerminals()
	}
	return detached
}

func (s *mainState) detachTerminalSessionsViaMain() *termui.Sessions {
	var (
		detached *termui.Sessions
		once     sync.Once
	)
	runDetach := func() {
		once.Do(func() {
			detached = s.detachTerminalSessionsOnMain()
		})
	}
	dispatch := runOnMain
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatch(runDetach)
	}()
	timer := time.NewTimer(terminalDetachMainTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
	runDetach()
	return detached
}

func (s *mainState) closeTerminal() {
	s.mu.Lock()
	hasTerminal := s.terminalPanel != nil || s.terminalSessions.HasPanels() || s.terminalShellsNote != ""
	s.mu.Unlock()
	if !hasTerminal {
		return
	}
	detached := s.detachTerminalSessionsViaMain()
	if detached == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), terminalCloseTimeout)
	defer cancel()
	closeTerminalSessionsWait(ctx, detached)
}

func (s *mainState) closeTerminalOnMain() {
	detached := s.detachTerminalSessionsOnMain()
	if detached == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), terminalCloseTimeout)
	defer cancel()
	closeTerminalSessionsWait(ctx, detached)
}

// registerTerminalShutdownHooks attaches idempotent terminal teardown to both
// window-closed and app-quit callbacks so alternate exit paths cannot bypass it.
// Both hooks run on the main thread, so they use the direct main-thread path.
func registerTerminalShutdownHooks(onWindowClosed, onAppQuit func(func()) func(), state *mainState) {
	if state == nil {
		return
	}
	if onWindowClosed != nil {
		onWindowClosed(state.closeTerminalOnMain)
	}
	if onAppQuit != nil {
		onAppQuit(state.closeTerminalOnMain)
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
