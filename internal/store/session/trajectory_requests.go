package session

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strings"
)

type TrajectoryProviderMetadata struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}
type TrajectoryAttemptEvidence struct {
	Seq  float64         `json:"seq"`
	Type string          `json:"type"`
	Raw  json.RawMessage `json:"event"`
}
type TrajectoryLiveAttempt struct {
	Usage           map[string]float64 `json:"usage,omitempty"`
	AttemptID       string             `json:"attemptId"`
	StartedAfterSeq float64            `json:"startedAfterSeq"`
	NextIndex       int                `json:"nextIndex"`
	Stream          []json.RawMessage  `json:"stream"`
}

// A request is a recorded step/compaction operation, never an estimated model
// call. Retry identities and durable attempt sequence numbers remain explicit.
type TrajectoryRequest struct {
	ID               string                      `json:"id"`
	Purpose          string                      `json:"purpose"`
	Turn             *float64                    `json:"turn"`
	Step             *float64                    `json:"step,omitempty"`
	CompactionID     string                      `json:"compactionId,omitempty"`
	StartSeq         float64                     `json:"startSeq"`
	StartedAt        *float64                    `json:"startedAt"`
	CompletedAt      *float64                    `json:"completedAt"`
	Status           string                      `json:"status"`
	ResultSeq        *float64                    `json:"resultSeq,omitempty"`
	ReplacementSeq   *float64                    `json:"replacementSeq,omitempty"`
	ProviderMetadata *TrajectoryProviderMetadata `json:"providerMetadata,omitempty"`
	Usage            json.RawMessage             `json:"usage,omitempty"`
	RequestConfig    json.RawMessage             `json:"requestConfig,omitempty"`
	Header           *TrajectoryRequestHeader    `json:"header,omitempty"`
	Summary          string                      `json:"summary,omitempty"`
	RawOutput        *string                     `json:"rawOutput,omitempty"`
	SummaryBlocks    json.RawMessage             `json:"summaryBlocks,omitempty"`
	RawOutputBlocks  json.RawMessage             `json:"rawOutputBlocks,omitempty"`
	Error            *string                     `json:"error,omitempty"`
	Retries          []RetryAttempt              `json:"retries,omitempty"`
	Attempts         []TrajectoryAttemptEvidence `json:"attempts,omitempty"`
	LiveAttempt      *TrajectoryLiveAttempt      `json:"liveAttempt,omitempty"`
	Events           []json.RawMessage           `json:"events"`
}
type trajectoryRequestEvent struct {
	Type string   `json:"type"`
	Seq  float64  `json:"seq"`
	Time *float64 `json:"time"`
	Data struct {
		Turn, Step      *float64
		CompactionID    string          `json:"compactionId"`
		Usage           json.RawMessage `json:"usage"`
		Interrupted     bool            `json:"interrupted"`
		Error           *string         `json:"error"`
		Provider, Model string
		Summary         json.RawMessage `json:"summary"`
		RawOutput       json.RawMessage `json:"rawOutput"`
		MaxTokens       *float64        `json:"maxTokens"`
		Message         struct {
			Source TrajectoryProviderMetadata `json:"source"`
		} `json:"message"`
		Source struct{ Kind, CompactionID string } `json:"source"`
	} `json:"data"`
}

type trajectoryRequestCacheEntry struct {
	raw   string
	event trajectoryRequestEvent
	ok    bool
}

func isTrajectoryRequestCandidate(raw json.RawMessage) bool {
	if typ, ok := peekEventType(raw); ok {
		switch typ {
		case "step/start", "step/end", "assistant/message", "assistant/attempt",
			"llm/retry", "llm/retry-started",
			"compaction/start", "compaction/summary", "compaction/end",
			"user/message", "session/end", "session/end-seed":
			return true
		default:
			return false
		}
	}
	if len(raw) <= 512 {
		return true
	}
	return bytes.Contains(raw, []byte("step/")) ||
		bytes.Contains(raw, []byte("assistant/")) ||
		bytes.Contains(raw, []byte("llm/retry")) ||
		bytes.Contains(raw, []byte("compaction")) ||
		bytes.Contains(raw, []byte("session/end")) ||
		bytes.Contains(raw, []byte(`\u`))
}

func (s *Store) trajectoryRequestsLocked() []TrajectoryRequest {
	return cloneTrajectoryRequests(s.trajectoryRequestsViewLocked(), false)
}

func applyTrajectoryRequestBody(r *TrajectoryRequest, seq float64, e trajectoryRequestEvent, raw json.RawMessage) {
	d := e.Data
	r.Events = append(r.Events, append(json.RawMessage(nil), raw...))
	switch e.Type {
	case "assistant/attempt":
		r.Attempts = append(r.Attempts, TrajectoryAttemptEvidence{Seq: seq, Type: e.Type, Raw: append(json.RawMessage(nil), raw...)})
	case "assistant/message":
		r.Status = "complete"
		if d.Interrupted {
			r.Status = "error"
		}
		resSeq := e.Seq
		r.ResultSeq = &resSeq
		r.CompletedAt = trajectoryTimestamp(e.Time)
		if d.Message.Source.Model != "" || d.Message.Source.Provider != "" {
			source := d.Message.Source
			r.ProviderMetadata = &source
		}
		if len(d.Usage) > 0 && string(d.Usage) != "null" {
			r.Usage = append(json.RawMessage(nil), d.Usage...)
		}
	case "step/end":
		if r.ResultSeq == nil {
			r.Status = "error"
			r.CompletedAt = trajectoryTimestamp(e.Time)
		}
	case "llm/retry":
		var envelope struct {
			Data RetryAttempt `json:"data"`
		}
		if json.Unmarshal(raw, &envelope) == nil && envelope.Data.RetryID != "" && envelope.Data.Retry > 0 {
			retry := envelope.Data
			retry.Seq = seq
			retry.State = "scheduled"
			r.Retries = append(r.Retries, retry)
		}
	case "llm/retry-started":
		var envelope struct {
			Data RetryAttempt `json:"data"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			for i := range r.Retries {
				retry := &r.Retries[i]
				if retry.RetryID == envelope.Data.RetryID && retry.Retry == envelope.Data.Retry && retry.State == "scheduled" {
					retry.State = "started"
				}
			}
		}
	case "compaction/summary":
		resSeq := e.Seq
		r.ResultSeq = &resSeq
		r.Summary = trajectorySummaryText(d.Summary)
		r.SummaryBlocks = append(json.RawMessage(nil), d.Summary...)
		if len(d.RawOutput) > 0 && string(d.RawOutput) != "null" {
			text := trajectorySummaryText(d.RawOutput)
			r.RawOutput = &text
			r.RawOutputBlocks = append(json.RawMessage(nil), d.RawOutput...)
		}
		if d.Provider != "" || d.Model != "" {
			r.ProviderMetadata = &TrajectoryProviderMetadata{Provider: d.Provider, Model: d.Model}
			config := map[string]any{"provider": d.Provider, "model": d.Model, "purpose": "compaction"}
			if d.MaxTokens != nil {
				config["maxTokens"] = *d.MaxTokens
			}
			r.RequestConfig, _ = json.Marshal(config)
		}
		if len(d.Usage) > 0 && string(d.Usage) != "null" {
			r.Usage = append(json.RawMessage(nil), d.Usage...)
		}
	case "compaction/end":
		r.Status = "complete"
		r.CompletedAt = trajectoryTimestamp(e.Time)
		r.Error = cloneStringPtr(d.Error)
		if d.Error != nil {
			r.Status = "error"
		}
	case "user/message":
		repSeq := e.Seq
		r.ReplacementSeq = &repSeq
	}
}

func finalizeTrajectoryRequest(r *TrajectoryRequest, all []TrajectoryRequest, headers []TrajectoryRequestHeader) {
	if r.Status != "running" {
		for j := range r.Retries {
			if r.Retries[j].State == "scheduled" {
				r.Retries[j].State = "cancelled"
			}
		}
	}
	if r.Purpose != "assistant" {
		return
	}
	r.Header = nil
	r.RequestConfig = nil
	if len(headers) == 0 {
		return
	}
	upper := float64(9007199254740991)
	if r.ResultSeq != nil {
		upper = *r.ResultSeq
	} else {
		for _, next := range all {
			if next.Purpose == "assistant" && next.StartSeq > r.StartSeq && next.StartSeq < upper {
				upper = next.StartSeq - 0.5
			}
		}
	}
	for j := range headers {
		h := &headers[j]
		if h.Seq <= upper && (r.Header == nil || h.Seq > r.Header.Seq) {
			cp := cloneTrajectoryRequestHeader(*h, true)
			r.Header = &cp
		}
	}
	if r.Header != nil && r.Header.Header.Config != nil {
		r.RequestConfig, _ = json.Marshal(r.Header.Header.Config)
	}
}

func trajectoryRequestEventID(e trajectoryRequestEvent) string {
	d := e.Data
	switch e.Type {
	case "step/start", "step/end", "assistant/message", "assistant/attempt", "llm/retry", "llm/retry-started":
		return trajectoryStepID(d.Turn, d.Step)
	case "compaction/start", "compaction/summary", "compaction/end":
		if d.CompactionID != "" {
			return "compaction:" + d.CompactionID
		}
	case "user/message":
		if d.Source.Kind == "compact-checkpoint" && d.Source.CompactionID != "" {
			return "compaction:" + d.Source.CompactionID
		}
	}
	return ""
}

func (s *Store) foldTrajectoryRequestsIncrementalLocked(events []pendingSeqRaw, headers []TrajectoryRequestHeader) bool {
	if !s.trajReqValid || s.trajJournalCache == nil || s.trajRequestsCache == nil || s.trajReqByID == nil {
		return false
	}
	if len(headers) != s.trajReqHeadersLen {
		return false
	}
	if s.trajEventsCache == nil {
		s.trajEventsCache = make(map[float64]trajectoryRequestCacheEntry, len(events))
	}
	oldLen := len(s.trajRequestsCache)
	copiedSlice := false
	var clonedIndices map[int]bool
	mutated := false
	ensureMutableAt := func(idx int) {
		if idx < oldLen && !copiedSlice {
			nextCap := cap(s.trajRequestsCache)
			if nextCap < len(s.trajRequestsCache)+1 {
				nextCap = len(s.trajRequestsCache) + 1
			}
			next := make([]TrajectoryRequest, len(s.trajRequestsCache), nextCap)
			copy(next, s.trajRequestsCache)
			s.trajRequestsCache = next
			copiedSlice = true
		}
		if idx < oldLen {
			if clonedIndices == nil {
				clonedIndices = make(map[int]bool, 2)
			}
			if !clonedIndices[idx] {
				s.trajRequestsCache[idx] = cloneTrajectoryRequest(s.trajRequestsCache[idx], true)
				clonedIndices[idx] = true
			}
		}
	}
	for _, ev := range events {
		if ev.seq <= s.trajReqHighSeq {
			return false
		}
		if ev.fromBoundary {
			s.trajJournalCache[ev.seq] = ev.boundaryRaw
			if isTrajectoryRequestCandidate(ev.boundaryRaw) {
				if entry, cached := s.trajEventsCache[ev.seq]; !cached || !bytes.Equal([]byte(entry.raw), ev.boundaryRaw) {
					var parsed trajectoryRequestEvent
					var ok bool
					if json.Unmarshal(ev.boundaryRaw, &parsed) == nil {
						ok = true
					}
					s.trajEventsCache[ev.seq] = trajectoryRequestCacheEntry{raw: string(ev.boundaryRaw), event: parsed, ok: ok}
				}
			}
		}
		if ev.fromMsg && len(ev.msgRaw) > 0 && isTrajectoryRequestCandidate(ev.msgRaw) {
			if entry, cached := s.trajEventsCache[ev.seq]; cached && bytes.Equal([]byte(entry.raw), ev.msgRaw) {
				if entry.ok && entry.event.Seq > 0 {
					s.trajJournalCache[entry.event.Seq] = ev.msgRaw
				}
			} else {
				var parsed trajectoryRequestEvent
				if json.Unmarshal(ev.msgRaw, &parsed) == nil && parsed.Seq > 0 {
					s.trajJournalCache[parsed.Seq] = ev.msgRaw
					s.trajEventsCache[parsed.Seq] = trajectoryRequestCacheEntry{raw: string(ev.msgRaw), event: parsed, ok: true}
				}
			}
		}
		raw, hasJournal := s.trajJournalCache[ev.seq]
		if !hasJournal {
			s.trajReqHighSeq = ev.seq
			continue
		}
		entry, ok := s.trajEventsCache[ev.seq]
		if !ok || !entry.ok {
			s.trajReqHighSeq = ev.seq
			continue
		}
		e := entry.event
		d := e.Data
		switch e.Type {
		case "session/end":
			for i := range s.trajRequestsCache {
				if s.trajRequestsCache[i].Purpose == "compaction" && s.trajRequestsCache[i].Status == "running" {
					ensureMutableAt(i)
					r := &s.trajRequestsCache[i]
					r.Status = "error"
					r.CompletedAt = trajectoryTimestamp(e.Time)
					reason := "compaction interrupted by session/end"
					r.Error = &reason
					r.Events = append(r.Events, append(json.RawMessage(nil), raw...))
					finalizeTrajectoryRequest(r, s.trajRequestsCache, headers)
					mutated = true
				}
			}
			s.trajReqHighSeq = ev.seq
			continue
		case "session/end-seed":
			for i := len(s.trajRequestsCache) - 1; i >= 0; i-- {
				if s.trajRequestsCache[i].Purpose == "compaction" && s.trajRequestsCache[i].Status == "running" {
					ensureMutableAt(i)
					r := &s.trajRequestsCache[i]
					r.Status, r.CompletedAt = "error", trajectoryTimestamp(e.Time)
					reason := "trajectory.compaction-interrupted"
					r.Error = &reason
					r.Events = append(r.Events, append(json.RawMessage(nil), raw...))
					finalizeTrajectoryRequest(r, s.trajRequestsCache, headers)
					mutated = true
					break
				}
			}
			s.trajReqHighSeq = ev.seq
			continue
		}
		id := trajectoryRequestEventID(e)
		if id == "" {
			s.trajReqHighSeq = ev.seq
			continue
		}
		index, found := s.trajReqByID[id]
		if !found {
			if e.Type != "step/start" && e.Type != "compaction/start" {
				s.trajReqHighSeq = ev.seq
				continue
			}
			if len(headers) > 0 && e.Type == "step/start" {
				for i := range s.trajRequestsCache {
					if s.trajRequestsCache[i].Purpose == "assistant" && s.trajRequestsCache[i].ResultSeq == nil {
						return false
					}
				}
			}
			purpose := "assistant"
			if e.Type == "compaction/start" {
				purpose = "compaction"
			}
			newReq := TrajectoryRequest{
				ID:           id,
				Purpose:      purpose,
				Turn:         cloneFloat64Ptr(d.Turn),
				Step:         cloneFloat64Ptr(d.Step),
				CompactionID: d.CompactionID,
				StartSeq:     ev.seq,
				StartedAt:    trajectoryTimestamp(e.Time),
				Status:       "running",
			}
			applyTrajectoryRequestBody(&newReq, ev.seq, e, raw)
			finalizeTrajectoryRequest(&newReq, s.trajRequestsCache, headers)
			index = len(s.trajRequestsCache)
			s.trajRequestsCache = append(s.trajRequestsCache, newReq)
			s.trajReqByID[id] = index
			mutated = true
			s.trajReqHighSeq = ev.seq
			continue
		}
		ensureMutableAt(index)
		r := &s.trajRequestsCache[index]
		applyTrajectoryRequestBody(r, ev.seq, e, raw)
		finalizeTrajectoryRequest(r, s.trajRequestsCache, headers)
		mutated = true
		s.trajReqHighSeq = ev.seq
	}
	s.trajCacheRev = s.trajectoryFingerprintLocked()
	if mutated {
		s.trajRequestsRev++
		s.trajLiveReqCache = nil
	}
	return true
}

func (s *Store) trajectoryRequestsViewLocked() []TrajectoryRequest {
	fingerprint := s.trajectoryFingerprintLocked()
	journal := s.trajJournalCache
	if s.trajEventsCache == nil {
		s.trajEventsCache = make(map[float64]trajectoryRequestCacheEntry, len(s.trajectoryBoundaries)+len(s.messages))
	}
	if s.trajCacheRev != fingerprint || journal == nil {
		journal = make(map[float64]json.RawMessage, len(s.trajectoryBoundaries)+len(s.messages))
		for seq, raw := range s.trajectoryBoundaries {
			journal[seq] = raw
			if !isTrajectoryRequestCandidate(raw) {
				continue
			}
			if entry, cached := s.trajEventsCache[seq]; !cached || !bytes.Equal([]byte(entry.raw), raw) {
				var parsed trajectoryRequestEvent
				var ok bool
				if json.Unmarshal(raw, &parsed) == nil {
					ok = true
				}
				s.trajEventsCache[seq] = trajectoryRequestCacheEntry{raw: string(raw), event: parsed, ok: ok}
			}
		}
		for _, msg := range s.messages {
			if len(msg.Raw) == 0 || !isTrajectoryRequestCandidate(msg.Raw) {
				continue
			}
			if msg.Seq > 0 {
				if entry, cached := s.trajEventsCache[msg.Seq]; cached && bytes.Equal([]byte(entry.raw), msg.Raw) {
					if entry.ok && entry.event.Seq > 0 {
						journal[entry.event.Seq] = msg.Raw
					}
					continue
				}
			}
			var ev trajectoryRequestEvent
			if json.Unmarshal(msg.Raw, &ev) == nil && ev.Seq > 0 {
				journal[ev.Seq] = msg.Raw
				s.trajEventsCache[ev.Seq] = trajectoryRequestCacheEntry{raw: string(msg.Raw), event: ev, ok: true}
			}
		}
		s.trajCacheRev = fingerprint
		s.trajJournalCache = journal
		s.trajRequestsCache = nil
		s.trajReqValid = false
		if len(s.trajEventsCache) > maxSessionDecodeCacheEntries {
			keep := make(map[float64]bool, len(journal))
			for seq := range journal {
				keep[seq] = true
			}
			pruneSeqCache(s.trajEventsCache, maxSessionDecodeCacheEntries, keep)
		}
	}
	headers := s.trajHeadersCache
	if headers == nil || (!s.boundariesVerifiedLocked() && !s.trajReqValid) {
		headers = s.trajectoryRequestHeadersLocked()
		s.trajRequestsCache = nil
		s.trajReqValid = false
	}
	if s.trajRequestsCache == nil {
		seqs := make([]float64, 0, len(journal))
		for seq := range journal {
			seqs = append(seqs, seq)
		}
		sort.Float64s(seqs)
		out := []TrajectoryRequest{}
		byID := map[string]int{}
		var highSeq float64
		for _, seq := range seqs {
			if seq > highSeq {
				highSeq = seq
			}
			raw := journal[seq]
			entry, ok := s.trajEventsCache[seq]
			if !ok || !entry.ok {
				continue
			}
			e := entry.event
			d := e.Data
			switch e.Type {
			case "session/end":
				for i := range out {
					if out[i].Purpose == "compaction" && out[i].Status == "running" {
						r := &out[i]
						r.Status = "error"
						r.CompletedAt = trajectoryTimestamp(e.Time)
						reason := "compaction interrupted by session/end"
						r.Error = &reason
						r.Events = append(r.Events, append(json.RawMessage(nil), raw...))
					}
				}
				continue
			case "session/end-seed":
				// The original seed boundary interrupts the latest unfinished
				// compaction preceding it; earlier unrelated requests keep their
				// own recorded outcomes.
				for i := len(out) - 1; i >= 0; i-- {
					if out[i].Purpose == "compaction" && out[i].Status == "running" {
						r := &out[i]
						r.Status, r.CompletedAt = "error", trajectoryTimestamp(e.Time)
						reason := "trajectory.compaction-interrupted"
						r.Error = &reason
						r.Events = append(r.Events, append(json.RawMessage(nil), raw...))
						break
					}
				}
				continue
			}
			id := trajectoryRequestEventID(e)
			if id == "" {
				continue
			}
			index, found := byID[id]
			if e.Type == "step/start" || e.Type == "compaction/start" {
				if !found {
					index = len(out)
					byID[id] = index
					purpose := "assistant"
					if e.Type == "compaction/start" {
						purpose = "compaction"
					}
					out = append(out, TrajectoryRequest{ID: id, Purpose: purpose, Turn: d.Turn, Step: d.Step, CompactionID: d.CompactionID, StartSeq: seq, StartedAt: trajectoryTimestamp(e.Time), Status: "running"})
					found = true
				}
			}
			// A partial window cannot invent the start, request identity or timestamps.
			if !found {
				continue
			}
			applyTrajectoryRequestBody(&out[index], seq, e, raw)
		}
		for i := range out {
			finalizeTrajectoryRequest(&out[i], out, headers)
		}
		s.trajRequestsCache = cloneTrajectoryRequests(out, true)
		s.trajReqByID = byID
		s.trajReqHighSeq = highSeq
		s.trajReqHeadersLen = len(headers)
		s.trajReqValid = true
		s.trajRequestsRev++
		s.trajLiveReqCache = nil
	}
	baseReqs := s.trajRequestsCache
	if len(baseReqs) > 0 {
		baseReqs = baseReqs[:len(baseReqs):len(baseReqs)]
	}
	a := s.assistantStream.active
	if a == nil {
		s.trajLiveReqCache = nil
		return baseReqs
	}
	if s.trajLiveReqCache != nil &&
		s.trajLiveBaseRev == s.trajRequestsRev &&
		s.trajLiveAttemptID == a.AttemptID &&
		s.trajLiveNextIndex == a.NextIndex &&
		s.trajLiveStreamLen == len(a.Stream) {
		return s.trajLiveReqCache
	}
	targetID := trajectoryStepID(&a.Turn, &a.Step)
	matched := false
	for i := range baseReqs {
		r := &baseReqs[i]
		if r.Purpose == "assistant" && r.Status == "running" && targetID == r.ID {
			matched = true
			break
		}
	}
	if !matched {
		s.trajLiveReqCache = baseReqs
		s.trajLiveBaseRev = s.trajRequestsRev
		s.trajLiveAttemptID = a.AttemptID
		s.trajLiveNextIndex = a.NextIndex
		s.trajLiveStreamLen = len(a.Stream)
		return s.trajLiveReqCache
	}
	out := append([]TrajectoryRequest(nil), baseReqs...)
	for i := range out {
		r := &out[i]
		if r.Purpose == "assistant" && r.Status == "running" && targetID == r.ID {
			var stream []json.RawMessage
			if a.Stream != nil {
				stream = make([]json.RawMessage, len(a.Stream))
				totalBytes := 0
				for j := range a.Stream {
					totalBytes += len(a.Stream[j])
				}
				var byteSlab []byte
				if totalBytes > 0 {
					byteSlab = make([]byte, totalBytes)
				}
				off := 0
				for j := range a.Stream {
					chunk := a.Stream[j]
					if chunk == nil {
						continue
					}
					if len(chunk) == 0 {
						stream[j] = json.RawMessage{}
						continue
					}
					dst := byteSlab[off : off+len(chunk) : off+len(chunk)]
					copy(dst, chunk)
					stream[j] = dst
					off += len(chunk)
				}
			}
			r.LiveAttempt = &TrajectoryLiveAttempt{AttemptID: a.AttemptID, StartedAfterSeq: a.StartedAfterSeq, NextIndex: a.NextIndex, Stream: stream, Usage: a.currentLiveUsage()}
		}
	}
	s.trajLiveReqCache = out
	s.trajLiveBaseRev = s.trajRequestsRev
	s.trajLiveAttemptID = a.AttemptID
	s.trajLiveNextIndex = a.NextIndex
	s.trajLiveStreamLen = len(a.Stream)
	return out
}

// Compaction persists ContentBlock[], including reasoning in rawOutput. Keep
// the original blocks for inspection while projecting readable text for the
// compact ledger. Existing string-valued history remains readable as well.
func trajectorySummaryText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		if (block.Type == "text" || block.Type == "reasoning") && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (a *assistantStreamAttempt) currentLiveUsage() map[string]float64 {
	if a == nil {
		return nil
	}
	if a.liveUsageStreamLen > len(a.Stream) {
		a.liveUsage = nil
		a.liveUsageStreamLen = 0
		a.liveUsageInvalid = false
	}
	if !a.liveUsageInvalid && a.liveUsageStreamLen < len(a.Stream) {
		chunks, ok := expandAssistantStream(a.Stream[a.liveUsageStreamLen:])
		if !ok {
			a.liveUsageInvalid = true
			a.liveUsage = nil
		} else {
			addTrajectoryLiveUsage(&a.liveUsage, chunks)
			a.liveUsageStreamLen = len(a.Stream)
		}
	}
	if a.liveUsageInvalid || len(a.liveUsage) == 0 {
		return nil
	}
	out := make(map[string]float64, len(a.liveUsage))
	for k, v := range a.liveUsage {
		out[k] = v
	}
	return out
}

func addTrajectoryLiveUsage(result *map[string]float64, chunks []assistantTimedChunk) {
	for _, item := range chunks {
		var chunk struct {
			Type  string             `json:"type"`
			Usage map[string]float64 `json:"usage"`
		}
		if json.Unmarshal(item.chunk, &chunk) != nil || chunk.Type != "usage" {
			continue
		}
		for _, key := range []string{"inputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens", "reasoningTokens"} {
			value, ok := chunk.Usage[key]
			if !ok || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			if *result == nil {
				*result = map[string]float64{}
			}
			(*result)[key] += value
		}
	}
}
