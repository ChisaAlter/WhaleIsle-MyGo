package files

import (
	"context"

	"whaleisle/internal/desktop/workspacefs"
)

// The UI supplies a fresh tab identity, not merely a reusable path. No UI
// pointer is dereferenced by the worker, including on cancellation/completion.
type textReadOwner struct {
	binding, root, session, path string
	tab                          uint64
}

type textReadResult struct {
	page                 *workspacefs.TextPage
	appendPage           bool
	table                *workspacefs.XLSXPage
	text, stat, fullPath string
	err                  error
	truncated, remote    bool
}

// textReadQueue delegates bounded latest-read worker ownership to workspacefs.
type textReadQueue struct {
	queue workspacefs.LatestReadQueue[textReadOwner, textReadResult]
}

func (q *textReadQueue) setNotify(notify func()) {
	q.queue.SetNotify(notify)
}

func (q *textReadQueue) request(owner textReadOwner, read func(context.Context) textReadResult) {
	q.queue.Request(owner, read)
}

func (q *textReadQueue) take(owner textReadOwner) (textReadResult, bool) {
	return q.queue.Take(owner)
}

func (q *textReadQueue) hasPending() bool {
	return q.queue.HasPending()
}

func (q *textReadQueue) stop(closeQueue bool) {
	q.queue.Stop(closeQueue)
}
