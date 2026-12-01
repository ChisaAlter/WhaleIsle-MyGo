package frame

import (
	"encoding/json"
	"sync"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
)

type sidebarPendingPair struct {
	store        *session.Store
	interactions *interaction.Store
}

type sidebarPendingKey struct {
	storeProjRev uint64
	interPubRev  uint64
}

type sidebarPendingEntry struct {
	key      sidebarPendingKey
	statuses map[string]string
}

var sidebarPendingMemo struct {
	sync.Mutex
	byPair map[sidebarPendingPair]sidebarPendingEntry
}

func sidebarPendingStatuses(m Model) map[string]string {
	if m.Store == nil && m.Interactions == nil {
		return nil
	}
	pair := sidebarPendingPair{store: m.Store, interactions: m.Interactions}
	key := sidebarPendingKey{}
	if m.Store != nil {
		key.storeProjRev = m.Store.QuestionProjectionRevision()
	}
	if m.Interactions != nil {
		key.interPubRev = m.Interactions.PublishedRevision()
	}
	sidebarPendingMemo.Lock()
	if entry, ok := sidebarPendingMemo.byPair[pair]; ok && entry.key == key {
		sidebarPendingMemo.Unlock()
		return entry.statuses
	}
	sidebarPendingMemo.Unlock()

	var out map[string]string
	if m.Store != nil {
		m.Store.ForEachSidebarQuestionProjection(func(id string, questions, inbox json.RawMessage) {
			kind := interaction.ProjectedPendingStatus(questions, inbox)
			if m.Interactions != nil {
				kind = m.Interactions.ProjectedSidebarStatus(id, questions, inbox)
			}
			if kind != "" {
				if out == nil {
					out = make(map[string]string)
				}
				out[id] = kind
			}
		})
	}
	if m.Interactions != nil {
		for id, kind := range m.Interactions.PendingStatuses() {
			if interaction.PendingStatusRank(kind) > interaction.PendingStatusRank(out[id]) {
				if out == nil {
					out = make(map[string]string)
				}
				out[id] = kind
			}
		}
	}

	sidebarPendingMemo.Lock()
	if sidebarPendingMemo.byPair == nil || len(sidebarPendingMemo.byPair) >= 32 {
		sidebarPendingMemo.byPair = make(map[sidebarPendingPair]sidebarPendingEntry)
	}
	sidebarPendingMemo.byPair[pair] = sidebarPendingEntry{key: key, statuses: out}
	sidebarPendingMemo.Unlock()
	return out
}
