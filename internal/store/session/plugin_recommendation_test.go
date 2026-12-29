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
			frame.Payload.Args["agentId"] != "root-fixture" || frame.Payload.Args["cardId"] != "confirmed-proposal" {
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

func TestProjectedRecommendationBindsDurableMessageAndCurrentHostProposal(t *testing.T) {
	var calls atomic.Int32
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://plugin-review-fixture.invalid"}, HTTP: &http.Client{Transport: composerRegressionTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		var frame struct {
			Payload struct{ Args map[string]string }
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(raw, &frame) != nil || r.URL.Path != "/api/pluginRecommendations/describe" ||
			len(frame.Payload.Args) != 2 || frame.Payload.Args["agentId"] != "root" || frame.Payload.Args["cardId"] != "message-1" {
			t.Errorf("unexpected recommendation read: %s %s", r.URL.Path, raw)
		}
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		return composerRegressionReply(r, map[string]any{"status": "available", "enabled": false, "title": "Host verified"})
	})}}
	s := New()
	s.Attach(client, nil)
	t.Cleanup(s.Detach)
	s.selectedID = "root"
	s.applyFollowFrame(json.RawMessage(`{"type":"snapshot","cursor":7,"records":[{"type":"event","event":{"type":"assistant/message","seq":7,"data":{"message":{"id":"message-1","content":[{"type":"text","text":"Review"}]}}}}],"projections":{"asOfSeq":7,"values":{"actionCards":{"proposals":{"message-1":{"action":"enable_official_plugin","cardId":"message-1","details":{"name":"@fixture/optional"}}}}}}}`))
	view := s.Snapshot()
	if len(view.Messages) != 1 {
		t.Fatalf("lost durable message: %+v", view.Messages)
	}
	message := view.Messages[0]
	card, ok := view.PluginProposalFor(message)
	if !ok || calls.Load() != 0 {
		t.Fatal("the follow snapshot did not expose a passive recommendation")
	}
	message.Streaming = true
	if _, ok := view.PluginProposalFor(message); ok {
		t.Fatal("streaming prose was actionable")
	}
	done := make(chan PluginRecommendation, 1)
	if !s.StartPluginRecommendationReview(view, card, func(r PluginRecommendation) { done <- r }) {
		t.Fatal("explicit review failed")
	}
	select {
	case result := <-done:
		if result.Status != "available" || result.Package != "@fixture/optional" {
			t.Fatal(result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("review did not return")
	}
	s.mu.Lock()
	s.applyControlProjectionKeyLocked(sidebarCatalogOwner{}, "actionCards", json.RawMessage(`{"type":"projection","key":"actionCards","sessionId":"root","seq":9,"value":{"proposals":{}}}`))
	s.mu.Unlock()
	if s.StartPluginRecommendationReview(view, card, func(PluginRecommendation) { t.Error("retired recommendation completed") }) || calls.Load() != 1 {
		t.Fatal("old view authorized a retired proposal")
	}
}
