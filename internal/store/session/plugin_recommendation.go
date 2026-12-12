package session

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"whaleisle/internal/dsh"
)

const officialPluginAction = "enable_official_plugin"

// PluginRecommendation is display data for a logged, Host-verified optional
// bundle. It intentionally exposes no shared actions, links or install specs.
type PluginRecommendation struct {
	Status, Package    string
	Title, Description json.RawMessage
	Enabled            bool
}

// PluginProposal is a root tool-call receipt, not an Agent-supplied address.
type PluginProposal struct {
	id                 string
	callSeq, resultSeq float64
}

func OfficialPluginProposal(call *ToolCallView) (PluginProposal, bool) {
	if call == nil || call.Name != "propose_action" || call.ParentCallID != "" || call.State != "ok" ||
		call.Call == nil || call.Result == nil || call.Call.Streaming || call.Result.Streaming ||
		call.Call.Seq <= 0 || call.Result.Seq <= call.Call.Seq || !recommendationID(call.CallID) {
		return PluginProposal{}, false
	}
	if !isOfficialPluginAction(call.Arguments) {
		return PluginProposal{}, false
	}
	return PluginProposal{call.CallID, call.Call.Seq, call.Result.Seq}, true
}

func recommendationID(id string) bool {
	return id != "" && len(id) <= 256 && strings.TrimSpace(id) == id &&
		strings.IndexFunc(id, unicode.IsControl) == -1
}

func officialProposalName(arguments string) string {
	if len(arguments) > 16<<10 {
		return ""
	}
	var a struct {
		Action  string
		Details struct{ Name string }
	}
	if json.Unmarshal([]byte(arguments), &a) != nil || a.Action != officialPluginAction ||
		len(a.Details.Name) > 214 {
		return ""
	}
	return strings.TrimSpace(a.Details.Name)
}

func isOfficialPluginAction(arguments string) bool {
	return officialProposalName(arguments) != ""
}

func (s *Store) currentPluginProposalLocked(client *dsh.Client, shown ViewState, card PluginProposal) string {
	if client == nil || s.client != client || shown.SelectedID == "" || shown.PlanHistoryBinding == "" ||
		!s.historyReady || s.selectedID != shown.SelectedID || s.planHistoryBinding != shown.PlanHistoryBinding ||
		s.composerHostGeneration != shown.ComposerHostGeneration || s.followGeneration != shown.ComposerSessionGeneration ||
		!recommendationID(card.id) {
		return ""
	}
	name := ""
	result := false
	for _, row := range s.messages {
		if row.Streaming || row.Kind != MessageKindTool || (row.Seq != card.callSeq && row.Seq != card.resultSeq) {
			continue
		}
		part, ok := readToolLifecyclePart(row)
		if !ok || part.id != card.id {
			continue
		}
		switch {
		case row.Seq == card.callSeq && part.eventType == "tool/call" && part.name == "propose_action":
			name = officialProposalName(part.args)
		case row.Seq == card.resultSeq && part.eventType == "tool/result" && part.state == "ok":
			result = true
		}
	}
	if !result {
		return ""
	}
	return name
}

// StartPluginRecommendationReview performs only the describe RPC on explicit
// activation. The request contains the followed root and proposal identity;
// the Host independently authenticates the live root and its official catalog.
func (s *Store) StartPluginRecommendationReview(view ViewState, card PluginProposal, onDone func(PluginRecommendation)) bool {
	s.mu.Lock()
	client := s.client
	name := s.currentPluginProposalLocked(client, view, card)
	s.mu.Unlock()
	if name == "" {
		return false
	}
	// Copy only authority coordinates, not the conversation or its payloads.
	shown := ViewState{SelectedID: view.SelectedID, PlanHistoryBinding: view.PlanHistoryBinding,
		ComposerHostGeneration: view.ComposerHostGeneration, ComposerSessionGeneration: view.ComposerSessionGeneration}
	stillCurrent := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.currentPluginProposalLocked(client, shown, card) == name
	}
	go func() {
		out := PluginRecommendation{Status: "unavailable"}
		if !stillCurrent() {
			out.Status = "stale"
			onDone(out)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var reply struct {
			Status             string
			Title, Description json.RawMessage
			Enabled            *bool
		}
		if err := client.Call(ctx, "pluginRecommendations/describe", map[string]string{"agentId": shown.SelectedID, "callId": card.id}, &reply); err == nil &&
			reply.Status == "available" && reply.Enabled != nil && len(reply.Title) > 0 && len(reply.Title) <= 8<<10 &&
			len(reply.Description) <= 36<<10 {
			out = PluginRecommendation{Status: "available", Package: name, Title: reply.Title, Description: reply.Description, Enabled: *reply.Enabled}
		}
		if !stillCurrent() {
			out = PluginRecommendation{Status: "stale"}
		}
		onDone(out)
	}()
	return true
}
