package schedule

import (
	"encoding/json"

	"whaleisle/internal/dsh"
	"whaleisle/internal/state"
)

// EndedCleanupReview binds a Host-wide destructive action to the authenticated
// connection and to the complete task catalog seen when review opened.
type EndedCleanupReview struct {
	store      *Store
	client     *dsh.Client
	connection state.Lease
	revision   uint64
	request    uint64
}

// EndedCleanupNotice is an immutable receipt. Failure means the result was not
// confirmed, even when the Host may already have removed the rows.
type EndedCleanupNotice struct {
	Deleted int
	Failure bool
	Stale   bool // Catalog changed before dispatch; no cleanup request was sent.
}

func (s *Store) endedCleanupAvailableLocked() bool {
	if !s.verifiedCleanup || s.client == nil || !s.connL.Valid() || s.busy || s.loading ||
		!s.catalogReady || s.err != nil || s.catalogSettled != s.catalogRequest ||
		s.catalogSettled < s.cleanupReadAfter {
		return false
	}
	for _, row := range s.rows {
		// Legacy records may project "inactive" too. Require the verified
		// Host catalog's actual terminal marker, not a client-normalized label.
		if row.ID == "" || row.Status != "inactive" {
			continue
		}
		var item struct{ Status string }
		if json.Unmarshal(row.Raw, &item) == nil && item.Status == "ended" {
			return true
		}
	}
	return false
}

func (s *Store) ReviewEndedCleanup(shown ViewState) *EndedCleanupReview {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !shown.EndedCleanupAvailable || shown.ConnectionEpoch != s.connL.Generation() ||
		shown.CatalogRevision != s.catalogRevision || shown.CatalogRequest != s.catalogRequest ||
		!s.endedCleanupAvailableLocked() {
		return nil
	}
	return &EndedCleanupReview{s, s.client, s.connL, s.catalogRevision, s.catalogRequest}
}

func (r *EndedCleanupReview) Current(store *Store, shown ViewState) bool {
	return r != nil && r.store == store && r.connection.Valid() &&
		shown.EndedCleanupAvailable && shown.ConnectionEpoch == r.connection.Generation() &&
		shown.CatalogRevision == r.revision && shown.CatalogRequest == r.request
}

func (r *EndedCleanupReview) catalogCurrentLocked() bool {
	s := r.store
	return s.client == r.client && s.connL == r.connection && r.connection.Valid() &&
		s.verifiedCleanup && s.catalogReady && !s.loading && s.err == nil &&
		s.catalogRevision == r.revision && s.catalogRequest == r.request
}

// Confirm revalidates and admits at most one call for a reviewed catalog. Only
// the Host chooses ended rows. No individual task deletion can run here.
func (r *EndedCleanupReview) Confirm() bool {
	if r == nil {
		return false
	}
	s := r.store
	s.mu.Lock()
	if !r.catalogCurrentLocked() || !s.endedCleanupAvailableLocked() {
		s.mu.Unlock()
		return false
	}
	s.busy = true
	s.cleanupPending = r
	s.cleanupNotice = nil
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	go r.run()
	return true
}

func (r *EndedCleanupReview) run() {
	ctx := r.connection.Context()
	s := r.store
	s.mu.Lock()
	if s.cleanupPending != r {
		s.mu.Unlock()
		return
	}
	if !r.catalogCurrentLocked() {
		s.busy = false
		s.cleanupPending = nil
		s.cleanupNotice = &EndedCleanupNotice{Stale: true}
		s.publishLocked()
		s.mu.Unlock()
		s.fire()
		return
	}
	s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	var receipt struct {
		Deleted *int `json:"deleted"`
	}
	err := r.client.Call(ctx, "schedule/deleteInactive", nil, &receipt)
	notice := EndedCleanupNotice{Failure: err != nil || receipt.Deleted == nil || *receipt.Deleted < 0}
	if !notice.Failure {
		notice.Deleted = *receipt.Deleted
	}
	s.mu.Lock()
	if s.cleanupPending != r || s.client != r.client || !r.connection.Valid() {
		s.mu.Unlock()
		return
	}
	s.busy = false
	s.cleanupPending = nil
	s.cleanupReadAfter = s.catalogRequest + 1
	s.cleanupNotice = &notice
	sessionID := s.sessionID
	s.publishLocked()
	s.mu.Unlock()
	s.fire()
	// A rejected or interrupted batch does not prove that the Host kept the
	// records. Refresh under the same connection lease; never retry the write.
	s.Refresh(ctx, sessionID)
}
