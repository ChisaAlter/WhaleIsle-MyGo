package interaction

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"whaleisle/internal/dsh"
)

func TestScopedPlanRefusedReceiptCannotRetry(t *testing.T) {
	var calls atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			RPCID string `json:"rpcId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": request.RPCID, "result": map[string]any{"ok": true, "value": false}})
	}))
	defer fake.Close()
	s := New()
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: fake.URL}}
	s.AttachClient(client, nil)
	scope := &submissionFixtureScope{client: client, ctx: context.Background(), agent: "A"}
	scope.active.Store(true)
	scoped := NewScopedStore(s, scope)
	s.SyncProjectedQuestions("A", json.RawMessage(`{"active":[{"callId":"fixture-call","state":"continued","questions":[{"id":"q","question":"Review","detail":"# Fixture","intent":{"kind":"plan-review","approve":"Continue fixture","callId":"plan"},"options":[{"label":"Continue fixture"}]}]}],"settled":[]}`), emptyInboxFixture)
	snap := s.SnapshotForAgent("A")
	if len(snap.Pending) != 1 {
		t.Fatalf("fixture did not reconstruct plan: %+v", snap.Pending)
	}
	id := snap.Pending[0].EventID
	scoped.ApprovePlanReview(id)
	awaitQuestionFixture(t, func() bool {
		current := s.SnapshotForAgent("A")
		return len(current.Pending) == 1 && current.Pending[0].Error != nil && current.Pending[0].Error.Text == PlanReplyNoLongerAccepted
	})
	scoped.Retry(id)
	current := s.SnapshotForAgent("A")
	if calls.Load() != 1 || current.Pending[0].Sending || current.QuestionCards[id].PlanReviewCanRetry {
		t.Fatal("definite refusal offered or triggered another delivery")
	}
}
