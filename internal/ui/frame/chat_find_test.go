package frame

import (
	"testing"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/sidebar"
)

func TestPendingChatSearchHandoffWaitsForHistoryAndConsumesOnce(t *testing.T) {
	sizes := DefaultLayout()
	sizes.queueChatSearchHandoff(7, sidebar.SearchResultSelection{
		SessionID: "s-target",
		Query:     "SessionSearchValue",
		Snippet:   "...LocateSessionMatch binds SessionSearchValue...",
	})

	loadingSnap := session.ViewState{
		SelectedID:     "s-target",
		HistoryLoading: true,
		WorkspaceLayout: session.WorkspaceLayoutState{
			HostGeneration: 7,
		},
	}
	if got := sizes.consumeChatSearchHandoff(&loadingSnap); got != nil {
		t.Fatalf("consumed handoff while HistoryLoading=true: %+v", got)
	}

	readySnap := session.ViewState{
		SelectedID:   "s-target",
		HistoryReady: true,
		WorkspaceLayout: session.WorkspaceLayoutState{
			HostGeneration: 7,
		},
		Messages: []session.Message{
			{ID: "m1", Seq: 1, Role: "assistant", Kind: session.MessageKindText, Body: "LocateSessionMatch binds SessionSearchValue"},
		},
	}
	got := sizes.consumeChatSearchHandoff(&readySnap)
	if got == nil {
		t.Fatal("expected handoff to be consumed once history is ready")
	}
	if got.Query != "SessionSearchValue" || got.Snippet != "...LocateSessionMatch binds SessionSearchValue..." {
		t.Fatalf("unexpected handoff payload: %+v", got)
	}
	if again := sizes.consumeChatSearchHandoff(&readySnap); again != nil {
		t.Fatalf("handoff should be one-shot, got second consumption: %+v", again)
	}
}

func TestPendingChatSearchHandoffDiscardsOnHostOrSessionSwitch(t *testing.T) {
	t.Run("host generation change discards stale handoff", func(t *testing.T) {
		sizes := DefaultLayout()
		sizes.queueChatSearchHandoff(3, sidebar.SearchResultSelection{
			SessionID: "s-target",
			Query:     "panic",
			Snippet:   "panic: nil pointer",
		})
		otherHostSnap := session.ViewState{
			SelectedID:   "s-target",
			HistoryReady: true,
			WorkspaceLayout: session.WorkspaceLayoutState{
				HostGeneration: 4,
			},
		}
		if got := sizes.consumeChatSearchHandoff(&otherHostSnap); got != nil {
			t.Fatalf("expected nil on host generation mismatch, got %+v", got)
		}
		// Even if host generation returns or matches later, the stale request is gone.
		originalHostSnap := otherHostSnap
		originalHostSnap.WorkspaceLayout.HostGeneration = 3
		if got := sizes.consumeChatSearchHandoff(&originalHostSnap); got != nil {
			t.Fatalf("stale handoff was not discarded: %+v", got)
		}
	})

	t.Run("session switch before load discards stale handoff", func(t *testing.T) {
		sizes := DefaultLayout()
		sizes.queueChatSearchHandoff(5, sidebar.SearchResultSelection{
			SessionID: "s-target",
			Query:     "timeout",
		})
		switchedSnap := session.ViewState{
			SelectedID:   "s-other",
			HistoryReady: true,
			WorkspaceLayout: session.WorkspaceLayoutState{
				HostGeneration: 5,
			},
		}
		sizes.discardStaleChatSearchHandoff(&switchedSnap)
		targetReadySnap := session.ViewState{
			SelectedID:   "s-target",
			HistoryReady: true,
			WorkspaceLayout: session.WorkspaceLayoutState{
				HostGeneration: 5,
			},
		}
		if got := sizes.consumeChatSearchHandoff(&targetReadySnap); got != nil {
			t.Fatalf("expected stale handoff to be discarded after session switch, got %+v", got)
		}
	})
}

func TestAllowChatFindShortcutArbitration(t *testing.T) {
	selectedFile := "main.go"
	base := &Model{
		ActivePanel: "",
	}
	if !allowChatFindShortcut(base, "chat", false) {
		t.Fatal("expected chat find shortcut allowed on active chat pane")
	}
	if allowChatFindShortcut(&Model{ShortcutInputCaptured: true}, "chat", true) {
		t.Fatal("chat find shortcut must not fire when ShortcutInputCaptured is true")
	}
	if allowChatFindShortcut(&Model{ActivePanel: "settings"}, "chat", true) {
		t.Fatal("chat find shortcut must not fire when non-conversation panel is active")
	}
	if allowChatFindShortcut(&Model{GroupRoom: true}, "chat", true) {
		t.Fatal("chat find shortcut must not fire in group room")
	}
	if allowChatFindShortcut(base, "trajectory", true) {
		t.Fatal("chat find shortcut must not fire in trajectory tab")
	}

	// When right-pane file preview is open with a selected file:
	// - PageShortcut (conversationFocused=false) yields to files preview find.
	// - Focused conversationArea (conversationFocused=true) still allows chat find.
	withFilePreview := &Model{
		RightPaneOpen: true,
		SelectedFile:  &selectedFile,
	}
	if allowChatFindShortcut(withFilePreview, "chat", false) {
		t.Fatal("unfocused chat PageShortcut should yield to open file preview")
	}
	if !allowChatFindShortcut(withFilePreview, "chat", true) {
		t.Fatal("focused conversation area should still allow chat find when file preview is open")
	}
}

func TestPendingChatSearchHandoffConsumesSplitStreamingSnapshot(t *testing.T) {
	t.Run("consumes when DurableMessages is non-empty and HistoryReady is false", func(t *testing.T) {
		sizes := DefaultLayout()
		sizes.queueChatSearchHandoff(9, sidebar.SearchResultSelection{
			SessionID: "s-split",
			Query:     "LocateCursor",
			Snippet:   "...LocateCursor split hit...",
		})

		// Empty split snapshot with HistoryReady=false must still wait.
		emptySnap := session.ViewState{
			SelectedID:     "s-split",
			HistoryReady:   false,
			HistoryLoading: false,
			WorkspaceLayout: session.WorkspaceLayoutState{
				HostGeneration: 9,
			},
		}
		if got := sizes.consumeChatSearchHandoff(&emptySnap); got != nil {
			t.Fatalf("consumed handoff on empty split snapshot: %+v", got)
		}

		// Split-streaming snapshot: Messages == nil, DurableMessages non-empty, HistoryReady == false.
		splitSnap := session.ViewState{
			SelectedID:     "s-split",
			HistoryReady:   false,
			HistoryLoading: false,
			WorkspaceLayout: session.WorkspaceLayoutState{
				HostGeneration: 9,
			},
			Messages: nil,
			DurableMessages: []session.Message{
				{ID: "d1", Seq: 1, Role: "assistant", Kind: session.MessageKindText, Body: "LocateCursor split hit"},
			},
		}
		got := sizes.consumeChatSearchHandoff(&splitSnap)
		if got == nil {
			t.Fatal("expected handoff to be consumed for split-streaming snapshot with DurableMessages")
		}
		if got.Query != "LocateCursor" || got.Snippet != "...LocateCursor split hit..." {
			t.Fatalf("unexpected handoff payload: %+v", got)
		}
		if again := sizes.consumeChatSearchHandoff(&splitSnap); again != nil {
			t.Fatalf("expected one-shot handoff consumption, got %+v", again)
		}
	})

	t.Run("consumes when only StreamingTail is non-empty and HistoryReady is false", func(t *testing.T) {
		sizes := DefaultLayout()
		sizes.queueChatSearchHandoff(11, sidebar.SearchResultSelection{
			SessionID: "s-tail",
			Query:     "StreamingToken",
		})
		tailSnap := session.ViewState{
			SelectedID:     "s-tail",
			HistoryReady:   false,
			HistoryLoading: false,
			WorkspaceLayout: session.WorkspaceLayoutState{
				HostGeneration: 11,
			},
			Messages: nil,
			StreamingTail: []session.Message{
				{ID: "st1", Seq: 1, Role: "assistant", Kind: session.MessageKindText, Streaming: true, Body: "StreamingToken"},
			},
		}
		got := sizes.consumeChatSearchHandoff(&tailSnap)
		if got == nil || got.Query != "StreamingToken" {
			t.Fatalf("expected handoff to be consumed for StreamingTail snapshot, got %+v", got)
		}
	})
}
