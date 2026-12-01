package frame

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
)

type stage3RoundTripFunc func(*http.Request) (*http.Response, error)

func (f stage3RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func stage3JSONReply(r *http.Request, value any) (*http.Response, error) {
	var body struct {
		RPCID string `json:"rpcId"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	raw, _ := json.Marshal(map[string]any{
		"type":   "server-response",
		"rpcId":  body.RPCID,
		"result": map[string]any{"ok": true, "value": value},
	})
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
		Request:    r,
	}, nil
}

func stage3ProjectionValues(t *testing.T, raw string) api.SessionListValueItemsItemProjectionsValues {
	t.Helper()
	var values api.SessionListValueItemsItemProjectionsValues
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		t.Fatalf("unmarshal projection values: %v", err)
	}
	return values
}

func TestSyncSessionInteractionsAndSidebarPendingStatusesCacheAcrossSteadyFrames(t *testing.T) {
	var (
		mu   sync.Mutex
		rows []api.SessionListValueItemsItem
	)
	setListPayload := func(asOfSeq float64, valuesJSON string) {
		mu.Lock()
		defer mu.Unlock()
		rows = []api.SessionListValueItemsItem{{
			SessionId:      "sess-1",
			AgentAvailable: true,
			Projections: &api.SessionListValueItemsItemProjections{
				Kind:    "sequenced",
				AsOfSeq: asOfSeq,
				Values:  stage3ProjectionValues(t, valuesJSON),
			},
		}}
	}

	emptyFace := `{"userQuestions":{"active":[],"settled":[]},"inbox":{"next-step":[],"next-turn":[]}}`
	continuedFace := `{"userQuestions":{"active":[{"callId":"call-s3","state":"continued","questions":[{"id":"q1","question":"Pick","options":[{"label":"Yes (Recommended)"},{"label":"No"}]}]}],"settled":[]},"inbox":{"next-step":[],"next-turn":[]}}`
	settledFace := `{"userQuestions":{"active":[],"settled":[{"callId":"call-s3"}]},"inbox":{"next-step":[],"next-turn":[]}}`

	setListPayload(1, emptyFace)
	client := &dsh.Client{
		Endpoint: dsh.Endpoint{Origin: "http://stage3-projection.invalid"},
		HTTP: &http.Client{Transport: stage3RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/session/list":
				mu.Lock()
				cur := append([]api.SessionListValueItemsItem(nil), rows...)
				mu.Unlock()
				return stage3JSONReply(r, api.SessionListValue{Items: cur})
			default:
				return stage3JSONReply(r, map[string]any{})
			}
		})},
	}

	sessions := session.New()
	sessions.Select("sess-1")
	sessions.Attach(client, nil)
	interactions := interaction.New()
	interactions.AttachClient(client, nil)

	refreshAndWait := func(wantSubstr string, wantSeq float64) session.ViewState {
		t.Helper()
		sessions.RefreshList(context.Background())
		deadline := time.Now().Add(2 * time.Second)
		for {
			s := sessions.Snapshot()
			if s.SelectedID == "sess-1" && s.QuestionProjection.QuestionsSeq == wantSeq && strings.Contains(string(s.QuestionProjection.Questions), wantSubstr) {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatalf("RefreshList did not publish seq=%v substr=%q: got seq=%v questions=%s",
					wantSeq, wantSubstr, s.QuestionProjection.QuestionsSeq, string(s.QuestionProjection.Questions))
			}
			time.Sleep(2 * time.Millisecond)
		}
	}

	// Capture snap1 BEFORE the new question card arrives.
	snap1 := refreshAndWait(`"active":[]`, 1)

	// Now Host delivers a new continued question card for the selected session,
	// advancing session.Store's projection state BEFORE snap1 is synced.
	setListPayload(5, continuedFace)
	snap2 := refreshAndWait(`"call-s3"`, 5)

	// Trigger chain A regression: syncing the OLD snap1 first must record only
	// snap1's cohesive projection watermark (never the store's live revision),
	// so syncing snap2 immediately afterward MUST materialize the new card.
	SyncSessionInteractions(sessions, interactions, snap1)
	if len(interactions.SnapshotForAgent("sess-1").Pending) != 0 {
		t.Fatal("old snap1 unexpectedly produced a pending card")
	}
	SyncSessionInteractions(sessions, interactions, snap2)
	if got := interactions.SnapshotForAgent("sess-1"); len(got.Pending) != 1 || got.Pending[0].CallID != "call-s3" {
		t.Fatalf("new question card from snap2 was swallowed after syncing snap1: %+v", got.Pending)
	}

	m := Model{Store: sessions, Interactions: interactions}
	if statuses := sidebarPendingStatuses(m); statuses["sess-1"] != "question" {
		t.Fatalf("sidebarPendingStatuses = %v, want sess-1=question", statuses)
	}

	// Steady frames with snap2 perform zero redundant JSON parses or rebuilds.
	baseParses := interactions.ProjectedQuestionParses()
	baseBuilds := interactions.AgentProjectionBuilds()
	for range 10 {
		SyncSessionInteractions(sessions, interactions, snap2)
		if statuses := sidebarPendingStatuses(m); statuses["sess-1"] != "question" {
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

	// Out-of-order concurrent arrival: once newer snap3 (settled) has synced,
	// a delayed caller passing older snap2 must be rejected without regressing
	// state or re-parsing JSON.
	setListPayload(6, settledFace)
	snap3 := refreshAndWait(`"settled":[{"callId":"call-s3"`, 6)
	SyncSessionInteractions(sessions, interactions, snap3)
	if len(interactions.SnapshotForAgent("sess-1").Pending) != 0 {
		t.Fatal("settled snap3 did not clear pending card")
	}
	if statuses := sidebarPendingStatuses(m); statuses["sess-1"] != "" {
		t.Fatalf("settled card still advertised in sidebarPendingStatuses: %v", statuses)
	}
	parsesAfterSettle := interactions.ProjectedQuestionParses()
	SyncSessionInteractions(sessions, interactions, snap2)
	if len(interactions.SnapshotForAgent("sess-1").Pending) != 0 {
		t.Fatal("stale out-of-order snap2 resurrected settled card")
	}
	if got := interactions.ProjectedQuestionParses(); got != parsesAfterSettle {
		t.Fatalf("stale out-of-order snap2 triggered redundant JSON parse: %d -> %d", parsesAfterSettle, got)
	}
}
