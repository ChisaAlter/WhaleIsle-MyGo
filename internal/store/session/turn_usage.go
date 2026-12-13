package session

import (
	"bytes"
	"encoding/json"
	"sort"
)

// TurnUsage is exact provider-reported accounting for a completed loaded turn.
// Optional buckets remain absent when any billed attempt did not report them.
type TurnUsage struct {
	Input, Output, Total             float64
	CacheRead, CacheWrite, Reasoning *float64
	Routes                           []string
}

type usageSample struct {
	Input      *float64 `json:"inputTokens"`
	Output     *float64 `json:"outputTokens"`
	Total      *float64 `json:"totalTokens"`
	CacheRead  *float64 `json:"cacheReadTokens"`
	CacheWrite *float64 `json:"cacheWriteTokens"`
	Reasoning  *float64 `json:"reasoningTokens"`
}

type usageEvent struct {
	Type      string `json:"type"`
	Seq, Time float64
	Data      struct {
		Turn, Step float64
		Usage      *usageSample    `json:"usage"`
		Stream     json.RawMessage `json:"stream"`
		Message    struct {
			Source struct{ Provider, Model string }
		} `json:"message"`
	} `json:"data"`
}

const maxSessionDecodeCacheEntries = 4096

func pruneSeqCache[V any](cache map[float64]V, maxEntries int, keepSeqs map[float64]bool) {
	if len(cache) <= maxEntries {
		return
	}
	seqs := make([]float64, 0, len(cache))
	for seq := range cache {
		if len(keepSeqs) > 0 && keepSeqs[seq] {
			continue
		}
		seqs = append(seqs, seq)
	}
	sort.Float64s(seqs)
	toRemove := len(cache) - maxEntries
	if toRemove > len(seqs) {
		toRemove = len(seqs)
	}
	for i := 0; i < toRemove; i++ {
		delete(cache, seqs[i])
	}
}

type turnUsageState struct {
	valid     bool
	highSeq   float64
	turn      float64
	step      float64
	active    bool
	complete  bool
	state     string
	sample    *usageSample
	aggregate TurnUsage
	attempts  int
	result    map[float64]TurnUsage
}

func (s *Store) clearPerSessionDecodeCachesLocked() {
	s.usageCacheRev = 0
	s.usageEventsCache = nil
	s.turnUsageState = turnUsageState{}
	s.trajCacheRev = 0
	s.trajJournalCache = nil
	s.trajEventsCache = nil
	s.trajHeadersCache = nil
	s.trajRequestsCache = nil
	s.trajReqByID = nil
	s.trajReqHighSeq = 0
	s.trajReqValid = false
	s.trajReqHeadersLen = 0
	s.trajLiveReqCache = nil
	s.trajViewValid = false
	s.trajHadLiveAttempt = false
	s.trajectoryMessageCache = nil
	s.trajTimingRev = 0
	s.trajTimingCache = nil
	s.trajTimingParsed = nil
	s.trajTimingOps = nil
	s.trajTimingAnchors = nil
	s.trajTimingStarts = nil
	s.trajTimingStartSeqs = nil
	s.trajTimingFinals = nil
	s.trajTimingHighSeq = 0
	s.trajTimingValid = false
	s.durableOpIndices = nil
	s.durableMappedOps = nil
	s.clearDurableDisplayCacheLocked()
	s.assistantMsgCache = nil
	s.hasWorkflowRecords = false
	s.workflowHasRecordsKnown = false
	s.hasRetryBoundary = false
	s.hasSystemPromptBoundary = false
	s.hasRequestHeaderBoundary = false
	s.foldedHighSeq = 0
	s.pendingBoundarySeqs = nil
}

type usageCacheEntry struct {
	raw   string
	event usageEvent
	ok    bool
}

func lastUsage(rawStream json.RawMessage) *usageSample {
	var stream []json.RawMessage
	if len(rawStream) == 0 || bytes.Equal(bytes.TrimSpace(rawStream), []byte("null")) || json.Unmarshal(rawStream, &stream) != nil {
		return nil
	}
	var sample *usageSample
	chunks, _ := expandAssistantStream(stream)
	for _, item := range chunks {
		var chunk struct {
			Type  string       `json:"type"`
			Usage *usageSample `json:"usage"`
		}
		_ = json.Unmarshal(item.chunk, &chunk)
		if chunk.Type == "usage" {
			sample = chunk.Usage
		}
	}
	return sample
}

func exactUsage(sample *usageSample) (TurnUsage, bool) {
	if sample == nil || sample.Input == nil || sample.Output == nil {
		return TurnUsage{}, false
	}
	u := TurnUsage{Input: *sample.Input, Output: *sample.Output, CacheRead: sample.CacheRead, CacheWrite: sample.CacheWrite, Reasoning: sample.Reasoning}
	if sample.Total != nil {
		u.Total = *sample.Total
	} else {
		if sample.CacheRead == nil || sample.CacheWrite == nil {
			return TurnUsage{}, false
		}
		u.Total = u.Input + u.Output + *sample.CacheRead + *sample.CacheWrite
	}
	return u, true
}

func sumOptional(a, b *float64) *float64 {
	if a == nil || b == nil {
		return nil
	}
	v := *a + *b
	return &v
}

func addTurnUsage(total *TurnUsage, u TurnUsage, first bool) {
	if first {
		*total = u
		total.Routes = append([]string(nil), u.Routes...)
		return
	}
	total.Input += u.Input
	total.Output += u.Output
	total.Total += u.Total
	total.CacheRead = sumOptional(total.CacheRead, u.CacheRead)
	total.CacheWrite = sumOptional(total.CacheWrite, u.CacheWrite)
	total.Reasoning = sumOptional(total.Reasoning, u.Reasoning)
	if len(total.Routes) == 0 || len(u.Routes) == 0 {
		total.Routes = nil
		return
	}
	for _, route := range u.Routes {
		found := false
		for _, old := range total.Routes {
			if route == old {
				found = true
				break
			}
		}
		if !found {
			total.Routes = append(total.Routes, route)
		}
	}
}

// Turn accounting reads the durable lifecycle, including retry attempts which
// have no transcript row. Usage-only or incomplete history never becomes zero.
// trajectoryFingerprintLocked is an O(1) change detector for the builders that
// decode durable historical events, driven by monotonic store revisions plus
// fast durable tail checks (zero linear scan of s.messages).
func (s *Store) trajectoryFingerprintLocked() uint64 {
	h := uint64(1469598103934665603)
	mix := func(v uint64) { h ^= v; h *= 1099511628211 }
	durable, _, ok := s.splitVolatileTailFastLocked()
	if !ok {
		durable = s.messages
	}
	mix(s.historyRev)
	mix(s.boundaryRev)
	mix(uint64(len(durable)))
	mix(uint64(len(s.trajectoryBoundaries)))
	if len(durable) > 0 {
		first := &durable[0]
		last := &durable[len(durable)-1]
		mix(uint64(len(first.Raw)))
		mix(uint64(len(first.Body)))
		mix(uint64(int64(first.Seq)))
		mix(uint64(len(last.Raw)))
		mix(uint64(len(last.Body)))
		mix(uint64(int64(last.Seq)))
	}
	return h
}
func isUsageEventCandidate(raw json.RawMessage) bool {
	if typ, ok := peekEventType(raw); ok {
		switch typ {
		case "turn/start", "turn/end", "step/start", "step/end", "assistant/message", "assistant/attempt", "llm/retry", "llm/retry-started":
			return true
		default:
			return false
		}
	}
	if len(raw) <= 512 {
		return true
	}
	return bytes.Contains(raw, []byte("assistant/")) ||
		bytes.Contains(raw, []byte("turn/")) ||
		bytes.Contains(raw, []byte("step/")) ||
		bytes.Contains(raw, []byte("llm/retry")) ||
		bytes.Contains(raw, []byte(`\u`))
}

func (s *Store) applyTurnUsageEventLocked(st *turnUsageState, seq float64, raw json.RawMessage) bool {
	if seq > st.highSeq {
		st.highSeq = seq
	}
	if !isUsageEventCandidate(raw) {
		return false
	}
	var e usageEvent
	var ok bool
	if entry, cached := s.usageEventsCache[seq]; cached && bytes.Equal([]byte(entry.raw), raw) {
		e, ok = entry.event, entry.ok
	} else {
		if json.Unmarshal(raw, &e) == nil && validRawJSONArrayOrNull(e.Data.Stream) {
			ok = true
		}
		s.usageEventsCache[seq] = usageCacheEntry{raw: string(raw), event: e, ok: ok}
	}
	if !ok {
		return false
	}
	settle := func(route string) bool {
		u, ok := exactUsage(st.sample)
		if !ok {
			return false
		}
		if route != "" {
			u.Routes = []string{route}
		}
		addTurnUsage(&st.aggregate, u, st.attempts == 0)
		st.attempts++
		return true
	}
	if e.Type == "turn/start" {
		st.turn, st.active, st.complete, st.state, st.attempts = e.Data.Turn, true, true, "idle", 0
		st.aggregate = TurnUsage{}
		st.sample = nil
		return false
	}
	if !st.active {
		return false
	}
	switch e.Type {
	case "turn/end":
		changed := false
		if st.complete && e.Data.Turn == st.turn && st.state == "idle" && st.attempts > 0 {
			st.result[e.Seq] = st.aggregate
			changed = true
		}
		st.active = false
		return changed
	case "step/start", "llm/retry-started":
		expected := "idle"
		if e.Type == "llm/retry-started" {
			expected = "retry"
		}
		if st.state != expected || e.Data.Turn != st.turn {
			st.complete = false
		}
		st.state, st.step, st.sample = "open", e.Data.Step, nil
	case "assistant/message", "assistant/attempt":
		if st.state != "open" || e.Data.Turn != st.turn || e.Data.Step != st.step {
			st.complete = false
			return false
		}
		st.sample = e.Data.Usage
		if st.sample == nil {
			st.sample = lastUsage(e.Data.Stream)
		}
		route := ""
		if e.Type == "assistant/message" && e.Data.Message.Source.Provider != "" && e.Data.Message.Source.Model != "" {
			route = e.Data.Message.Source.Provider + "/" + e.Data.Message.Source.Model
		}
		if !settle(route) {
			st.complete = false
		}
		st.state = "message"
		if e.Type == "assistant/attempt" {
			st.state = "finish"
		}
	case "llm/retry":
		if e.Data.Turn != st.turn || e.Data.Step != st.step || st.state == "idle" || st.state == "message" || st.state == "retry" {
			st.complete = false
		}
		if st.state == "open" && !settle("") {
			st.complete = false
		}
		st.state = "retry"
	case "step/end":
		if e.Data.Turn != st.turn || e.Data.Step != st.step || st.state == "idle" {
			st.complete = false
		}
		if st.state == "open" && !settle("") {
			st.complete = false
		}
		st.state = "idle"
	}
	return false
}

func (s *Store) foldTurnUsageIncrementalLocked(events []pendingSeqRaw) (map[float64]TurnUsage, bool) {
	if !s.turnUsageState.valid {
		return s.turnUsageLocked(), true
	}
	if s.usageEventsCache == nil {
		s.usageEventsCache = make(map[float64]usageCacheEntry, len(events))
	}
	changed := false
	for _, ev := range events {
		if ev.seq <= s.turnUsageState.highSeq {
			return s.turnUsageLocked(), true
		}
		if s.applyTurnUsageEventLocked(&s.turnUsageState, ev.seq, ev.raw) {
			changed = true
		}
	}
	return s.turnUsageState.result, changed
}

func (s *Store) turnUsageLocked() map[float64]TurnUsage {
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
	st := turnUsageState{
		valid:  true,
		state:  "idle",
		result: map[float64]TurnUsage{},
	}
	if s.usageEventsCache == nil {
		s.usageEventsCache = make(map[float64]usageCacheEntry, len(raws))
	}
	for _, seq := range seqs {
		s.applyTurnUsageEventLocked(&st, seq, raws[seq])
	}
	if len(s.usageEventsCache) > maxSessionDecodeCacheEntries {
		keep := make(map[float64]bool, len(raws))
		for seq := range raws {
			keep[seq] = true
		}
		pruneSeqCache(s.usageEventsCache, maxSessionDecodeCacheEntries, keep)
	}
	s.turnUsageState = st
	return st.result
}

// RecordedPerformance uses only settled rows with recorded decoding timestamps.
// The loaded-window scope is explicit; it is not a full-session estimate.
func RecordedPerformance(messages []Message) (tokens, decodeMillis float64, steps int) {
	seen := map[float64]bool{}
	for _, m := range messages {
		if m.Streaming || seen[m.Seq] || len(m.Raw) == 0 {
			continue
		}
		if m.EventType != "" && m.EventType != "assistant/message" {
			continue
		}
		if typ, ok := peekEventType(m.Raw); ok && typ != "assistant/message" {
			continue
		}
		if len(m.Raw) > 512 && !bytes.Contains(m.Raw, []byte("assistant/message")) && !bytes.Contains(m.Raw, []byte(`\u`)) {
			continue
		}
		var e usageEvent
		if json.Unmarshal(m.Raw, &e) != nil || !validRawJSONArrayOrNull(e.Data.Stream) || e.Type != "assistant/message" {
			continue
		}
		seen[m.Seq] = true
		steps++
		sample := e.Data.Usage
		if sample == nil {
			sample = lastUsage(e.Data.Stream)
		}
		t := m.TrajectoryTime
		if sample != nil && sample.Output != nil && t != nil && !t.Invalid && t.FirstTokenAt != nil && t.CompletedAt != nil && *t.CompletedAt > *t.FirstTokenAt {
			tokens += *sample.Output
			decodeMillis += *t.CompletedAt - *t.FirstTokenAt
		}
	}
	return
}
