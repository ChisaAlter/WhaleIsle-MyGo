package main

import (
	"context"
	"log"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	desktopcomponents "whaleisle/internal/desktop/components"
	"whaleisle/internal/desktop/previewprocess"
	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// Claim on the calling thread before scheduling disk/Host work. Repeated close
// requests leave the original save, task inspection and confirmation in charge.
func (s *mainState) requestQuitProtected(win *mygo.Window, sup *harness.Supervisor) {
	s.mu.Lock()
	if s.quitRequestPending || s.quitting {
		s.mu.Unlock()
		return
	}
	s.quitRequestPending = true
	s.mu.Unlock()
	// One milestone per user request, so a cancelled quit is still visible to the
	// next run's update evidence (update-journal.js quit-requested).
	s.recordUpdateAction(desktopupdate.JournalActionQuitRequested)
	if win != nil {
		win.Update(func() {})
	}
	go func() {
		did := s.quitProtected(win, sup)
		s.mu.Lock()
		s.quitRequestPending = false
		s.mu.Unlock()
		if did {
			s.quitAfterCleanup()
			return
		}
		if win != nil {
			win.Update(func() {})
		}
	}()
}

// A repeated approved caller may find cleanup already in progress. The owner
// will request the final quit after it finishes; no caller closes windows early.
//
// A data-location change asks for a relaunch instead of an exit, so the next
// process opens the recorded directory through its own startup path.
func (s *mainState) quitAfterCleanup() {
	s.mu.Lock()
	finished := s.quitCleanupFinished
	relaunch := s.relaunchPending
	s.mu.Unlock()
	if !finished {
		return
	}
	if relaunch {
		mygo.App.Relaunch()
		return
	}
	mygo.App.Quit()
}

func (s *mainState) lifecycleContextLocked() context.Context {
	if s.quitting {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	if s.lifecycleCtx == nil {
		s.lifecycleCtx, s.lifecycleCancel = context.WithCancel(context.Background())
	}
	return s.lifecycleCtx
}

func (s *mainState) lifecycleContext() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lifecycleContextLocked()
}

var runOnMain = mygo.RunOnMain

// Only an approved protected commit reaches final cleanup. Callers keep slow
// shutdown on their worker; controller/pet state is owned by the UI thread.
func (s *mainState) finalizeQuit(sup *harness.Supervisor) {
	s.mu.Lock()
	if s.quitting {
		s.mu.Unlock()
		return
	}
	s.quitting = true
	if s.terminalVisible && s.layout.Bottom > terminalMinBottom {
		s.terminalSavedBottom = s.layout.Bottom
	}
	s.terminalVisible = false
	s.layout.Bottom = 0
	s.terminalSessions.Seal()
	// The closing layer is marked before the teardown that can take seconds
	// (tray, webviews, Host child). The next frame then tells the user the close
	// was received instead of leaving the window looking deaf.
	s.closingOverlay = true
	s.closingOverlayActive.Store(true)
	win := s.win
	if sup == nil {
		sup = s.sup
	}
	cancelPreparation := s.launcherStartCancel
	cancelLifecycle := s.lifecycleCancel
	importTxDone := s.importTxDone
	s.invalidateSSHConnectLocked()
	sshTunnel := s.sshTunnel
	hasPet := s.desktopPet != nil
	hasBrowser := s.browserController != nil
	hasWorkspace := s.layout.Workspace != nil || len(s.workspaceSessions.BySession) > 0
	s.mu.Unlock()
	if sshTunnel != nil {
		sshTunnel.Disconnect()
	}
	if cancelLifecycle != nil {
		cancelLifecycle()
	}
	if importTxDone != nil {
		s.waitForActiveImport(importTxDone)
	}
	// Flush any debounced async config and workspace-preference writes before
	// stopping services or exiting the process so no preference change is lost.
	if err := s.flushPendingConfigWrites(); err != nil {
		log.Println("config flush on quit:", err)
	}
	if err := s.flushAndCloseResumeCheckpoint(); err != nil {
		log.Println("resume checkpoint flush on quit:", err)
	}
	s.cancelImportCatalogScan()
	s.stopProactiveMonitor()
	s.stopNativeUpdateCenter()
	if cancelPreparation != nil {
		cancelPreparation()
	}
	s.closeWhaleBridgeAlerts()
	// The management window is a separate top-level window; quitting must not
	// leave it behind its own webview child.
	s.closeWhaleBridgeWindow()
	s.closeDesktopCompanion()
	s.stopNativeUIRecovery()
	s.closeDesktopTray()
	s.cancelComposerVoice()
	if err := desktopcomponents.ShutdownGeneric(paths.UserDataDir()); err != nil {
		log.Println("Components shutdown:", err)
	}
	if hasPet {
		runOnMain(func() {
			if s.desktopPet != nil {
				s.desktopPet.Close()
			}
		})
	}
	previewprocess.DefaultOpenUIWorkbench.CloseAll()
	s.closeWebViewHost()
	s.stopInteractiveVisualReplyAndWait()
	s.stopDSH()
	s.closeTerminal()
	if hasBrowser {
		runOnMain(func() {
			if s.browserController != nil {
				s.browserController.Close()
			}
		})
	}
	if hasWorkspace {
		runOnMain(func() {
			s.disposeWorkspaceSessions()
		})
	}
	// Native order (index.js:1434-1437): the window shows the closing layer
	// before the local Harness service stops, and the paint can never hold the
	// quit.
	s.stopWithClosingOverlay(win, sup)
	s.mu.Lock()
	s.quitCleanupFinished = true
	s.mu.Unlock()
	s.releaseProfileLock()
}

// setProfileReleaser stores the desktop profile lock releaser on mainState.
// If a previous releaser was stored, it is invoked outside mainState.mu.
func (s *mainState) setProfileReleaser(release func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	prev := s.releaseProfile
	s.releaseProfile = release
	s.mu.Unlock()
	if prev != nil {
		prev()
	}
}

// releaseProfileLock idempotently releases the desktop profile lock outside
// mainState.mu so finalizeQuit, App.OnQuit, runAppWithHostCleanup, and main's
// defer can all invoke it safely without deadlocking or double-releasing.
func (s *mainState) releaseProfileLock() {
	if s == nil {
		return
	}
	s.mu.Lock()
	release := s.releaseProfile
	s.releaseProfile = nil
	s.mu.Unlock()
	if release != nil {
		release()
	}
}

const (
	interactiveVisualReplyShutdownTimeout = 6 * time.Second
	importShutdownWaitTimeout             = 30 * time.Second
)

// waitForActiveImport waits for an in-flight import disk transaction to finish
// before finalizeQuit flushes config, shuts down components, or releases the
// profile lock. A bounded deadline prevents a wedged import from hanging exit.
func (s *mainState) waitForActiveImport(done <-chan struct{}) {
	if done == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), importShutdownWaitTimeout)
	defer cancel()
	select {
	case <-done:
	case <-ctx.Done():
		log.Printf("quit: timed out waiting %v for active import transaction", importShutdownWaitTimeout)
	}
}

func (s *mainState) stopInteractiveVisualReplyAndWait() {
	if s == nil {
		return
	}
	s.mu.Lock()
	sessions := s.sessions
	s.mu.Unlock()
	if sessions == nil {
		return
	}
	sessions.StopInteractiveVisualReply()
	ctx, cancel := context.WithTimeout(context.Background(), interactiveVisualReplyShutdownTimeout)
	defer cancel()
	if err := sessions.WaitInteractiveVisualReplyClosed(ctx); err != nil {
		log.Println("interactive visual reply teardown:", err)
	}
}

// closingOverlayPaintBudget bounds one closing-layer paint. It is the native
// host deadline around insertCSS/executeJavaScript
// (reference/electron/src/main/closing-overlay.js:142-157): a suspended UI
// thread or a gone renderer must never hold the quit.
const closingOverlayPaintBudget = 500 * time.Millisecond

// paintClosingOverlayLayer paints the closing layer from the window's view.
// mainView defers it first so it runs last and covers chat, dialogs, settings
// and the launcher; without a quit in progress it paints nothing. colors is the
// palette that frame resolved, so the layer matches the window it covers.
func (s *mainState) paintClosingOverlayLayer(c *ui.Context, colors theme.Colors) {
	s.mu.Lock()
	closing := s.closingOverlay
	s.mu.Unlock()
	if !closing {
		return
	}
	chrome.DrawClosingOverlay(c, chrome.ClosingOverlay{
		Title:  i18n.T(i18n.KeyClosingTitle),
		Detail: i18n.T(i18n.KeyClosingDetail),
		Colors: colors,
	})
}

// closingOverlayFrameRequest posts one closing-layer frame to the window's UI
// thread; done reports that the thread built it. Restore, show and focus run on
// that thread as well, so a window that never answers cannot block the caller
// before the deadline. A nil window has no surface and no request.
func closingOverlayFrameRequest(win *mygo.Window) func(done func()) {
	if win == nil {
		return nil
	}
	return func(done func()) {
		win.Update(func() {
			// A quit from the tray surfaces the window first, as the native
			// showClosingOverlay restores, shows and focuses before painting.
			if win.IsMinimized() {
				win.Restore()
			}
			if !win.IsVisible() {
				win.Show()
			}
			win.Focus()
			// Queued behind this frame's request: the UI thread reached the
			// closing state and asked for the repaint.
			win.Update(done)
		})
	}
}

// waitForClosingFrame runs request and waits at most budget for its frame. The
// request is posted from its own goroutine, so neither a wedged UI thread nor a
// post that never returns can hold the caller past the deadline. False means no
// frame arrived in time; shutdown proceeds regardless.
func waitForClosingFrame(request func(done func()), budget time.Duration) bool {
	if request == nil || budget <= 0 {
		return false
	}
	done := make(chan struct{}, 1)
	go request(func() {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// showClosingOverlayForQuit marks the closing layer and waits for one painted
// frame. The mark is in place before the first wait, so a frame that arrives
// late still shows the layer.
func (s *mainState) showClosingOverlayForQuit(request func(done func()), budget time.Duration) bool {
	s.mu.Lock()
	s.closingOverlay = true
	s.closingOverlayActive.Store(true)
	s.mu.Unlock()
	return waitForClosingFrame(request, budget)
}

// overlayThenStop runs the closing layer and then the shutdown step, whatever
// the layer did: a missing window, a suspended UI thread or a failed paint.
func overlayThenStop(overlay, stop func()) {
	if overlay != nil {
		overlay()
	}
	if stop != nil {
		stop()
	}
}

// stopWithClosingOverlay is the native quit order: surface and paint the
// closing layer, then stop the local Harness service. The paint is best effort
// and bounded, so shutdown always continues.
func (s *mainState) stopWithClosingOverlay(win *mygo.Window, sup *harness.Supervisor) {
	request := closingOverlayFrameRequest(win)
	overlayThenStop(func() {
		s.showClosingOverlayForQuit(request, closingOverlayPaintBudget)
	}, func() {
		if sup != nil {
			sup.Stop()
		}
	})
}

// stopSupervisorOnQuit marks the shell as quitting and stops the active Host
// supervisor outside mainState.mu. It is safe to call repeatedly after
// finalizeQuit, from mygo.App.OnQuit, or when mygo.App.Run returns.
func (s *mainState) stopSupervisorOnQuit() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.quitting = true
	sup := s.sup
	cancelPreparation := s.launcherStartCancel
	cancelLifecycle := s.lifecycleCancel
	s.mu.Unlock()
	if cancelLifecycle != nil {
		cancelLifecycle()
	}
	if cancelPreparation != nil {
		cancelPreparation()
	}
	if sup != nil {
		sup.Stop()
	}
}

// registerHostShutdownHook attaches idempotent Host supervisor teardown to the
// app-quit callback so exit paths that bypass finalizeQuit (such as macOS Dock
// quit, Cmd+Q, or system logout) still stop the Host and clean up its record.
func registerHostShutdownHook(onAppQuit func(func()) func(), state *mainState) {
	if state == nil || onAppQuit == nil {
		return
	}
	onAppQuit(state.stopSupervisorOnQuit)
}

// registerAppQuitFlushAndProfileReleaseHook flushes pending config and resume
// checkpoint writes on app quit and then releases the desktop profile lock.
// Registering it after registerHostShutdownHook preserves FIFO order so Host
// teardown and persistence complete before mygo.App.finish() can relaunch.
func registerAppQuitFlushAndProfileReleaseHook(onAppQuit func(func()) func(), state *mainState) {
	if state == nil || onAppQuit == nil {
		return
	}
	onAppQuit(func() {
		if err := state.flushPendingConfigWrites(); err != nil {
			log.Println("config flush on app quit:", err)
		}
		if err := state.flushAndCloseResumeCheckpoint(); err != nil {
			log.Println("resume checkpoint flush on app quit:", err)
		}
		state.releaseProfileLock()
	})
}

// runAppWithHostCleanup executes the application event loop and ensures the
// Host supervisor is stopped and the desktop profile lock is released on both
// normal and error returns before main exits or calls log.Fatal.
func runAppWithHostCleanup(run func() error, state *mainState) error {
	var err error
	if run != nil {
		err = run()
	}
	if state != nil {
		state.stopSupervisorOnQuit()
		state.releaseProfileLock()
	}
	return err
}
