package session

import (
	"context"
	"encoding/json"
	"strings"

	"whaleisle/internal/dsh"
)

// WatchControl opens session/control and records the latest control frame type.
func (s *Store) WatchControl(ctx context.Context) {
	s.mu.Lock()
	run, changed := s.beginControlWatchLocked(ctx)
	s.mu.Unlock()
	if changed {
		s.fire()
	}
	if run != nil {
		go run()
	}
}

// beginControlWatchLocked shares the existing single reader with every
// selected-session entry point. Admission stays under the selection/Host lock;
// callers launch only the captured reader after publishing their state.
func (s *Store) beginControlWatchLocked(ctx context.Context) (func(), bool) {
	mux := s.mux
	client := s.client
	sessionID := s.selectedID
	if mux != nil && sessionID != "" && ctx.Err() == nil &&
		s.controlWatchStreamCtx != nil && s.controlWatchStreamCtx.Err() == nil &&
		s.controlWatchClient == client && s.controlWatchMux == mux &&
		s.controlWatchHost == s.eventsGeneration && s.controlWatchParentCtx == ctx {
		return nil, false
	}
	changed := s.controlNote != ""
	s.controlNote = ""
	if changed {
		s.invalidateViewLocked()
	}
	if mux == nil || sessionID == "" || ctx.Err() != nil {
		if s.controlCancel != nil {
			s.controlCancel()
			s.controlCancel = nil
		}
		s.controlWatchStreamCtx = nil
		return nil, changed
	}
	if s.controlCancel != nil {
		s.controlCancel()
		s.controlCancel = nil
	}
	fctx, cancel := context.WithCancel(ctx)
	s.controlCancel = cancel
	s.controlWatchStreamCtx = fctx
	s.controlWatchParentCtx = ctx
	s.controlWatchClient = client
	s.controlWatchMux = mux
	s.controlWatchHost = s.eventsGeneration
	return func() { s.runControlWatch(fctx, client, mux, "") }, changed
}

func (s *Store) controlWatchCurrentLocked(ctx context.Context, client *dsh.Client, mux *dsh.Mux, sessionID string) bool {
	if ctx.Err() != nil || s.client != client || s.mux != mux || s.selectedID == "" {
		return false
	}
	return sessionID == "" || s.selectedID == sessionID
}

func (s *Store) runControlWatch(ctx context.Context, client *dsh.Client, mux *dsh.Mux, sessionID string) {
	defer func() {
		s.mu.Lock()
		if s.controlWatchStreamCtx == ctx {
			s.controlWatchStreamCtx = nil
		}
		s.mu.Unlock()
	}()
	var catalogOwner sidebarCatalogOwner
	s.mu.Lock()
	current := s.controlWatchCurrentLocked(ctx, client, mux, sessionID)
	if current {
		catalogOwner = s.beginSidebarCatalogWatchLocked(ctx, client, mux)
	}
	s.mu.Unlock()
	if current {
		s.fire()
		defer s.finishSidebarCatalogWatch(catalogOwner)
	}
	// Captured readers keep the existing launch contract even after navigation;
	// the receive fence discards their frames. Only the current reader owns IDs.
	if err := mux.Dial(ctx); err != nil {
		return
	}
	// session/control re-subscribes while the Host activates it, after a clean
	// end and after an overflow; each subscription opens with a baseline.
	var pace dsh.Resubscriber
	for {
		stream, err := mux.Open(ctx, "session/control", map[string]any{"args": map[string]any{}})
		if err != nil {
			return
		}
		retry := s.readControlWatch(ctx, client, mux, sessionID, catalogOwner, stream, &pace)
		stream.Cancel()
		if !retry || pace.Wait(ctx) != nil {
			return
		}
		s.mu.Lock()
		current := s.controlWatchCurrentLocked(ctx, client, mux, sessionID)
		s.mu.Unlock()
		if !current {
			return
		}
	}
}

// readControlWatch folds one session/control subscription and reports whether
// the watch should open again.
func (s *Store) readControlWatch(ctx context.Context, client *dsh.Client, mux *dsh.Mux, sessionID string, catalogOwner sidebarCatalogOwner, stream *dsh.Stream, pace *dsh.Resubscriber) bool {
	for {
		raw, err := stream.Recv(ctx)
		if err != nil {
			return ctx.Err() == nil && dsh.Resubscribable(err)
		}
		pace.Reset()
		var head struct {
			Type      string          `json:"type"`
			SessionID string          `json:"sessionId"`
			Seq       *float64        `json:"seq"`
			Key       string          `json:"key"`
			Value     json.RawMessage `json:"value"`
			Changes   []struct {
				Key string          `json:"key"`
				Val json.RawMessage `json:"val"`
			} `json:"changes"`
		}
		if json.Unmarshal(raw, &head) != nil {
			continue
		}
		note := strings.TrimSpace(head.Type)
		if note == "" {
			note = truncateRunes(string(raw), 80)
		}
		var baselineProjections map[string]agentNavigationProjection
		var baselineOK bool
		if head.Type == "baseline" {
			var b struct {
				Projections map[string]agentNavigationProjection `json:"projections"`
			}
			if json.Unmarshal(head.Value, &b) == nil && b.Projections != nil {
				baselineProjections = b.Projections
				baselineOK = true
			}
		}
		s.mu.Lock()
		if !s.controlWatchCurrentLocked(ctx, client, mux, sessionID) {
			s.mu.Unlock()
			return false
		}
		switch head.Type {
		case "baseline":
			s.applyControlBaselineMapLocked(catalogOwner, raw, baselineProjections, baselineOK)
		case "projection":
			if head.Changes == nil {
				s.applyControlProjectionKeyLocked(catalogOwner, head.Key, raw)
			} else if head.SessionID != "" && head.Seq != nil {
				for _, change := range head.Changes {
					if change.Key == "" || len(change.Val) == 0 {
						continue
					}
					frame, err := json.Marshal(map[string]any{
						"type": head.Type, "sessionId": head.SessionID, "seq": *head.Seq,
						"key": change.Key, "value": change.Val,
					})
					if err == nil {
						s.applyControlProjectionKeyLocked(catalogOwner, change.Key, frame)
					}
				}
			}
		default:
			s.applySidebarCatalogControlLocked(catalogOwner, raw)
			s.applySubagentCatalogControlLocked(raw)
			s.applyAgentNavigationControlLocked(raw)
			s.applySessionPresentationControlLocked(raw)
			s.applySessionSubagentIdentityControlLocked(raw)
			s.applyCostControlLocked(raw)
			s.applyAgentMetricsControlLocked(raw)
			s.applyQueueControlLocked(raw)
			s.applyQuestionControlLocked(raw)
			s.applyPermissionControlLocked(raw)
			s.applyModelControlLocked(raw)
			s.applyContextControlLocked(raw)
			s.applyPlanModeControlLocked(raw)
			s.applyImageLimitControlLocked(raw)
			s.applyHistoryOutlineControlLocked(raw)
		}
		if s.controlNote != note {
			s.controlNote = note
			s.invalidateViewLocked()
		}
		s.mu.Unlock()
		s.fire()
	}
}

func (s *Store) applyControlProjectionKeyLocked(catalogOwner sidebarCatalogOwner, key string, raw json.RawMessage) {
	switch key {
	case "actionCards":
		var frame struct {
			SessionID string
			Seq       *float64
			Value     json.RawMessage
		}
		if json.Unmarshal(raw, &frame) == nil && frame.SessionID == s.selectedID && frame.Seq != nil {
			s.applyPluginProposalsLocked(frame.Value, *frame.Seq)
		}
	case "subagentCatalog":
		s.applySidebarCatalogControlLocked(catalogOwner, raw)
		s.applySubagentCatalogControlLocked(raw)
		s.applyAgentNavigationControlLocked(raw)
	case "imageLimits":
		s.applyAgentNavigationControlLocked(raw)
		s.applyImageLimitControlLocked(raw)
	case "sessionListMetadata":
		s.applySessionPresentationControlLocked(raw)
	case "subagent":
		s.applySessionSubagentIdentityControlLocked(raw)
	case "billedUsage":
		s.applyCostControlLocked(raw)
	case "tokenUsage", "subagentTiming":
		s.applyAgentMetricsControlLocked(raw)
	case "inbox":
		s.applyQueueControlLocked(raw)
		s.applyQuestionControlLocked(raw)
	case "userQuestions":
		s.applyQuestionControlLocked(raw)
	case "permissions":
		s.applyPermissionControlLocked(raw)
	case "modelSelection":
		s.applyModelControlLocked(raw)
	case "contextPressure", "contextBreakdown":
		s.applyContextControlLocked(raw)
	case "plan":
		s.applyPlanModeControlLocked(raw)
	case "turnOutline":
		s.applyHistoryOutlineControlLocked(raw)
	}
}

func (s *Store) applyControlBaselineMapLocked(catalogOwner sidebarCatalogOwner, raw json.RawMessage, projections map[string]agentNavigationProjection, ok bool) {
	s.invalidateViewLocked()
	if !ok {
		return
	}
	if s.sidebarCatalogCurrentLocked(catalogOwner) {
		n := &s.sidebarCatalog
		next := make(map[string]sessionSidebarChildIDs, len(projections))
		validAll := true
		for id, p := range projections {
			if strings.TrimSpace(id) == "" || !validSidebarCatalogSeq(p.AsOfSeq) {
				validAll = false
				break
			}
			ids, known, valid := decodeSidebarCatalogValues(p.Values)
			if !valid {
				validAll = false
				break
			}
			cut := sessionSidebarChildIDs{IDs: ids, Known: known, Seq: *p.AsOfSeq}
			if old, exists := n.ByParent[id]; exists && (old.Seq > cut.Seq || old.Seq == cut.Seq && known) {
				cut = old
			}
			next[id] = cut
		}
		if validAll {
			n.ByParent, n.Baseline = next, true
		}
	}
	if s.agentNavigationOwnedLocked() {
		s.applyAgentNavigationControlLocked(raw)
	}
	itemIdx := make(map[string]int, len(s.items))
	for i := range s.items {
		itemIdx[s.items[i].SessionID] = i
	}
	for id, p := range projections {
		seq := 0.0
		hasSeq := p.AsOfSeq != nil
		if hasSeq {
			seq = *p.AsOfSeq
		}
		if hasSeq {
			if presentation, known := presentationFromValues(p.Values); known {
				if i, exists := itemIdx[id]; exists {
					next := Item{Presentation: presentation, presentationKnown: true, presentationKind: "sequenced", presentationSeq: seq}
					mergeSessionPresentation(&next, s.items[i])
					s.items[i].Presentation = next.Presentation
					s.items[i].presentationKnown, s.items[i].presentationKind, s.items[i].presentationSeq = next.presentationKnown, next.presentationKind, next.presentationSeq
				}
			}
			if identity, known := subagentIdentityFromValues(p.Values); known && id != "" {
				next := Item{SessionID: id, SubagentIdentity: identity, subagentIdentityKnown: true, subagentIdentityKind: "sequenced", subagentIdentitySeq: seq}
				if i, exists := itemIdx[id]; exists {
					mergeSessionSubagentIdentity(&next, s.items[i])
					s.syncSessionSubagentIdentityLocked(&next)
					s.items[i].SubagentIdentity = next.SubagentIdentity
					s.items[i].subagentIdentityKnown, s.items[i].subagentIdentityKind, s.items[i].subagentIdentitySeq = next.subagentIdentityKnown, next.subagentIdentityKind, next.subagentIdentitySeq
				} else {
					s.syncSessionSubagentIdentityLocked(&next)
				}
			}
			if i, exists := itemIdx[id]; exists && validSidebarCatalogSeq(p.AsOfSeq) {
				next := decodeAgentMetrics(p.Values, seq)
				m := &s.items[i].AgentMetrics
				if !m.Ready || seq >= m.TokenSeq {
					m.Tokens = next.Tokens
					m.TokenSeq = seq
				}
				if !m.Ready || seq >= m.TimingSeq {
					m.Timing = next.Timing
					m.Completed = next.Completed
					m.TimingSeq = seq
				}
				m.Ready = true
			}
		}
		s.applyCostBaselineLocked(id, seq, p.Values)
		s.applySubagentCatalogValuesLocked(id, p.Values)
		s.applyQuestionValuesForSessionLocked(id, p.Values, seq)
		if hasSeq && s.selectedID != "" && id == s.selectedID {
			s.applyQueueValuesLocked(p.Values, seq)
			s.applyPermissionValuesLocked(p.Values, seq)
			s.applyPluginProposalValuesLocked(p.Values, seq)
			s.applyModelValuesLocked(p.Values, seq)
			s.applyContextValuesLocked(p.Values, seq)
			s.applyPlanModeValuesLocked(p.Values, seq)
			s.applyImageLimitValuesLocked(p.Values, seq)
			s.applyHistoryOutlineValuesLocked(p.Values, seq)
		}
	}
}

func (s *Store) applySubagentCatalogControlLocked(raw json.RawMessage) {
	var frame struct {
		Type      string          `json:"type"`
		SessionID string          `json:"sessionId"`
		Key       string          `json:"key"`
		Value     json.RawMessage `json:"value"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return
	}
	switch frame.Type {
	case "projection":
		sessionID := strings.TrimSpace(frame.SessionID)
		if frame.Key != "subagentCatalog" || sessionID == "" {
			return
		}
		if entries, ok := parseSubagentCatalogEntries(sessionID, frame.Value); ok {
			s.setSubagentCatalogLocked(sessionID, entries)
		}
	case "baseline":
		var b struct {
			Projections map[string]agentNavigationProjection `json:"projections"`
		}
		if json.Unmarshal(frame.Value, &b) != nil || b.Projections == nil {
			return
		}
		for id, p := range b.Projections {
			s.applySubagentCatalogValuesLocked(id, p.Values)
		}
	}
}
