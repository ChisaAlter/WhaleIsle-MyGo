package session

import "sort"

// The journal and the chat transcript have different replacement rules. Keep
// the journal's frozen durable rows separately, while sharing only the parsed
// timing inputs. Streaming changes then project the active suffix, not history.
type trajectoryMessageCache struct {
	rows            []Message
	stepIndices     map[string][]int
	livePatchValid  bool
	livePatchOpID   string
	livePatchTiming TrajectoryTiming
	livePatchedRows []Message
}

func (s *Store) trajectoryMessagesViewLocked(historyChanged bool) []Message {
	flat, _, _ := s.trajectoryMessagesSplitViewLocked(historyChanged, false)
	return flat
}

func (s *Store) trajectoryMessagesSplitViewLocked(historyChanged bool, split bool) (flat, durablePrefix, streamingTail []Message) {
	durable, volatile, tail := s.splitVolatileTailFastLocked()
	if !tail || s.assistantStream.retained != nil || s.assistantStream.rebaseline {
		s.trajectoryMessageCache = nil
		return s.trajectoryJournalMessagesLocked(), nil, nil
	}
	cache := s.trajectoryMessageCache
	if historyChanged || cache == nil {
		rows := s.projectAssistantMessagesLocked(durable)
		rows, unmapped, stepIndices, _, _ := s.projectDurableTimingLocked(rows)
		// Preserve the timing decoder's exact identity rules, including a Raw
		// record that differs from the retained boundary at the same sequence.
		liveIDs := make(map[string]string)
		for opID, indices := range stepIndices {
			for _, i := range indices {
				liveIDs[rows[i].ID] = opID
			}
		}
		rows = append(rows, unmapped...)
		rows = cloneMessages(s.projectSystemPromptsLocked(rows))
		sortTrajectoryMessages(rows)
		rows = capSlice(rows)
		cache = &trajectoryMessageCache{rows: rows, stepIndices: make(map[string][]int)}
		for i, row := range rows {
			if opID := liveIDs[row.ID]; opID != "" {
				cache.stepIndices[opID] = append(cache.stepIndices[opID], i)
			}
		}
		s.trajectoryMessageCache = cache
	}
	_, ops, _ := s.ensureTrajectoryTimingCacheLocked()
	opID, timing, live := s.liveAttemptTimingLocked(ops)
	prefix := cache.rows
	if timing != nil {
		if idxs := cache.stepIndices[opID]; len(idxs) > 0 && livePatchDiffers(cache.rows, idxs, timing) {
			if cache.livePatchValid && cache.livePatchOpID == opID && trajectoryTimingEqual(cache.livePatchTiming, *timing) {
				prefix = cache.livePatchedRows
			} else {
				patched := make([]Message, len(cache.rows))
				copy(patched, cache.rows)
				for _, i := range idxs {
					if i >= 0 && i < len(patched) {
						patched[i].TrajectoryTime = cloneTrajectoryTiming(timing)
					}
				}
				cache.livePatchedRows = capSlice(patched)
				cache.livePatchValid = true
				cache.livePatchOpID = opID
				cache.livePatchTiming = *cloneTrajectoryTiming(timing)
				prefix = cache.livePatchedRows
			}
		}
	}
	attempt := s.assistantStream.active
	hasPreparing := !s.assistantStream.rebaseline && attempt != nil && len(attempt.tools.order) > 0 && !toolPreparingAttemptClosed(cache.rows, attempt)
	if split {
		var streamTail []Message
		if len(volatile) > 0 || hasPreparing {
			streamTail = make([]Message, 0, len(volatile)+4)
			for _, message := range volatile {
				for _, row := range projectAssistantMessage(message) {
					row = cloneMessage(row)
					if t := live[row.ID]; t != nil {
						row.TrajectoryTime = cloneTrajectoryTiming(t)
					}
					streamTail = append(streamTail, row)
				}
			}
			if hasPreparing {
				beforePreparing := len(streamTail)
				streamTail = appendToolPreparingMessages(streamTail, attempt.tools, s.editTurnSeq)
				for i := beforePreparing; i < len(streamTail); i++ {
					streamTail[i] = cloneMessage(streamTail[i])
				}
			}
		}
		return nil, capSlice(prefix), capSlice(streamTail)
	}
	if len(volatile) == 0 && !hasPreparing {
		if prefix == nil {
			return []Message{}, nil, nil
		}
		return capSlice(prefix), nil, nil
	}
	rows := make([]Message, len(prefix), len(prefix)+len(volatile)+4)
	copy(rows, prefix)
	for _, message := range volatile {
		for _, row := range projectAssistantMessage(message) {
			row = cloneMessage(row)
			if t := live[row.ID]; t != nil {
				row.TrajectoryTime = cloneTrajectoryTiming(t)
			}
			rows = append(rows, row)
		}
	}
	if hasPreparing {
		beforePreparing := len(rows)
		rows = appendToolPreparingMessages(rows, attempt.tools, s.editTurnSeq)
		for i := beforePreparing; i < len(rows); i++ {
			rows[i] = cloneMessage(rows[i])
		}
	}
	return rows[:len(rows):len(rows)], nil, nil
}

// Trajectory owns its event ledger, not Chat's replacement surface. Reuse the
// same assistant/timing decoders while deliberately retaining the whole journal.
func (s *Store) trajectoryJournalMessagesLocked() []Message {
	rows := s.projectAssistantMessagesLocked(s.messages)
	rows = s.projectPreparingToolsLocked(rows)
	rows = s.projectTrajectoryTimingLocked(rows)
	rows = s.projectSystemPromptsLocked(rows)
	rows = cloneMessages(rows)
	if rows == nil {
		rows = []Message{}
	}
	sortTrajectoryMessages(rows)
	return rows
}

func sortTrajectoryMessages(rows []Message) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Seq == 0 {
			return false
		}
		if rows[j].Seq == 0 {
			return true
		}
		return rows[i].Seq < rows[j].Seq
	})
}
