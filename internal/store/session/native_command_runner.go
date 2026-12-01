package session

import (
	"context"
	"errors"
	"sync"
)

// NativeCommandReceipt is one settled result produced by a NativeCommandRunner
// off the UI thread.
type NativeCommandReceipt struct {
	Loaded bool
	Done   bool
	Rows   []NativeCommandOption
	Err    error
}

// NativeCommandRunner owns the cancellation context and off-UI execution for
// one open native command popup (/model or /permission). Closing or retiring
// the runner cancels any in-flight work; superseded flights cannot overwrite a
// newer flight's receipt.
type NativeCommandRunner struct {
	owner  NativeCommandOwner
	name   string
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	flight  uint64
	receipt NativeCommandReceipt
}

// NewNativeCommandRunner binds a runner to one popup lifetime.
func NewNativeCommandRunner(owner NativeCommandOwner, name string) *NativeCommandRunner {
	ctx, cancel := context.WithCancel(context.Background())
	return &NativeCommandRunner{
		owner:  owner,
		name:   name,
		ctx:    ctx,
		cancel: cancel,
	}
}

// Close cancels the runner's context so any in-flight worker retires promptly.
func (r *NativeCommandRunner) Close() {
	if r != nil && r.cancel != nil {
		r.cancel()
	}
}

// Done closes when the runner has been retired via Close.
func (r *NativeCommandRunner) Done() <-chan struct{} {
	if r == nil || r.ctx == nil {
		return nil
	}
	return r.ctx.Done()
}

// StartLoad runs the option loader off the UI thread and records its receipt.
func (r *NativeCommandRunner) StartLoad(
	load func(context.Context, NativeCommandOwner, string) ([]NativeCommandOption, error),
	onChanged func(),
) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.flight++
	flight := r.flight
	r.receipt = NativeCommandReceipt{}
	ctx, owner, name := r.ctx, r.owner, r.name
	r.mu.Unlock()

	go func() {
		var rows []NativeCommandOption
		var err error
		if load == nil {
			err = errors.New("Command option reader unavailable")
		} else {
			rows, err = load(ctx, owner, name)
		}
		r.mu.Lock()
		if r.flight == flight {
			r.receipt = NativeCommandReceipt{Loaded: true, Rows: rows, Err: err}
		}
		r.mu.Unlock()
		if onChanged != nil {
			onChanged()
		}
	}()
}

// StartSelectModel commits one model selection off the UI thread.
func (r *NativeCommandRunner) StartSelectModel(
	model *ModelSelection,
	selectModel func(context.Context, NativeCommandOwner, ModelSelection) error,
	onChanged func(),
) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.flight++
	flight := r.flight
	r.receipt = NativeCommandReceipt{}
	ctx, owner := r.ctx, r.owner
	r.mu.Unlock()

	go func() {
		var err error
		if model == nil || selectModel == nil {
			err = errors.New("Model selection unavailable")
		} else {
			err = selectModel(ctx, owner, *model)
		}
		r.mu.Lock()
		if r.flight == flight {
			r.receipt = NativeCommandReceipt{Done: true, Err: err}
		}
		r.mu.Unlock()
		if onChanged != nil {
			onChanged()
		}
	}()
}

// StartSelectPermission commits one permission preset selection off the UI thread.
func (r *NativeCommandRunner) StartSelectPermission(
	value string,
	acknowledged bool,
	selectPerm func(context.Context, NativeCommandOwner, string, bool) error,
	onChanged func(),
) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.flight++
	flight := r.flight
	r.receipt = NativeCommandReceipt{}
	ctx, owner := r.ctx, r.owner
	r.mu.Unlock()

	go func() {
		var err error
		if selectPerm == nil {
			err = errors.New("Permission selection unavailable")
		} else {
			err = selectPerm(ctx, owner, value, acknowledged)
		}
		r.mu.Lock()
		if r.flight == flight {
			r.receipt = NativeCommandReceipt{Done: true, Err: err}
		}
		r.mu.Unlock()
		if onChanged != nil {
			onChanged()
		}
	}()
}

// TakeReceipt returns and clears any settled receipt ready for UI adoption.
func (r *NativeCommandRunner) TakeReceipt() (NativeCommandReceipt, bool) {
	if r == nil {
		return NativeCommandReceipt{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.receipt.Loaded && !r.receipt.Done {
		return NativeCommandReceipt{}, false
	}
	out := r.receipt
	r.receipt = NativeCommandReceipt{}
	return out, true
}
