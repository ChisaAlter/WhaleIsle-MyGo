package workspacefs

import (
	"context"
	"sync"
)

type latestReadJob[Owner comparable, Result any] struct {
	owner      Owner
	generation uint64
	ctx        context.Context
	read       func(context.Context) Result
}

// LatestReadQueue owns one background worker plus one replaceable latest job,
// bounding reads even when a filesystem syscall ignores context cancellation.
// Cancellation retires authority immediately so obsolete completions never publish.
type LatestReadQueue[Owner comparable, Result any] struct {
	mu         sync.Mutex
	generation uint64
	owner      Owner
	worker     bool
	closed     bool
	pending    *latestReadJob[Owner, Result]
	cancel     context.CancelFunc
	result     *Result
	notify     func()
}

// SetNotify installs or clears the UI invalidation callback.
func (q *LatestReadQueue[Owner, Result]) SetNotify(notify func()) {
	q.mu.Lock()
	q.notify = notify
	q.mu.Unlock()
}

// Request cancels any superseded job and schedules read for owner.
func (q *LatestReadQueue[Owner, Result]) Request(owner Owner, read func(context.Context) Result) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.retireLocked()
	q.owner = owner
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel = cancel
	q.pending = &latestReadJob[Owner, Result]{owner: owner, generation: q.generation, ctx: ctx, read: read}
	if !q.worker {
		q.worker = true
		go q.run()
	}
}

func (q *LatestReadQueue[Owner, Result]) run() {
	for {
		q.mu.Lock()
		job := q.pending
		q.pending = nil
		if job == nil {
			q.worker = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		var result Result
		if job.ctx.Err() == nil {
			result = job.read(job.ctx)
		}
		q.mu.Lock()
		var notify func()
		if !q.closed && q.generation == job.generation && q.owner == job.owner && job.ctx.Err() == nil {
			q.result = &result
			notify = q.notify
		}
		q.mu.Unlock()
		if notify != nil {
			notify()
		}
	}
}

// Take returns and clears the latest completed result if it still belongs to owner.
func (q *LatestReadQueue[Owner, Result]) Take(owner Owner) (Result, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var zero Result
	if q.closed || q.owner != owner || q.result == nil {
		return zero, false
	}
	result := *q.result
	q.result = nil
	return result, true
}

func (q *LatestReadQueue[Owner, Result]) retireLocked() {
	if q.cancel != nil {
		q.cancel()
		q.cancel = nil
	}
	q.generation++
	q.pending = nil
	q.result = nil
}

// HasPending reports whether a queued job is waiting for the worker.
func (q *LatestReadQueue[Owner, Result]) HasPending() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pending != nil
}

// Stop retires any active job and optionally permanently closes the queue.
func (q *LatestReadQueue[Owner, Result]) Stop(closeQueue bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.retireLocked()
	q.closed = q.closed || closeQueue
}

// StartWatch runs a workspace directory/resource watcher on a background
// goroutine owned by workspacefs, forwarding invalidations while ctx is live.
func StartWatch(ctx context.Context, directory string, watch func(context.Context, string, func()) error, onChange func()) {
	if watch == nil {
		return
	}
	go func() {
		_ = watch(ctx, directory, func() {
			if ctx.Err() == nil && onChange != nil {
				onChange()
			}
		})
	}()
}
