package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	termui "whaleisle/internal/ui/terminal"
)

func seedActiveTerminalSession(s *mainState, root string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.terminalSessions.Get(root, false)
	s.terminalPanel = p
	s.terminalShellsNote = "active"
}

func TestCloseTerminalDetachesUnderLockReleasesLockBeforeWaitAndIsIdempotent(t *testing.T) {
	orig := closeTerminalSessionsWait
	t.Cleanup(func() { closeTerminalSessionsWait = orig })

	s := &mainState{}
	seedActiveTerminalSession(s, t.TempDir())

	var calls atomic.Int32
	var lockHeldDuringWait atomic.Bool
	var hasBoundedDeadline atomic.Bool

	closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
		calls.Add(1)
		if !s.mu.TryLock() {
			lockHeldDuringWait.Store(true)
		} else {
			s.mu.Unlock()
		}
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining > 0 && remaining <= terminalCloseTimeout+100*time.Millisecond {
				hasBoundedDeadline.Store(true)
			}
		}
	}

	s.closeTerminal()
	if calls.Load() != 1 {
		t.Fatalf("closeTerminalSessionsWait calls = %d, want 1", calls.Load())
	}
	if lockHeldDuringWait.Load() {
		t.Fatal("mainState.mu was held while waiting for terminal CloseWait")
	}
	if !hasBoundedDeadline.Load() {
		t.Fatal("closeTerminal did not pass a bounded 3-second context deadline")
	}
	s.mu.Lock()
	panelNil := s.terminalPanel == nil
	noteEmpty := s.terminalShellsNote == ""
	s.mu.Unlock()
	if !panelNil || !noteEmpty {
		t.Fatalf("closeTerminal did not clear panel/note: panelNil=%v noteEmpty=%v", panelNil, noteEmpty)
	}

	// Second call must be idempotent and skip CloseWait.
	s.closeTerminal()
	if calls.Load() != 1 {
		t.Fatalf("repeated closeTerminal calls = %d, want 1", calls.Load())
	}
}

func TestFinalizeQuitAndTaskProtectedResourcesWaitForTerminalTeardown(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	orig := closeTerminalSessionsWait
	t.Cleanup(func() { closeTerminalSessionsWait = orig })

	t.Run("finalizeQuit waits for terminal teardown before marking cleanup finished", func(t *testing.T) {
		s := &mainState{}
		seedActiveTerminalSession(s, t.TempDir())

		started := make(chan struct{})
		release := make(chan struct{})
		closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
			close(started)
			<-release
		}

		done := make(chan struct{})
		go func() {
			s.finalizeQuit(nil)
			close(done)
		}()

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("finalizeQuit did not invoke bounded terminal teardown")
		}

		s.mu.Lock()
		finishedEarly := s.quitCleanupFinished
		s.mu.Unlock()
		if finishedEarly {
			t.Fatal("quitCleanupFinished became true before terminal teardown completed")
		}

		close(release)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("finalizeQuit did not finish after terminal teardown released")
		}

		s.mu.Lock()
		finished := s.quitCleanupFinished
		s.mu.Unlock()
		if !finished {
			t.Fatal("quitCleanupFinished was not set after finalizeQuit completed")
		}
	})

	t.Run("closeTaskProtectedResources waits for terminal teardown", func(t *testing.T) {
		s := &mainState{}
		seedActiveTerminalSession(s, t.TempDir())

		var finishedTeardown atomic.Bool
		closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
			time.Sleep(30 * time.Millisecond)
			finishedTeardown.Store(true)
		}

		if err := s.closeTaskProtectedResources(); err != nil {
			t.Fatalf("closeTaskProtectedResources error = %v", err)
		}
		if !finishedTeardown.Load() {
			t.Fatal("closeTaskProtectedResources returned before terminal teardown finished")
		}
	})

	t.Run("staged update handoff waits for terminal teardown before StartStaged", func(t *testing.T) {
		s := &mainState{}
		seedActiveTerminalSession(s, t.TempDir())

		var events []string
		closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
			time.Sleep(25 * time.Millisecond)
			events = append(events, "terminal-closed")
		}

		ok := runExternalHandoff(externalHandoff{
			protect:      func(commit func() error) bool { return commit() == nil },
			finalize:     func() { s.finalizeQuit(nil) },
			clearOverlay: func() { s.clearClosingOverlay(nil) },
			quit:         func() { events = append(events, "app-quit") },
			preflight:    func() error { events = append(events, "preflight"); return nil },
			start: func() error {
				events = append(events, "start-staged")
				return nil
			},
		})
		if !ok {
			t.Fatal("expected staged update handoff to succeed")
		}
		want := []string{"preflight", "terminal-closed", "start-staged", "app-quit"}
		if len(events) != len(want) {
			t.Fatalf("handoff events = %v, want %v", events, want)
		}
		for i := range want {
			if events[i] != want[i] {
				t.Fatalf("handoff events = %v, want %v", events, want)
			}
		}
	})
}

func TestTerminalShutdownHooksWireWindowClosedAndAppQuitIdempotently(t *testing.T) {
	orig := closeTerminalSessionsWait
	t.Cleanup(func() { closeTerminalSessionsWait = orig })

	s := &mainState{}
	seedActiveTerminalSession(s, t.TempDir())

	var closeCalls atomic.Int32
	closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
		closeCalls.Add(1)
	}

	var onClosedCallbacks []func()
	var onQuitCallbacks []func()
	registerTerminalShutdownHooks(
		func(fn func()) func() { onClosedCallbacks = append(onClosedCallbacks, fn); return func() {} },
		func(fn func()) func() { onQuitCallbacks = append(onQuitCallbacks, fn); return func() {} },
		s,
	)

	if len(onClosedCallbacks) != 1 || len(onQuitCallbacks) != 1 {
		t.Fatalf("hooks registered onClosed=%d onQuit=%d, want 1/1", len(onClosedCallbacks), len(onQuitCallbacks))
	}

	// Simulate window close followed by app quit: teardown runs once idempotently.
	onClosedCallbacks[0]()
	if closeCalls.Load() != 1 {
		t.Fatalf("win.OnClosed closeCalls = %d, want 1", closeCalls.Load())
	}
	onQuitCallbacks[0]()
	if closeCalls.Load() != 1 {
		t.Fatalf("mygo.App.OnQuit should be idempotent after win.OnClosed, got closeCalls = %d", closeCalls.Load())
	}

	// Re-seed and simulate app quit directly without win.OnClosed.
	seedActiveTerminalSession(s, t.TempDir())
	onQuitCallbacks[0]()
	if closeCalls.Load() != 2 {
		t.Fatalf("mygo.App.OnQuit direct closeCalls = %d, want 2", closeCalls.Load())
	}
}
