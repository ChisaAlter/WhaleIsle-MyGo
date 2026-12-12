package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
)

func TestOfficialPluginRecommendationIsAnExplicitCurrentSessionRead(t *testing.T) {
	var calls atomic.Int32
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://plugin-review-fixture.invalid"}, HTTP: &http.Client{Transport: openInAppTestTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		var frame struct {
			Method, RPCID string
			Payload       struct{ Args map[string]string }
		}
		if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
			return nil, err
		}
		if frame.Method != "pluginRecommendations/describe" || len(frame.Payload.Args) != 2 ||
			frame.Payload.Args["agentId"] != "root-fixture" || frame.Payload.Args["callId"] != "confirmed-proposal" {
			t.Errorf("unexpected write or scope: %s %v", frame.Method, frame.Payload.Args)
		}
		body := fmt.Sprintf(`{"type":"server-response","rpcId":%q,"result":{"ok":true,"value":{"status":"available","title":{"en":"Fixture optional plugin"},"description":"Local catalog metadata","enabled":false}}}`, frame.RPCID)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	s := New()
	s.Attach(client, nil)
	t.Cleanup(s.Detach)
	call := Message{Kind: MessageKindTool, Seq: 91, EventType: "tool/call", Raw: json.RawMessage(`{"type":"tool/call","seq":91,"data":{"name":"propose_action","callId":"confirmed-proposal","arguments":"{\"action\":\"enable_official_plugin\",\"title\":\"Fixture optional plugin\",\"brief\":\"Local synthetic metadata\",\"details\":{\"name\":\"@fixture/optional\"}}"}}`)}
	result := Message{Kind: MessageKindTool, Seq: 92, EventType: "tool/result", Raw: json.RawMessage(`{"type":"tool/result","seq":92,"data":{"message":{"toolCallId":"confirmed-proposal","content":[{"type":"text","text":"Accepted"}]}}}`)}
	s.mu.Lock()
	s.selectedID, s.planHistoryBinding, s.historyReady = "root-fixture", "fixture-follow-owner", true
	s.messages = []Message{call, result}
	view := ViewState{SelectedID: s.selectedID, PlanHistoryBinding: s.planHistoryBinding, ComposerHostGeneration: s.composerHostGeneration, ComposerSessionGeneration: s.followGeneration}
	s.mu.Unlock()
	projection := ProjectToolMessages([]Message{call, result})
	proposal, ok := OfficialPluginProposal(projection[0].Tool)
	if !ok || calls.Load() != 0 {
		t.Fatal("projecting a durable recommendation must not perform a request")
	}
	finished := make(chan PluginRecommendation, 1)
	if !s.StartPluginRecommendationReview(view, proposal, func(out PluginRecommendation) { finished <- out }) {
		t.Fatal("the current explicit review was not admitted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	select {
	case v := <-finished:
		if v.Status != "available" || v.Package != "@fixture/optional" || !strings.Contains(string(v.Title), "Fixture optional plugin") {
			t.Fatalf("wrong Host review: %+v", v)
		}
	case <-ctx.Done():
		t.Fatal("explicit review did not settle")
	}
	view.ComposerSessionGeneration++
	if s.StartPluginRecommendationReview(view, proposal, func(PluginRecommendation) { t.Error("stale owner started a review") }) || calls.Load() != 1 {
		t.Fatal("the review was repeated or admitted for a different generation")
	}
}
