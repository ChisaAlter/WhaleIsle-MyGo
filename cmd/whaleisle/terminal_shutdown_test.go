package main

import (
	"context"
	"sync"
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

func TestFinalizeQuitResetsTerminalVisibilitySealsSessionsAndBlocksRecreate(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	origWait := closeTerminalSessionsWait
	origRunOnMain := runOnMain
	t.Cleanup(func() {
		closeTerminalSessionsWait = origWait
		runOnMain = origRunOnMain
	})

	var mainCalls atomic.Int32
	runOnMain = func(fn func()) {
		mainCalls.Add(1)
		fn()
	}
	var closeCalls atomic.Int32
	closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
		closeCalls.Add(1)
	}

	root := t.TempDir()
	s := &mainState{}
	seedActiveTerminalSession(s, root)
	s.mu.Lock()
	s.terminalVisible = true
	s.layout.Bottom = 280
	s.mu.Unlock()

	var onClosed, onQuit func()
	registerTerminalShutdownHooks(
		func(fn func()) func() { onClosed = fn; return func() {} },
		func(fn func()) func() { onQuit = fn; return func() {} },
		s,
	)

	s.finalizeQuit(nil)

	if closeCalls.Load() != 1 {
		t.Fatalf("closeTerminalSessionsWait calls = %d, want 1", closeCalls.Load())
	}
	if mainCalls.Load() != 1 {
		t.Fatalf("runOnMain calls = %d, want 1", mainCalls.Load())
	}

	s.mu.Lock()
	visible := s.terminalVisible
	bottom := s.layout.Bottom
	savedBottom := s.terminalSavedBottom
	panelNil := s.terminalPanel == nil
	sealed := s.terminalSessions.Sealed()
	hasPanels := s.terminalSessions.HasPanels()
	s.mu.Unlock()

	if visible || bottom != 0 {
		t.Fatalf("finalizeQuit did not reset terminal visibility/layout: visible=%v bottom=%v", visible, bottom)
	}
	if savedBottom != 280 {
		t.Fatalf("terminalSavedBottom = %v, want 280", savedBottom)
	}
	if !panelNil || !sealed || hasPanels {
		t.Fatalf("unexpected post-quit terminal state: panelNil=%v sealed=%v hasPanels=%v", panelNil, sealed, hasPanels)
	}

	// Simulate closing-overlay repaint and user actions during quit: none may spawn PTYs.
	s.mu.Lock()
	s.ensureTerminalLocked(root, false)
	s.mu.Unlock()
	s.ensureTerminal(root, false)
	s.toggleTerminal(root, false)
	s.restartTerminal(root, false)

	// Direct session calls must also be rejected by the seal.
	s.mu.Lock()
	getPanel := s.terminalSessions.Get(root, false)
	restartPanel := s.terminalSessions.Restart(root, false)
	visibleAfter := s.terminalVisible
	bottomAfter := s.layout.Bottom
	panelAfter := s.terminalPanel
	hasPanelsAfter := s.terminalSessions.HasPanels()
	s.mu.Unlock()

	if getPanel != nil || restartPanel != nil || panelAfter != nil || hasPanelsAfter {
		t.Fatalf("post-quit terminal creation was not blocked: get=%v restart=%v panel=%v hasPanels=%v", getPanel, restartPanel, panelAfter, hasPanelsAfter)
	}
	if visibleAfter || bottomAfter != 0 {
		t.Fatalf("post-quit actions mutated terminal visibility/layout: visible=%v bottom=%v", visibleAfter, bottomAfter)
	}

	// Subsequent window-closed and app-quit hooks after finalizeQuit must be idempotent no-ops.
	onClosed()
	onQuit()
	if closeCalls.Load() != 1 {
		t.Fatalf("post-finalizeQuit hooks triggered extra closeCalls = %d, want 1", closeCalls.Load())
	}
	if mainCalls.Load() != 1 {
		t.Fatalf("post-finalizeQuit direct hooks must not call runOnMain: calls = %d, want 1", mainCalls.Load())
	}
}

func TestFinalizeQuitDetachesTerminalOnMainWithoutLockAndWaitsOffUIThread(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	origWait := closeTerminalSessionsWait
	origRunOnMain := runOnMain
	t.Cleanup(func() {
		closeTerminalSessionsWait = origWait
		runOnMain = origRunOnMain
	})

	// Simulate a dedicated single-threaded UI loop.
	uiTasks := make(chan func(), 16)
	uiStop := make(chan struct{})
	uiDone := make(chan struct{})
	var onUIThread atomic.Bool
	go func() {
		defer close(uiDone)
		for {
			select {
			case fn := <-uiTasks:
				onUIThread.Store(true)
				fn()
				onUIThread.Store(false)
			case <-uiStop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(uiStop)
		<-uiDone
	})

	s := &mainState{}
	seedActiveTerminalSession(s, t.TempDir())

	var mainLockHeld atomic.Bool
	var waitLockHeld atomic.Bool
	var waitOnUIThread atomic.Bool
	waitStarted := make(chan struct{})
	waitRelease := make(chan struct{})

	runOnMain = func(fn func()) {
		if !s.mu.TryLock() {
			mainLockHeld.Store(true)
		} else {
			s.mu.Unlock()
		}
		done := make(chan struct{})
		uiTasks <- func() {
			defer close(done)
			fn()
		}
		<-done
	}

	closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
		if !s.mu.TryLock() {
			waitLockHeld.Store(true)
		} else {
			s.mu.Unlock()
		}
		if onUIThread.Load() {
			waitOnUIThread.Store(true)
		}
		close(waitStarted)
		<-waitRelease
	}

	done := make(chan struct{})
	go func() {
		s.finalizeQuit(nil)
		close(done)
	}()

	select {
	case <-waitStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("finalizeQuit did not reach background terminal CloseWait")
	}

	// Verify UI thread remains responsive while slow PTY CloseWait is blocked.
	uiPing := make(chan struct{})
	uiTasks <- func() { close(uiPing) }
	select {
	case <-uiPing:
	case <-time.After(time.Second):
		t.Fatal("UI thread was blocked while waiting for terminal CloseWait")
	}

	close(waitRelease)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("finalizeQuit did not complete after releasing terminal CloseWait")
	}

	if mainLockHeld.Load() {
		t.Fatal("mainState.mu was held when calling runOnMain to detach terminal")
	}
	if waitLockHeld.Load() {
		t.Fatal("mainState.mu was held when calling closeTerminalSessionsWait")
	}
	if waitOnUIThread.Load() {
		t.Fatal("closeTerminalSessionsWait ran on the UI thread")
	}
}

func TestConcurrentMainViewRenderingWithFinalizeQuitAndTaskProtectedCloseRaceFree(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	runScenario := func(t *testing.T, teardown func(s *mainState)) {
		t.Helper()
		origWait := closeTerminalSessionsWait
		origRunOnMain := runOnMain
		t.Cleanup(func() {
			closeTerminalSessionsWait = origWait
			runOnMain = origRunOnMain
		})

		uiTasks := make(chan func(), 32)
		uiStop := make(chan struct{})
		uiDone := make(chan struct{})

		root := t.TempDir()
		s := &mainState{}
		seedActiveTerminalSession(s, root)
		s.mu.Lock()
		s.terminalVisible = true
		s.layout.Bottom = 260
		s.mu.Unlock()

		runOnMain = func(fn func()) {
			done := make(chan struct{})
			select {
			case uiTasks <- func() {
				defer close(done)
				fn()
			}:
				<-done
			case <-uiStop:
			}
		}
		closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
			sessions.CloseWait(ctx)
		}

		// Simulate mainView rendering frames on the single UI thread, interleaved
		// with runOnMain tasks just like the real MyGo event loop.
		go func() {
			defer close(uiDone)
			for {
				select {
				case fn := <-uiTasks:
					fn()
				case <-uiStop:
					return
				default:
					s.mu.Lock()
					s.ensureTerminalLocked(root, false)
					termPanel := s.terminalPanel
					s.mu.Unlock()
					if termPanel != nil {
						_ = termPanel.Workspace()
						_ = termPanel.RunningCount()
						_ = termPanel.CanFind()
						termPanel.FlushResize()
						termPanel.ClearFocus()
					}
				}
			}
		}()

		teardownDone := make(chan struct{})
		go func() {
			defer close(teardownDone)
			teardown(s)
		}()

		select {
		case <-teardownDone:
		case <-time.After(3 * time.Second):
			t.Fatal("teardown deadlocked against simulated mainView loop")
		}

		close(uiStop)
		<-uiDone
	}

	t.Run("finalizeQuit", func(t *testing.T) {
		runScenario(t, func(s *mainState) {
			s.finalizeQuit(nil)
		})
	})

	t.Run("closeTaskProtectedResources", func(t *testing.T) {
		runScenario(t, func(s *mainState) {
			if err := s.closeTaskProtectedResources(); err != nil {
				t.Errorf("closeTaskProtectedResources error = %v", err)
			}
		})
	})
}

func TestCloseTerminalBoundsUnresponsiveMainThreadAndStillCloses(t *testing.T) {
	origWait := closeTerminalSessionsWait
	origRunOnMain := runOnMain
	origTimeout := terminalDetachMainTimeout
	t.Cleanup(func() {
		closeTerminalSessionsWait = origWait
		runOnMain = origRunOnMain
		terminalDetachMainTimeout = origTimeout
	})

	terminalDetachMainTimeout = 40 * time.Millisecond
	unblockMain := make(chan struct{})
	t.Cleanup(func() { close(unblockMain) })

	runOnMain = func(fn func()) {
		<-unblockMain
		fn()
	}

	var closeCalls atomic.Int32
	closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
		closeCalls.Add(1)
	}

	s := &mainState{}
	seedActiveTerminalSession(s, t.TempDir())

	start := time.Now()
	s.closeTerminal()
	elapsed := time.Since(start)

	if elapsed > 500*time.Millisecond {
		t.Fatalf("closeTerminal blocked too long on unresponsive UI thread: %v", elapsed)
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("closeTerminalSessionsWait calls = %d, want 1", closeCalls.Load())
	}
	s.mu.Lock()
	panelNil := s.terminalPanel == nil
	s.mu.Unlock()
	if !panelNil {
		t.Fatal("closeTerminal did not clear terminalPanel after timeout fallback")
	}
}

func TestTerminalShutdownHooksRunDirectlyWithoutRunOnMain(t *testing.T) {
	origWait := closeTerminalSessionsWait
	origRunOnMain := runOnMain
	t.Cleanup(func() {
		closeTerminalSessionsWait = origWait
		runOnMain = origRunOnMain
	})

	var mainCalls atomic.Int32
	runOnMain = func(fn func()) {
		mainCalls.Add(1)
		fn()
	}
	var closeCalls atomic.Int32
	closeTerminalSessionsWait = func(ctx context.Context, sessions *termui.Sessions) {
		closeCalls.Add(1)
	}

	s := &mainState{}
	seedActiveTerminalSession(s, t.TempDir())

	var onClosed, onQuit func()
	registerTerminalShutdownHooks(
		func(fn func()) func() { onClosed = fn; return func() {} },
		func(fn func()) func() { onQuit = fn; return func() {} },
		s,
	)

	onClosed()
	onQuit()
	if mainCalls.Load() != 0 {
		t.Fatalf("main-thread shutdown hooks called runOnMain %d times, want 0", mainCalls.Load())
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("closeTerminalSessionsWait calls = %d, want 1", closeCalls.Load())
	}
}

func TestLocalTaskRunningCountConcurrentWithUIPanelMutationsRaceFree(t *testing.T) {
	root := t.TempDir()
	s := &mainState{}
	seedActiveTerminalSession(s, root)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = s.localTaskRunningCount()
				}
			}
		}()
	}

	// Simulate UI-thread frame loop: read terminalPanel under s.mu, release s.mu,
	// then mutate the panel lock-free while background goroutines call localTaskRunningCount.
	for i := range 100 {
		s.mu.Lock()
		p := s.terminalPanel
		s.mu.Unlock()
		if p != nil {
			p.Restart(false)
			if i%10 == 0 {
				p.Close()
				seedActiveTerminalSession(s, root)
			}
		}
	}

	close(stop)
	wg.Wait()
}

func TestLocalTaskRunningCountDoesNotBlockWhenUIThreadIsStalled(t *testing.T) {
	origRunOnMain := runOnMain
	t.Cleanup(func() { runOnMain = origRunOnMain })

	unblockMain := make(chan struct{})
	t.Cleanup(func() { close(unblockMain) })

	var mainCalls atomic.Int32
	runOnMain = func(fn func()) {
		mainCalls.Add(1)
		<-unblockMain
		fn()
	}

	s := &mainState{}
	seedActiveTerminalSession(s, t.TempDir())

	done := make(chan int, 1)
	go func() {
		done <- s.localTaskRunningCount()
	}()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("localTaskRunningCount blocked while UI thread was stalled")
	}
	if mainCalls.Load() != 0 {
		t.Fatalf("localTaskRunningCount invoked runOnMain %d times, want 0", mainCalls.Load())
	}
}
