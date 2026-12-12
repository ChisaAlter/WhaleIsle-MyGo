package schedule

import (
	"context"
	"encoding/json"
	"time"

	"whaleisle/internal/state"
)

// DetailRunner owns the background RPC lifecycles of one mounted task detail
// editor: delivery history paging, task edits and task deletions. Retiring a
// detail cancels in-flight read-only history contexts via LeaseOwner and drops
// detail-scoped completions from retired leases or superseded Host connections,
// while letting in-flight Host write RPCs and their post-write refresh settle
// under Store's connection lease so app-wide notices stay accurate.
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
// for detail-callback ownership and reports the settled published ViewState
// when both the lease and Host connection epoch remain current. Store's own
// connection lease governs the in-flight write RPC and post-write refresh so
// closing the detail never aborts a committed edit.
func (r *DetailRunner) UpdateTask(store *Store, row Entry, title, prompt *string, change json.RawMessage, onDone func(snap ViewState, err error)) {
	r.UpdateTaskDestination(store, row, title, prompt, change, nil, onDone)
}

func (r *DetailRunner) UpdateTaskDestination(store *Store, row Entry, title, prompt *string, change json.RawMessage, target *ScheduleDestination, onDone func(snap ViewState, err error)) {
	if store == nil {
		return
	}
	startEpoch := store.Published().Value.ConnectionEpoch
	lease := r.actions.Renew(context.Background())
	go func() {
		err := store.UpdateRuleAndDestination(context.Background(), row, title, prompt, change, target)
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
// lease for detail-callback ownership and reports the settled published
// ViewState when both the lease and Host connection epoch remain current.
// Store's own connection lease governs the in-flight delete RPC and post-write
// refresh so closing the detail never triggers a spurious failed deletion notice.
func (r *DetailRunner) DeleteTask(store *Store, row Entry, onDone func(snap ViewState, err error)) {
	if store == nil {
		return
	}
	startEpoch := store.Published().Value.ConnectionEpoch
	lease := r.actions.Renew(context.Background())
	go func() {
		err := store.DeleteEntry(context.Background(), row)
		snap := store.Published().Value
		if !lease.Valid() || snap.ConnectionEpoch != startEpoch {
			return
		}
		if onDone != nil {
			onDone(snap, err)
		}
	}()
}
