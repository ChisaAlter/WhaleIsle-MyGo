package schedule

import (
	"context"
	"encoding/json"
	"time"

	"whaleisle/internal/state"
)

// DetailRunner owns the background RPC lifecycles of one mounted task detail
// editor: delivery history paging, task edits and task deletions. Retiring a
// detail or switching tabs cancels the in-flight context via LeaseOwner and
// drops completions from retired leases or superseded Host connections.
type DetailRunner struct {
	history state.LeaseOwner
	actions state.LeaseOwner
}

// CancelHistory cancels any in-flight delivery history read.
func (r *DetailRunner) CancelHistory() {
	r.history.Retire()
}

// Retire cancels all in-flight detail mutations and delivery history reads.
func (r *DetailRunner) Retire() {
	r.history.Retire()
	r.actions.Retire()
}

// LoadDeliveryHistory fetches one page of delivery history in the background
// under a renewed history lease and the current Host connection epoch.
func (r *DetailRunner) LoadDeliveryHistory(store *Store, row Entry, before string, timeout time.Duration, onDone func(page DeliveryPage, epoch uint64, err error)) {
	if store == nil {
		return
	}
	startEpoch := store.Published().Value.ConnectionEpoch
	lease := r.history.Renew(context.Background())
	go func() {
		ctx := lease.Context()
		var cancel context.CancelFunc
		if timeout > 0 {
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		page, err := store.DeliveryHistory(ctx, row, before)
		endEpoch := store.Published().Value.ConnectionEpoch
		if !lease.Valid() || endEpoch != startEpoch {
			return
		}
		if onDone != nil {
			onDone(page, endEpoch, err)
		}
	}()
}

// UpdateTask runs Store.Update in the background under a renewed action lease
// and reports the settled published ViewState when both the lease and Host
// connection epoch remain current.
func (r *DetailRunner) UpdateTask(store *Store, row Entry, title, prompt *string, change json.RawMessage, onDone func(snap ViewState, err error)) {
	if store == nil {
		return
	}
	startEpoch := store.Published().Value.ConnectionEpoch
	lease := r.actions.Renew(context.Background())
	go func() {
		err := store.Update(lease.Context(), row, title, prompt, change)
		snap := store.Published().Value
		if !lease.Valid() || snap.ConnectionEpoch != startEpoch {
			return
		}
		if onDone != nil {
			onDone(snap, err)
		}
	}()
}

// DeleteTask runs Store.DeleteEntry in the background under a renewed action
// lease and reports the settled published ViewState when both the lease and
// Host connection epoch remain current.
func (r *DetailRunner) DeleteTask(store *Store, row Entry, onDone func(snap ViewState, err error)) {
	if store == nil {
		return
	}
	startEpoch := store.Published().Value.ConnectionEpoch
	lease := r.actions.Renew(context.Background())
	go func() {
		err := store.DeleteEntry(lease.Context(), row)
		snap := store.Published().Value
		if !lease.Valid() || snap.ConnectionEpoch != startEpoch {
			return
		}
		if onDone != nil {
			onDone(snap, err)
		}
	}()
}
