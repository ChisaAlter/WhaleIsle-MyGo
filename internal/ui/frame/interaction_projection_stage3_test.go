package frame

import (
	"encoding/json"
	"testing"

	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
)

func TestSyncSessionInteractionsAndSidebarPendingStatusesCacheAcrossSteadyFrames(t *testing.T) {
	sessions := session.New()
	interactions := interaction.New()

	// Seed a selected session with a continued projected question and empty inbox.
	// Use Snapshot() so HistoryProjectionKey() is valid, matching production frames.
	questions := json.RawMessage(`{"active":[{"callId":"call-s3","state":"continued","questions":[{"id":"q1","question":"Pick","options":[{"label":"Yes (Recommended)"},{"label":"No"}]}]}],"settled":[]}`)
	inbox := json.RawMessage(`{"next-step":[],"next-turn":[]}`)
	sessions.Attach(nil, nil)
	snap := sessions.Snapshot()
	_ = snap

	// Drive SyncSessionInteractions and sidebarPendingStatuses across steady frames
	// directly with a hand-synced projection first, then verify repeated calls do
	// zero redundant JSON parses or per-agent projection rebuilds.
	interactions.SyncProjectedQuestions("sess-1", questions, inbox, 5, 5)
	baseParses := interactions.ProjectedQuestionParses()
	m := Model{Store: sessions, Interactions: interactions}

	firstStatuses := sidebarPendingStatuses(m)
	if firstStatuses["sess-1"] != "question" {
		t.Fatalf("sidebarPendingStatuses = %v, want sess-1=question", firstStatuses)
	}
	firstSnap := interactions.SnapshotForAgent("sess-1")
	if len(firstSnap.Pending) != 1 {
		t.Fatalf("expected 1 pending continued card, got %+v", firstSnap.Pending)
	}
	baseBuilds := interactions.AgentProjectionBuilds()

	for range 10 {
		SyncSessionInteractions(sessions, interactions, sessions.Snapshot())
		statuses := sidebarPendingStatuses(m)
		if statuses["sess-1"] != "question" {
			t.Fatalf("steady frame sidebar status drifted: %v", statuses)
		}
		if len(interactions.SnapshotForAgent("sess-1").Pending) != 1 {
			t.Fatal("steady frame lost pending card")
		}
	}
	if got := interactions.ProjectedQuestionParses(); got != baseParses {
		t.Fatalf("steady frames re-parsed projected questions: %d -> %d", baseParses, got)
	}
	if got := interactions.AgentProjectionBuilds(); got != baseBuilds {
		t.Fatalf("steady frames rebuilt agent projection: %d -> %d", baseBuilds, got)
	}

	// Mutating interaction state (settling the question) invalidates both caches immediately.
	settled := json.RawMessage(`{"active":[],"settled":[{"callId":"call-s3"}]}`)
	interactions.SyncProjectedQuestions("sess-1", settled, inbox, 6, 6)
	afterStatuses := sidebarPendingStatuses(m)
	if afterStatuses["sess-1"] != "" {
		t.Fatalf("settled card still advertised in sidebarPendingStatuses: %v", afterStatuses)
	}
	if len(interactions.SnapshotForAgent("sess-1").Pending) != 0 {
		t.Fatal("settled card remained in SnapshotForAgent")
	}
}
