package frame

import (
	"bytes"
	"encoding/json"
	"sync"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
)

type sessionInteractionPair struct {
	sessions     *session.Store
	interactions *interaction.Store
}

type sessionInteractionSyncKey struct {
	selectedID        string
	historyKey        session.ProjectionKey
	questionProjKey   session.ProjectionKey
	questionsSeq      float64
	inboxSeq          float64
	interactionPubRev uint64
}

type sessionInteractionSyncState struct {
	mu          sync.Mutex
	hasSynced   bool
	lastViewRev uint64
	lastKey     sessionInteractionSyncKey
}

var sessionInteractionSyncMemo struct {
	sync.Mutex
	byPair map[sessionInteractionPair]*sessionInteractionSyncState
}

func sessionInteractionSyncSlot(pair sessionInteractionPair) *sessionInteractionSyncState {
	sessionInteractionSyncMemo.Lock()
	defer sessionInteractionSyncMemo.Unlock()
	if sessionInteractionSyncMemo.byPair == nil || len(sessionInteractionSyncMemo.byPair) >= 32 {
		if sessionInteractionSyncMemo.byPair == nil {
			sessionInteractionSyncMemo.byPair = make(map[sessionInteractionPair]*sessionInteractionSyncState)
		} else if _, exists := sessionInteractionSyncMemo.byPair[pair]; !exists {
			sessionInteractionSyncMemo.byPair = make(map[sessionInteractionPair]*sessionInteractionSyncState)
		}
	}
	slot := sessionInteractionSyncMemo.byPair[pair]
	if slot == nil {
		slot = &sessionInteractionSyncState{}
		sessionInteractionSyncMemo.byPair[pair] = slot
	}
	return slot
}

// SyncSessionInteractions reconciles the selected session's Host question
// projection, approval call context, and question history into the interaction
// store. All session-side watermark fields are taken strictly from snap itself
// (never from live store counters), and per-pair serialization + monotonic
// snapshot revision guards prevent concurrent callers with an older snap from
// regressing or stamping over a newer snapshot.
func SyncSessionInteractions(sessions *session.Store, interactions *interaction.Store, snap session.ViewState) {
	if sessions == nil || interactions == nil {
		return
	}
	histKey := snap.HistoryProjectionKey()
	projKey := snap.ProjectionKey()
	qProjKey := snap.QuestionProjection.Key()
	snapRev, hasSnapRev := sessions.ProjectionRevision(projKey)

	slot := sessionInteractionSyncSlot(sessionInteractionPair{sessions: sessions, interactions: interactions})
	slot.mu.Lock()
	defer slot.mu.Unlock()

	if hasSnapRev && slot.hasSynced && snapRev < slot.lastViewRev {
		// Stale out-of-order snapshot: a newer Snapshot() revision has already
		// been synced for this (sessions, interactions) pair.
		return
	}
	interRev := interactions.PublishedRevision()
	if histKey.Valid() {
		key := sessionInteractionSyncKey{
			selectedID:        snap.SelectedID,
			historyKey:        histKey,
			questionProjKey:   qProjKey,
			questionsSeq:      snap.QuestionProjection.QuestionsSeq,
			inboxSeq:          snap.QuestionProjection.InboxSeq,
			interactionPubRev: interRev,
		}
		if slot.hasSynced && slot.lastKey == key {
			return
		}
	}

	interactions.SyncProjectedQuestionSnapshot(
		snap.SelectedID,
		snap.QuestionProjection.Questions,
		snap.QuestionProjection.Inbox,
		snap.QuestionProjection.QuestionsSeq,
		snap.QuestionProjection.InboxSeq,
		snap.QuestionProjection.QueueSeen,
		sessions.QuestionQueueObservation,
	)
	syncQuestionHistory(interactions, snap)

	if hasSnapRev && snapRev >= slot.lastViewRev {
		slot.lastViewRev = snapRev
	}
	if histKey.Valid() {
		slot.lastKey = sessionInteractionSyncKey{
			selectedID:        snap.SelectedID,
			historyKey:        histKey,
			questionProjKey:   qProjKey,
			questionsSeq:      snap.QuestionProjection.QuestionsSeq,
			inboxSeq:          snap.QuestionProjection.InboxSeq,
			interactionPubRev: interactions.PublishedRevision(),
		}
		slot.hasSynced = true
	}
}

var questionHistoryRawsMemo struct {
	sync.Mutex
	key             session.ProjectionKey
	raws            []json.RawMessage
	questionRaws    []json.RawMessage
	hasQuestionCall bool
}

func syncQuestionHistory(store *interaction.Store, snap session.ViewState) {
	var raws []json.RawMessage
	var questionRaws []json.RawMessage
	hasQuestionCall := true
	if key := snap.HistoryProjectionKey(); key.Valid() {
		questionHistoryRawsMemo.Lock()
		if questionHistoryRawsMemo.key == key {
			raws = questionHistoryRawsMemo.raws
			questionRaws = questionHistoryRawsMemo.questionRaws
			hasQuestionCall = questionHistoryRawsMemo.hasQuestionCall
			questionHistoryRawsMemo.Unlock()
		} else {
			questionHistoryRawsMemo.Unlock()
			callName := []byte("ask_user_question")
			answersLower := []byte("answers")
			answersUpper := []byte("Answers")
			hasQuestionCall = false
			n := snap.MessageCount()
			raws = make([]json.RawMessage, 0, n)
			questionRaws = make([]json.RawMessage, 0, 8)
			for i := 0; i < n; i++ {
				m := snap.MessageAt(i)
				if len(m.Raw) > 0 && !m.Streaming {
					raws = append(raws, m.Raw)
					isCall := (m.EventType == "" || m.EventType == "tool/call" || m.EventType == "tool/ptc-dispatch-start" || m.EventType == "tool/ptc-dispatch") && bytes.Contains(m.Raw, callName)
					if isCall {
						hasQuestionCall = true
						questionRaws = append(questionRaws, m.Raw)
					} else if (m.EventType == "" || m.EventType == "tool/result" || m.EventType == "tool/ptc-dispatch") && (bytes.Contains(m.Raw, answersLower) || bytes.Contains(m.Raw, answersUpper)) {
						questionRaws = append(questionRaws, m.Raw)
					}
				}
			}
			questionHistoryRawsMemo.Lock()
			questionHistoryRawsMemo.key = key
			questionHistoryRawsMemo.raws = raws
			questionHistoryRawsMemo.questionRaws = questionRaws
			questionHistoryRawsMemo.hasQuestionCall = hasQuestionCall
			questionHistoryRawsMemo.Unlock()
		}
	} else {
		n := snap.MessageCount()
		raws = make([]json.RawMessage, 0, n)
		for i := 0; i < n; i++ {
			m := snap.MessageAt(i)
			if len(m.Raw) > 0 && !m.Streaming {
				raws = append(raws, m.Raw)
			}
		}
		questionRaws = raws
	}
	store.SyncApprovalCalls(snap.SelectedID, raws)
	q := snap.QuestionProjection
	questionEvents := questionRaws
	if !hasQuestionCall && !store.HasQuestionDrafts(snap.SelectedID) {
		questionEvents = nil
	}
	store.SyncQuestionHistory(snap.SelectedID, questionEvents, q.Questions, q.Inbox, q.QuestionsSeq, q.InboxSeq)
}
