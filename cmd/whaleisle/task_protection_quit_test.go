package main

import (
	"errors"
	"testing"

	"github.com/egoist/mygo"
	"whaleisle/internal/desktop/taskcontrol"
	"whaleisle/internal/paths"
)

func TestQuitSkipsConfirmationOnlyForAnUninspectableHost(t *testing.T) {
	clean := taskcontrol.Inspection{OK: true, HostGeneration: "g1", Coverage: map[string]string{"sessions": "ok"}}
	uninspectable := taskcontrol.Inspection{OK: false, Unknown: "Host task-control inspect unavailable"}
	work := taskcontrol.Inspection{OK: true, HostGeneration: "g1", ActiveWork: []taskcontrol.Work{{Kind: "turn"}}}

	if quitSkipsConfirmation("quit", uninspectable, 0) != true {
		t.Fatal("an uninspectable Host with no local work must not hold the close")
	}
	if quitSkipsConfirmation("quit", uninspectable, 2) {
		t.Fatal("local running work still needs the answer")
	}
	if quitSkipsConfirmation("quit", clean, 0) {
		t.Fatal("a clean inspection never reaches the confirmation path")
	}
	if quitSkipsConfirmation("quit", work, 0) {
		t.Fatal("Host work must still be confirmed")
	}
	for _, operation := range []string{"stop", "restart", "update", "component"} {
		if quitSkipsConfirmation(operation, uninspectable, 0) {
			t.Fatalf("%s must keep its confirmation", operation)
		}
	}
}

func TestExternalHandoffOrderAndFailureRecovery(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	t.Run("preflight failure leaves running app untouched", func(t *testing.T) {
		s := &mainState{}
		preflightCalls, startCalls, quitCalls := 0, 0, 0
		ok := runExternalHandoff(externalHandoff{
			protect:       func(commit func() error) bool { return commit() == nil },
			finalize:      func() { s.finalizeQuit(nil) },
			clearOverlay:  func() { s.clearClosingOverlay(nil) },
			reportFailure: func(error) { t.Fatal("unexpected post-finalize failure report") },
			quit:          func() { quitCalls++ },
			preflight: func() error {
				preflightCalls++
				return errors.New("staged file tampered")
			},
			start: func() error { startCalls++; return nil },
		})
		if ok {
			t.Fatal("expected preflight failure to return false")
		}
		if preflightCalls != 1 || startCalls != 0 || quitCalls != 0 || s.quitting {
			t.Fatalf("preflight failure altered lifecycle state: preflight=%d start=%d quit=%d quitting=%v", preflightCalls, startCalls, quitCalls, s.quitting)
		}
	})

	t.Run("success finalizes before starting external process", func(t *testing.T) {
		var order []string
		s := &mainState{}
		ok := runExternalHandoff(externalHandoff{
			protect:      func(commit func() error) bool { return commit() == nil },
			finalize:     func() { s.finalizeQuit(nil) },
			clearOverlay: func() { s.clearClosingOverlay(nil) },
			quit:         func() { order = append(order, "quit") },
			preflight: func() error {
				order = append(order, "preflight")
				if s.quitting {
					t.Fatal("quitting set before preflight finished")
				}
				return nil
			},
			start: func() error {
				if !s.quitting || !s.quitCleanupFinished {
					t.Fatal("start ran before finalizeQuit finished")
				}
				order = append(order, "start")
				return nil
			},
		})
		if !ok {
			t.Fatal("expected success")
		}
		if len(order) != 3 || order[0] != "preflight" || order[1] != "start" || order[2] != "quit" {
			t.Fatalf("handoff order = %v, want [preflight start quit]", order)
		}
	})

	t.Run("post-finalize start failure clears overlay, notifies, and still exits", func(t *testing.T) {
		noticeCalls, quitCalls := 0, 0
		s := &mainState{}
		ok := runExternalHandoff(externalHandoff{
			protect:       func(commit func() error) bool { return commit() == nil },
			finalize:      func() { s.finalizeQuit(nil) },
			clearOverlay:  func() { s.clearClosingOverlay(nil) },
			reportFailure: func(error) { noticeCalls++ },
			quit:          func() { quitCalls++ },
			preflight:     func() error { return nil },
			start:         func() error { return errors.New("CreateProcess blocked") },
		})
		if ok {
			t.Fatal("expected start failure to return false")
		}
		if noticeCalls != 1 || quitCalls != 1 {
			t.Fatalf("notice=%d quit=%d, want 1/1", noticeCalls, quitCalls)
		}
		if s.closingOverlay || s.closingOverlayActive.Load() {
			t.Fatal("closingOverlay stayed latched after post-finalize start failure")
		}
	})
}

func TestPostFinalizeRecoveryWindowResolution(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	origDestroyed := windowDestroyed
	origInvalidate := invalidateWindow
	origDialog := showPostFinalizeFailureDialog
	t.Cleanup(func() {
		windowDestroyed = origDestroyed
		invalidateWindow = origInvalidate
		showPostFinalizeFailureDialog = origDialog
	})

	t.Run("destroyed temporary modal falls back to live main window", func(t *testing.T) {
		mainWin := new(mygo.Window)
		modalWin := new(mygo.Window)
		destroyed := map[*mygo.Window]bool{}
		var invalidated []*mygo.Window
		var dialogs []mygo.MessageOptions

		windowDestroyed = func(w *mygo.Window) bool { return w == nil || destroyed[w] }
		invalidateWindow = func(w *mygo.Window) { invalidated = append(invalidated, w) }
		showPostFinalizeFailureDialog = func(opts mygo.MessageOptions) { dialogs = append(dialogs, opts) }

		s := &mainState{win: mainWin}
		s.closingOverlay = true
		s.closingOverlayActive.Store(true)

		ok := runExternalHandoff(externalHandoff{
			protect: func(commit func() error) bool { return commit() == nil },
			finalize: func() {
				// Simulates stopNativeUpdateCenter destroying the temporary
				// update-center modal while mainWin stays alive with the closing overlay.
				destroyed[modalWin] = true
			},
			clearOverlay:  func() { s.clearClosingOverlay(modalWin) },
			reportFailure: func(err error) { s.reportPostFinalizeStartFailure(modalWin, "Install update", err) },
			start:         func() error { return errors.New("installer launch failed") },
		})
		if ok {
			t.Fatal("expected start failure to return false")
		}
		if s.closingOverlay || s.closingOverlayActive.Load() {
			t.Fatal("closingOverlay stayed active after recovery")
		}
		if len(invalidated) != 1 || invalidated[0] != mainWin {
			t.Fatalf("invalidated = %v, want [%p]", invalidated, mainWin)
		}
		if len(dialogs) != 1 || dialogs[0].Parent != mainWin {
			t.Fatalf("dialogs = %+v, want single dialog with Parent=%p", dialogs, mainWin)
		}
	})

	t.Run("nil trigger window falls back to live main window", func(t *testing.T) {
		mainWin := new(mygo.Window)
		var invalidated []*mygo.Window
		var dialogs []mygo.MessageOptions

		windowDestroyed = func(w *mygo.Window) bool { return w == nil }
		invalidateWindow = func(w *mygo.Window) { invalidated = append(invalidated, w) }
		showPostFinalizeFailureDialog = func(opts mygo.MessageOptions) { dialogs = append(dialogs, opts) }

		s := &mainState{win: mainWin}
		s.closingOverlay = true
		s.closingOverlayActive.Store(true)

		s.clearClosingOverlay(nil)
		s.reportPostFinalizeStartFailure(nil, "Install update", errors.New("installer launch failed"))

		if s.closingOverlay || s.closingOverlayActive.Load() {
			t.Fatal("closingOverlay stayed active after recovery")
		}
		if len(invalidated) != 1 || invalidated[0] != mainWin {
			t.Fatalf("invalidated = %v, want [%p]", invalidated, mainWin)
		}
		if len(dialogs) != 1 || dialogs[0].Parent != mainWin {
			t.Fatalf("dialogs = %+v, want single dialog with Parent=%p", dialogs, mainWin)
		}
	})

	t.Run("all windows destroyed skips invalidation and uses nil parent", func(t *testing.T) {
		mainWin := new(mygo.Window)
		modalWin := new(mygo.Window)
		var invalidated []*mygo.Window
		var dialogs []mygo.MessageOptions

		windowDestroyed = func(*mygo.Window) bool { return true }
		invalidateWindow = func(w *mygo.Window) { invalidated = append(invalidated, w) }
		showPostFinalizeFailureDialog = func(opts mygo.MessageOptions) { dialogs = append(dialogs, opts) }

		s := &mainState{win: mainWin}
		s.closingOverlay = true
		s.closingOverlayActive.Store(true)

		s.clearClosingOverlay(modalWin)
		s.reportPostFinalizeStartFailure(modalWin, "Install update", errors.New("installer launch failed"))

		if s.closingOverlay || s.closingOverlayActive.Load() {
			t.Fatal("closingOverlay stayed active after recovery")
		}
		if len(invalidated) != 0 {
			t.Fatalf("invalidated = %v, want empty", invalidated)
		}
		if len(dialogs) != 1 || dialogs[0].Parent != nil {
			t.Fatalf("dialogs = %+v, want single dialog with Parent=nil", dialogs)
		}

		// Also verify nil main window with nil trigger window does not panic.
		s.win = nil
		s.closingOverlay = true
		s.closingOverlayActive.Store(true)
		s.clearClosingOverlay(nil)
		s.reportPostFinalizeStartFailure(nil, "Install update", errors.New("installer launch failed"))
		if s.closingOverlay || s.closingOverlayActive.Load() {
			t.Fatal("closingOverlay stayed active when both windows are nil")
		}
		if len(invalidated) != 0 {
			t.Fatalf("invalidated = %v, want empty", invalidated)
		}
		if len(dialogs) != 2 || dialogs[1].Parent != nil {
			t.Fatalf("dialogs = %+v, want second dialog with Parent=nil", dialogs)
		}
	})

	t.Run("live main window as trigger invalidates once", func(t *testing.T) {
		mainWin := new(mygo.Window)
		var invalidated []*mygo.Window
		var dialogs []mygo.MessageOptions

		windowDestroyed = func(w *mygo.Window) bool { return w == nil }
		invalidateWindow = func(w *mygo.Window) { invalidated = append(invalidated, w) }
		showPostFinalizeFailureDialog = func(opts mygo.MessageOptions) { dialogs = append(dialogs, opts) }

		s := &mainState{win: mainWin}
		s.closingOverlay = true
		s.closingOverlayActive.Store(true)

		s.clearClosingOverlay(mainWin)
		s.reportPostFinalizeStartFailure(mainWin, "Install update", errors.New("installer launch failed"))

		if len(invalidated) != 1 || invalidated[0] != mainWin {
			t.Fatalf("invalidated = %v, want single invalidation on %p", invalidated, mainWin)
		}
		if len(dialogs) != 1 || dialogs[0].Parent != mainWin {
			t.Fatalf("dialogs = %+v, want single dialog with Parent=%p", dialogs, mainWin)
		}
	})

	t.Run("distinct live trigger window invalidates both and preserves trigger parent", func(t *testing.T) {
		mainWin := new(mygo.Window)
		otherWin := new(mygo.Window)
		var invalidated []*mygo.Window
		var dialogs []mygo.MessageOptions

		windowDestroyed = func(w *mygo.Window) bool { return w == nil }
		invalidateWindow = func(w *mygo.Window) { invalidated = append(invalidated, w) }
		showPostFinalizeFailureDialog = func(opts mygo.MessageOptions) { dialogs = append(dialogs, opts) }

		s := &mainState{win: mainWin}
		s.closingOverlay = true
		s.closingOverlayActive.Store(true)

		s.clearClosingOverlay(otherWin)
		s.reportPostFinalizeStartFailure(otherWin, "Install update", errors.New("installer launch failed"))

		if len(invalidated) != 2 || invalidated[0] != mainWin || invalidated[1] != otherWin {
			t.Fatalf("invalidated = %v, want [%p %p]", invalidated, mainWin, otherWin)
		}
		if len(dialogs) != 1 || dialogs[0].Parent != otherWin {
			t.Fatalf("dialogs = %+v, want single dialog with Parent=%p", dialogs, otherWin)
		}
	})
}

func TestExternalHandoffReleasesProfileLockBeforeStartAndOnFailure(t *testing.T) {
	t.Run("start sees profile lock already released", func(t *testing.T) {
		profile := t.TempDir()
		t.Setenv("WHALEISLE_ISOLATED", "")
		t.Setenv(paths.EnvUserData, profile)

		release, err := claimDesktopProfile()
		if err != nil {
			t.Fatalf("claimDesktopProfile: %v", err)
		}
		t.Cleanup(release)

		s := &mainState{}
		s.setProfileReleaser(release)

		var startSawReleased bool
		ok := runExternalHandoff(externalHandoff{
			protect:      func(commit func() error) bool { return commit() == nil },
			finalize:     func() { s.finalizeQuit(nil) },
			clearOverlay: func() { s.clearClosingOverlay(nil) },
			quit:         func() {},
			preflight: func() error {
				if dup, err := claimDesktopProfile(); err == nil {
					dup()
					return errors.New("profile lock was already released before preflight")
				}
				return nil
			},
			start: func() error {
				probe, err := claimDesktopProfile()
				if err != nil {
					return err
				}
				probe()
				startSawReleased = true
				return nil
			},
		})
		if !ok {
			t.Fatal("expected external handoff to succeed")
		}
		if !startSawReleased {
			t.Fatal("expected start() to observe profile lock already released")
		}
	})

	t.Run("post-finalize start failure keeps profile lock released during reportFailure", func(t *testing.T) {
		profile := t.TempDir()
		t.Setenv("WHALEISLE_ISOLATED", "")
		t.Setenv(paths.EnvUserData, profile)

		release, err := claimDesktopProfile()
		if err != nil {
			t.Fatalf("claimDesktopProfile: %v", err)
		}
		t.Cleanup(release)

		s := &mainState{}
		s.setProfileReleaser(release)

		var failureDialogSawReleased bool
		ok := runExternalHandoff(externalHandoff{
			protect:      func(commit func() error) bool { return commit() == nil },
			finalize:     func() { s.finalizeQuit(nil) },
			clearOverlay: func() { s.clearClosingOverlay(nil) },
			reportFailure: func(error) {
				probe, err := claimDesktopProfile()
				if err != nil {
					t.Errorf("profile lock still held during reportFailure: %v", err)
					return
				}
				probe()
				failureDialogSawReleased = true
			},
			quit:      func() {},
			preflight: func() error { return nil },
			start:     func() error { return errors.New("CreateProcess blocked") },
		})
		if ok {
			t.Fatal("expected start failure to return false")
		}
		if !failureDialogSawReleased {
			t.Fatal("expected profile lock to remain released during reportFailure")
		}
	})
}
