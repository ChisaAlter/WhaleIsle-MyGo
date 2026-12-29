package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// TrajectoryTiming contains recorded Host timestamps, never local receipt time,
// kind weights, adjacent-event estimates or a running wall-clock extrapolation.
// Nil boundaries are unknown, including truncated historical windows.
type TrajectoryTiming struct {
	OperationID                          string
	StartedAt, CompletedAt, FirstTokenAt *float64
	Closed, Invalid                      bool
}

func (t *TrajectoryTiming) DurationMillis() (float64, bool) {
	if t == nil || t.Invalid || t.StartedAt == nil || t.CompletedAt == nil || *t.CompletedAt < *t.StartedAt {
		return 0, false
	}
	return *t.CompletedAt - *t.StartedAt, true
}

func trajectoryTimestamp(value *float64) *float64 {
	if value == nil || !assistantSafeInt(*value) || *value < 0 {
		return nil
	}
	copy := *value
	return &copy
}

type trajectoryTimeEvent struct {
	Type string   `json:"type"`
	Seq  float64  `json:"seq"`
	Time *float64 `json:"time"`
	Data struct {
		Turn, Step   *float64
		CompactionID string          `json:"compactionId"`
		Stream       json.RawMessage `json:"stream"`
	} `json:"data"`
}

// trajectoryParsedEvent is one decoded boundary, kept so the message pass does
// not decode the same raw again.
type trajectoryParsedEvent struct {
	event trajectoryTimeEvent
	id    string
	raw   json.RawMessage
	ok    bool
}

type trajectoryTimingCacheEntry struct {
	raw        string
	parsed     trajectoryParsedEvent
	firstToken *float64
}

func trajectoryStepID(turn, step *float64) string {
	if turn == nil || step == nil || !assistantSafeInt(*turn) || !assistantSafeInt(*step) || *turn < 0 || *step < 0 {
		return ""
	}
	return fmt.Sprintf("assistant:%.0f:%.0f", *turn, *step)
}

func trajectoryEventID(e trajectoryTimeEvent, raw json.RawMessage) string {
	switch e.Type {
	case "step/start", "step/end", "assistant/message", "assistant/attempt":
		return trajectoryStepID(e.Data.Turn, e.Data.Step)
	case "tool/call", "tool/result", "tool/ptc-dispatch-start", "tool/ptc-dispatch":
		part, ok := readToolLifecyclePart(Message{Seq: e.Seq, EventType: e.Type, Raw: raw})
		if ok {
			return "tool:" + part.id
		}
	case "user/message":
		var d struct {
			Data struct {
				Source struct {
					Kind         string `json:"kind"`
					CompactionID string `json:"compactionId"`
				} `json:"source"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &d) == nil && d.Data.Source.Kind == "compact-checkpoint" && d.Data.Source.CompactionID != "" {
			return "compaction:" + d.Data.Source.CompactionID
		}
	case "compaction/start", "compaction/summary", "compaction/end":
		if e.Data.CompactionID != "" {
			return "compaction:" + e.Data.CompactionID
		}
	}
	return ""
}

func isToolTimingEventType(typ string) bool {
	switch typ {
	case "tool/call", "tool/result", "tool/ptc-dispatch-start", "tool/ptc-dispatch":
		return true
	default:
		return false
	}
}

// These boundaries are not chat messages. Retain them separately so follow and
// session/events can hydrate timing without changing chat/paging/edit identities.
func (s *Store) captureTrajectoryBoundaryLocked(raw json.RawMessage) bool {
	return s.captureTrajectoryBoundaryWithSeqLocked(raw, 0)
}

func (s *Store) captureTrajectoryBoundaryWithSeqLocked(raw json.RawMessage, seqHint float64) bool {
	s.invalidateViewLocked()
	var seq float64
	if typ, ok := peekEventType(raw); ok && isToolTimingEventType(typ) && seqHint > 0 {
		part, _ := readToolLifecycleMemo(seqHint, raw)
		if !part.jsonValid || !part.streamValid || part.seq <= 0 {
			return false
		}
		_, replace := promptReplace(part.surfaceOp)
		if !replace && part.turn == nil {
			return false
		}
		var sp systemPromptEvent
		sp.Type = part.eventType
		sp.Seq = part.seq
		sp.SurfaceOp = part.surfaceOp
		sp.Data.Turn = part.turn
		sp.Data.Step = part.step
		out, err := json.Marshal(sp)
		if err != nil {
			return false
		}
		raw = out
		seq = part.seq
	} else {
		var e trajectoryTimeEvent
		if json.Unmarshal(raw, &e) != nil || !validRawJSONArrayOrNull(e.Data.Stream) || e.Seq <= 0 {
			return false
		}
		seq = e.Seq
		switch e.Type {
		case "turn/start", "turn/end", "step/start", "step/end", "assistant/message", "assistant/attempt", "llm/retry", "llm/retry-started", "compaction/start", "compaction/summary", "compaction/end", "session/end", "session/end-seed":
		default:
			var ok bool
			raw, ok = sanitizedPromptBoundary(raw)
			if !ok {
				return false
			}
		}
	}
	if s.trajectoryBoundaries == nil {
		s.trajectoryBoundaries = make(map[float64]json.RawMessage)
	}
	prev, existed := s.trajectoryBoundaries[seq]
	if existed && bytes.Equal(prev, raw) {
		return false
	}
	rawCopy := append(json.RawMessage(nil), raw...)
	s.trajectoryBoundaries[seq] = rawCopy
	if !existed {
		s.markBoundaryAppendLocked(seq, rawCopy)
	} else {
		s.markBoundaryDirtyLocked()
	}
	return true
}

func trajectoryTokenTime(raw json.RawMessage, timestamp float64) *float64 {
	var c parsedAssistantChunk
	if json.Unmarshal(raw, &c) != nil {
		return nil
	}
	return trajectoryTokenTimeParsed(&c, timestamp)
}

func trajectoryTokenTimeParsed(c *parsedAssistantChunk, timestamp float64) *float64 {
	if c == nil {
		return nil
	}
	token := (c.Type == "text-delta" || c.Type == "reasoning-delta") && c.Text != ""
	token = token || c.Type == "tool-call-delta" && ((c.Delta != nil && *c.Delta != "") || c.Name != nil)
	if !token {
		return nil
	}
	return trajectoryTimestamp(&timestamp)
}

// trajectoryStreamFirstToken reports the Host time of the first token in a
// recorded stream. It reads the records in order and stops at that token:
// expanding the whole stream to look at its first chunk decoded and re-encoded
// every chunk of every assistant turn on each snapshot, which was the largest
// single cost on the UI thread (tmp/stalls, round 2026-10-26).
func trajectoryStreamFirstToken(rawStream json.RawMessage) *float64 {
	trimmed := bytes.TrimSpace(rawStream)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '[' {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil
	}
	for dec.More() {
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil
		}
		var r struct {
			Type  string          `json:"type"`
			Time  float64         `json:"time"`
			Time0 float64         `json:"time0"`
			Index int             `json:"index"`
			DT    []float64       `json:"dt"`
			Texts []string        `json:"texts"`
			Args  []string        `json:"args"`
			ID    string          `json:"id"`
			Name  *string         `json:"name"`
			Chunk json.RawMessage `json:"chunk"`
		}
		if json.Unmarshal(raw, &r) != nil {
			return nil
		}
		if r.Type == "chunk" {
			var obj map[string]json.RawMessage
			if !assistantSafeInt(r.Time) || json.Unmarshal(r.Chunk, &obj) != nil || obj == nil {
				return nil
			}
			if first := trajectoryTokenTime(r.Chunk, r.Time); first != nil {
				return first
			}
			continue
		}
		texts, typ := r.Texts, "text-delta"
		switch r.Type {
		case "text-chunks":
		case "reasoning-chunks":
			typ = "reasoning-delta"
		case "tool-call-chunks":
			texts, typ = r.Args, "tool-call-delta"
			if r.ID == "" {
				return nil
			}
		default:
			return nil
		}
		if r.Index < 0 || !assistantSafeInt(r.Time0) || len(texts) == 0 || len(r.DT) != len(texts)-1 {
			return nil
		}
		time := r.Time0
		for i, text := range texts {
			if i > 0 {
				if !assistantSafeInt(r.DT[i-1]) {
					return nil
				}
				time += r.DT[i-1]
			}
			if !assistantSafeInt(time) {
				return nil
			}
			// A packed run records its tokens as strings: a token either has
			// text or, for a tool call, a name. Expanding and re-parsing the
			// chunk JSON answered the same question.
			token := text != ""
			if typ == "tool-call-delta" {
				token = token || r.Name != nil
			}
			if token {
				return trajectoryTimestamp(&time)
			}
		}
	}
	return nil
}

// Copy scalars so the snapshot can be read outside the Store mutex.
func cloneTrajectoryTiming(t *TrajectoryTiming) *TrajectoryTiming {
	if t == nil {
		return nil
	}
	copy := *t
	copy.StartedAt = trajectoryTimestamp(t.StartedAt)
	copy.CompletedAt = trajectoryTimestamp(t.CompletedAt)
	copy.FirstTokenAt = trajectoryTimestamp(t.FirstTokenAt)
	return &copy
}

func trajectoryTimingEqual(a, b TrajectoryTiming) bool {
	return a.OperationID == b.OperationID &&
		a.Closed == b.Closed &&
		a.Invalid == b.Invalid &&
		equalFloat64Ptr(a.StartedAt, b.StartedAt) &&
		equalFloat64Ptr(a.CompletedAt, b.CompletedAt) &&
		equalFloat64Ptr(a.FirstTokenAt, b.FirstTokenAt)
}

func (s *Store) foldTrajectoryTimingEventLocked(seq float64, raw json.RawMessage) (changedOpID string, opChanged bool, compactionTouched bool) {
	if seq > s.trajTimingHighSeq {
		s.trajTimingHighSeq = seq
	}
	var e trajectoryTimeEvent
	var p trajectoryParsedEvent
	var cachedFirstToken *float64
	if entry, ok := s.trajTimingCache[seq]; ok && bytes.Equal([]byte(entry.raw), raw) {
		p = entry.parsed
		e = p.event
		cachedFirstToken = entry.firstToken
		if !p.ok {
			s.trajTimingParsed[seq] = p
			return "", false, false
		}
	} else if typ, ok := peekEventType(raw); ok && isToolTimingEventType(typ) {
		part, toolOK := readToolLifecycleMemo(seq, raw)
		if !part.jsonValid || !part.streamValid {
			p = trajectoryParsedEvent{raw: append(json.RawMessage(nil), raw...)}
			s.trajTimingCache[seq] = trajectoryTimingCacheEntry{raw: string(raw), parsed: p}
			s.trajTimingParsed[seq] = p
			return "", false, false
		}
		e = trajectoryTimeEvent{
			Type: part.eventType,
			Seq:  part.seq,
			Time: part.time,
		}
		e.Data.Turn = part.turn
		e.Data.Step = part.step
		id := ""
		if toolOK {
			id = "tool:" + part.id
		}
		p = trajectoryParsedEvent{event: e, id: id, raw: append(json.RawMessage(nil), raw...), ok: true}
		s.trajTimingCache[seq] = trajectoryTimingCacheEntry{raw: string(raw), parsed: p}
	} else {
		if json.Unmarshal(raw, &e) != nil || !validRawJSONArrayOrNull(e.Data.Stream) {
			p = trajectoryParsedEvent{raw: append(json.RawMessage(nil), raw...)}
			s.trajTimingCache[seq] = trajectoryTimingCacheEntry{raw: string(raw), parsed: p}
			s.trajTimingParsed[seq] = p
			return "", false, false
		}
		id := ""
		if e.Type != "session/end-seed" {
			id = trajectoryEventID(e, raw)
		}
		p = trajectoryParsedEvent{event: e, id: id, raw: append(json.RawMessage(nil), raw...), ok: true}
		if e.Type == "assistant/attempt" || e.Type == "assistant/message" {
			cachedFirstToken = trajectoryStreamFirstToken(e.Data.Stream)
		}
		s.trajTimingCache[seq] = trajectoryTimingCacheEntry{raw: string(raw), parsed: p, firstToken: cachedFirstToken}
	}
	// The chat asks for this event's coordinates when it draws the row:
	// file them while the projection holds the parse.
	if e.Data.Turn != nil {
		step := float64(0)
		if e.Data.Step != nil {
			step = promptCoordinate(e.Data.Step)
		}
		RememberCoordinates(seq, raw, *e.Data.Turn, step, true)
	} else {
		RememberCoordinates(seq, raw, 0, 0, false)
	}
	if e.Type == "session/end-seed" {
		s.trajTimingParsed[seq] = p
		latest, latestSeq := "", float64(-1)
		for candidate, timing := range s.trajTimingOps {
			if strings.HasPrefix(candidate, "compaction:") && !timing.Closed && s.trajTimingStartSeqs[candidate] > latestSeq {
				latest, latestSeq = candidate, s.trajTimingStartSeqs[candidate]
			}
		}
		if latest != "" {
			prev := *s.trajTimingOps[latest]
			s.trajTimingOps[latest].CompletedAt, s.trajTimingOps[latest].Closed = trajectoryTimestamp(e.Time), true
			return latest, !trajectoryTimingEqual(prev, *s.trajTimingOps[latest]), true
		}
		return "", false, false
	}
	id := p.id
	s.trajTimingParsed[seq] = p
	if id == "" {
		return "", false, false
	}
	if strings.HasPrefix(id, "compaction:") {
		s.trajTimingAnchors[id] = append(json.RawMessage(nil), raw...)
		compactionTouched = true
	}
	t := s.trajTimingOps[id]
	hadPrev := t != nil
	var prev TrajectoryTiming
	if hadPrev {
		prev = *t
	} else {
		t = &TrajectoryTiming{OperationID: id}
		s.trajTimingOps[id] = t
	}
	switch e.Type {
	case "step/start", "tool/call", "tool/ptc-dispatch-start", "compaction/start":
		if s.trajTimingStarts[id] {
			t.Invalid = true
		}
		s.trajTimingStarts[id] = true
		s.trajTimingStartSeqs[id] = seq
		t.StartedAt = trajectoryTimestamp(e.Time)
	case "assistant/message", "tool/result", "tool/ptc-dispatch", "compaction/end":
		if s.trajTimingFinals[id] {
			t.Invalid = true
		}
		s.trajTimingFinals[id] = true
		t.CompletedAt = trajectoryTimestamp(e.Time)
		t.Closed = true
	case "step/end":
		t.Closed = true
	}
	if (e.Type == "assistant/attempt" || e.Type == "assistant/message") && t.FirstTokenAt == nil {
		t.FirstTokenAt = trajectoryTimestamp(cachedFirstToken)
	}
	if hadPrev && !trajectoryTimingEqual(prev, *t) {
		return id, true, compactionTouched
	}
	return "", false, compactionTouched
}

func (s *Store) foldTrajectoryTimingIncrementalLocked(events []pendingSeqRaw) (changedOps []string, compactionTouched bool, ok bool) {
	if !s.trajTimingValid || s.trajTimingParsed == nil || s.trajTimingOps == nil || s.trajTimingAnchors == nil ||
		s.trajTimingStarts == nil || s.trajTimingStartSeqs == nil || s.trajTimingFinals == nil {
		return nil, false, false
	}
	if s.trajTimingCache == nil {
		s.trajTimingCache = make(map[float64]trajectoryTimingCacheEntry, len(events))
	}
	for _, ev := range events {
		if ev.seq <= s.trajTimingHighSeq {
			return nil, false, false
		}
		changedID, changed, comp := s.foldTrajectoryTimingEventLocked(ev.seq, ev.raw)
		if changed && changedID != "" {
			changedOps = append(changedOps, changedID)
		}
		if comp {
			compactionTouched = true
		}
	}
	s.trajTimingRev = s.trajectoryFingerprintLocked()
	return changedOps, compactionTouched, true
}

func (s *Store) ensureTrajectoryTimingCacheLocked() (map[float64]trajectoryParsedEvent, map[string]*TrajectoryTiming, map[string]json.RawMessage) {
	fingerprint := s.trajectoryFingerprintLocked()
	parsed := s.trajTimingParsed
	ops := s.trajTimingOps
	anchors := s.trajTimingAnchors
	if s.trajTimingRev != fingerprint || !s.trajTimingValid || parsed == nil || ops == nil || anchors == nil {
		raws := make(map[float64]json.RawMessage, len(s.trajectoryBoundaries)+len(s.messages))
		for seq, raw := range s.trajectoryBoundaries {
			raws[seq] = raw
		}
		for _, m := range s.messages {
			if m.Seq > 0 && len(m.Raw) > 0 {
				raws[m.Seq] = m.Raw
			}
		}
		seqs := make([]float64, 0, len(raws))
		for seq := range raws {
			seqs = append(seqs, seq)
		}
		sort.Float64s(seqs)
		s.trajTimingOps = make(map[string]*TrajectoryTiming)
		s.trajTimingAnchors = make(map[string]json.RawMessage)
		s.trajTimingStarts = make(map[string]bool)
		s.trajTimingStartSeqs = make(map[string]float64)
		s.trajTimingFinals = make(map[string]bool)
		s.trajTimingParsed = make(map[float64]trajectoryParsedEvent, len(raws))
		s.trajTimingHighSeq = 0
		if s.trajTimingCache == nil {
			s.trajTimingCache = make(map[float64]trajectoryTimingCacheEntry, len(raws))
		}
		for _, seq := range seqs {
			s.foldTrajectoryTimingEventLocked(seq, raws[seq])
		}
		s.trajTimingRev = fingerprint
		s.trajTimingValid = true
		parsed = s.trajTimingParsed
		ops = s.trajTimingOps
		anchors = s.trajTimingAnchors
		if len(s.trajTimingCache) > maxSessionDecodeCacheEntries {
			keep := make(map[float64]bool, len(raws))
			for seq := range raws {
				keep[seq] = true
			}
			pruneSeqCache(s.trajTimingCache, maxSessionDecodeCacheEntries, keep)
		}
	}
	return parsed, ops, anchors
}

func (s *Store) liveAttemptTimingLocked(ops map[string]*TrajectoryTiming) (string, *TrajectoryTiming, map[string]*TrajectoryTiming) {
	var live map[string]*TrajectoryTiming
	var liveOpID string
	var liveOp *TrajectoryTiming
	if a := s.assistantStream.active; a != nil {
		id := trajectoryStepID(&a.Turn, &a.Step)
		if id != "" {
			t := cloneTrajectoryTiming(ops[id])
			if t == nil {
				t = &TrajectoryTiming{OperationID: id}
			}
			if t.FirstTokenAt == nil {
				t.FirstTokenAt = trajectoryTimestamp(a.trajectoryFirstToken)
			}
			liveOpID = id
			liveOp = t
			if len(a.rows) > 0 {
				live = make(map[string]*TrajectoryTiming, len(a.rows))
				for _, rowID := range a.rows {
					live[rowID] = t
				}
			}
		}
	}
	return liveOpID, liveOp, live
}

func computeUnmappedCompactions(ops map[string]*TrajectoryTiming, anchors map[string]json.RawMessage, mapped map[string]bool) []Message {
	var unmapped []Message
	for id, timing := range ops {
		if !strings.HasPrefix(id, "compaction:") || mapped[id] || timing == nil {
			continue
		}
		raw := anchors[id]
		var e trajectoryTimeEvent
		_ = json.Unmarshal(raw, &e)
		eventTime := float64(0)
		if e.Time != nil {
			eventTime = *e.Time
		}
		unmapped = append(unmapped, Message{
			ID: id, Kind: MessageKindCompaction, Role: "system", Seq: e.Seq,
			EventType: e.Type, Raw: raw, Body: id, EventTime: eventTime,
			TrajectoryTime: cloneTrajectoryTiming(timing),
		})
	}
	sort.Slice(unmapped, func(i, j int) bool {
		if unmapped[i].Seq != unmapped[j].Seq {
			return unmapped[i].Seq < unmapped[j].Seq
		}
		return unmapped[i].ID < unmapped[j].ID
	})
	return unmapped
}

func (s *Store) projectDurableTimingSliceLocked(messages []Message, baseIdx int, parsed map[float64]trajectoryParsedEvent, ops map[string]*TrajectoryTiming, stepIndices, opIndices map[string][]int, mapped map[string]bool) []Message {
	out := append([]Message(nil), messages...)
	for i := range out {
		m := &out[i]
		m.TrajectoryTime = nil
		p, ok := parsed[m.Seq]
		if ok && !bytes.Equal(p.raw, m.Raw) {
			ok = false
		}
		if !ok || !p.ok {
			if len(m.Raw) > 0 {
				var e trajectoryTimeEvent
				if json.Unmarshal(m.Raw, &e) == nil {
					p = trajectoryParsedEvent{event: e, id: trajectoryEventID(e, m.Raw), ok: true}
				} else {
					p = trajectoryParsedEvent{}
				}
			} else {
				p = trajectoryParsedEvent{}
			}
		}
		if p.ok {
			if timestamp := trajectoryTimestamp(p.event.Time); timestamp != nil {
				m.EventTime = *timestamp
			}
			if p.id != "" && opIndices != nil {
				opIndices[p.id] = append(opIndices[p.id], baseIdx+i)
			}
			if strings.HasPrefix(p.id, "assistant:") {
				stepIndices[p.id] = append(stepIndices[p.id], baseIdx+i)
			}
			m.TrajectoryTime = cloneTrajectoryTiming(ops[p.id])
			if m.TrajectoryTime != nil {
				mapped[p.id] = true
			}
		}
	}
	return out
}

func (s *Store) projectDurableTimingLocked(messages []Message) ([]Message, []Message, map[string][]int, map[string][]int, map[string]bool) {
	parsed, ops, anchors := s.ensureTrajectoryTimingCacheLocked()
	mapped := make(map[string]bool)
	stepIndices := make(map[string][]int)
	opIndices := make(map[string][]int)
	out := s.projectDurableTimingSliceLocked(messages, 0, parsed, ops, stepIndices, opIndices, mapped)
	unmapped := computeUnmappedCompactions(ops, anchors, mapped)
	return out, unmapped, stepIndices, opIndices, mapped
}

func (s *Store) projectTrajectoryTimingLocked(messages []Message) []Message {
	parsed, ops, anchors := s.ensureTrajectoryTimingCacheLocked()
	liveOpID, liveOp, live := s.liveAttemptTimingLocked(ops)
	out := append([]Message(nil), messages...)
	mapped := make(map[string]bool)
	for i := range out {
		m := &out[i]
		m.TrajectoryTime = nil
		p, ok := parsed[m.Seq]
		if ok && !bytes.Equal(p.raw, m.Raw) {
			ok = false
		}
		if !ok || !p.ok {
			// A message this snapshot added (a compaction anchor), one with no
			// sequence, or one whose raw differs from the boundary of its
			// sequence: decode it alone.
			if len(m.Raw) > 0 {
				var e trajectoryTimeEvent
				if json.Unmarshal(m.Raw, &e) == nil {
					p = trajectoryParsedEvent{event: e, id: trajectoryEventID(e, m.Raw), ok: true}
				} else {
					p = trajectoryParsedEvent{}
				}
			} else {
				p = trajectoryParsedEvent{}
			}
		}
		if p.ok {
			// Raw classifiers historically omitted EventTime for several event kinds.
			if timestamp := trajectoryTimestamp(p.event.Time); timestamp != nil {
				m.EventTime = *timestamp
			}
			op := ops[p.id]
			if p.id != "" && p.id == liveOpID && liveOp != nil {
				op = liveOp
			}
			m.TrajectoryTime = cloneTrajectoryTiming(op)
			if m.TrajectoryTime != nil {
				mapped[p.id] = true
			}
		}
		if t := live[m.ID]; t != nil {
			m.TrajectoryTime = cloneTrajectoryTiming(t)
		}
	}
	for id, timing := range ops {
		if !strings.HasPrefix(id, "compaction:") || mapped[id] || timing == nil {
			continue
		}
		raw := anchors[id]
		var e trajectoryTimeEvent
		_ = json.Unmarshal(raw, &e)
		eventTime := float64(0)
		if e.Time != nil {
			eventTime = *e.Time
		}
		out = append(out, Message{
			ID: id, Kind: MessageKindCompaction, Role: "system", Seq: e.Seq,
			EventType: e.Type, Raw: raw, Body: id, EventTime: eventTime,
			TrajectoryTime: cloneTrajectoryTiming(timing),
		})
	}
	return out
}
