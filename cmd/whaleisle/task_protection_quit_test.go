package main

import (
	"errors"
	"testing"

	"github.com/egoist/mygo"
	"whaleisle/internal/desktop/taskcontrol"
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

func TestQuitAndStartExternalOrderAndFailureRecovery(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	t.Run("preflight failure leaves running app untouched", func(t *testing.T) {
		quitCalls := 0
		s := &mainState{
			onFinalQuit: func() { quitCalls++ },
		}
		preflightCalls := 0
		startCalls := 0
		ok := s.quitAndStartExternal(nil, nil, "update", "Install update", "Runtime changed",
			func() error {
				preflightCalls++
				return errors.New("staged file tampered")
			},
			func() error { startCalls++; return nil },
		)
		if ok {
			t.Fatal("expected preflight failure to return false")
		}
		if preflightCalls != 1 || startCalls != 0 || quitCalls != 0 || s.quitting {
			t.Fatalf("preflight failure altered lifecycle state: preflight=%d start=%d quit=%d quitting=%v", preflightCalls, startCalls, quitCalls, s.quitting)
		}
	})

	t.Run("success finalizes before starting external process", func(t *testing.T) {
		var order []string
		s := &mainState{
			onFinalQuit: func() { order = append(order, "quit") },
		}
		ok := s.quitAndStartExternal(nil, nil, "update", "Install update", "Runtime changed",
			func() error {
				order = append(order, "preflight")
				if s.quitting {
					t.Fatal("quitting set before preflight finished")
				}
				return nil
			},
			func() error {
				if !s.quitting || !s.quitCleanupFinished {
					t.Fatal("start ran before finalizeQuit finished")
				}
				order = append(order, "start")
				return nil
			},
		)
		if !ok {
			t.Fatal("expected success")
		}
		if len(order) != 3 || order[0] != "preflight" || order[1] != "start" || order[2] != "quit" {
			t.Fatalf("handoff order = %v, want [preflight start quit]", order)
		}
	})

	t.Run("post-finalize start failure clears overlay, notifies, and still exits", func(t *testing.T) {
		noticeCalls := 0
		quitCalls := 0
		s := &mainState{
			onPostFinalizeStartFailure: func(_ *mygo.Window, title string, err error) {
				noticeCalls++
			},
			onFinalQuit: func() { quitCalls++ },
		}
		ok := s.quitAndStartExternal(nil, nil, "quit", "Uninstall", "Runtime changed",
			func() error { return nil },
			func() error { return errors.New("CreateProcess blocked") },
		)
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
