package state

import (
	"context"
	"io"
)

// ConnResult is one finished connection attempt.
type ConnResult struct {
	Conn io.ReadWriteCloser
	Err  error
}

// AsyncConn owns the goroutine behind one asynchronous connection attempt so
// view layers only ever Start and Poll. The open function runs off the UI
// thread; a cancelled attempt still closes a late connection instead of
// leaking it.
type AsyncConn struct {
	results chan ConnResult
	cancel  context.CancelFunc
}

// Start launches open in the background and calls onDone, when non-nil, once
// the attempt settles. Any previous attempt is cancelled.
func (a *AsyncConn) Start(open func(ctx context.Context) (io.ReadWriteCloser, error), onDone func()) {
	a.Cancel()
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	results := make(chan ConnResult, 1)
	a.results = results
	go func() {
		conn, err := open(ctx)
		if ctx.Err() != nil && conn != nil {
			_ = conn.Close()
			conn = nil
			if err == nil {
				err = ctx.Err()
			}
		}
		results <- ConnResult{Conn: conn, Err: err}
		if onDone != nil {
			onDone()
		}
	}()
}

// Poll consumes a finished attempt, if any.
func (a *AsyncConn) Poll() (ConnResult, bool) {
	if a.results == nil {
		return ConnResult{}, false
	}
	select {
	case result := <-a.results:
		a.results = nil
		return result, true
	default:
		return ConnResult{}, false
	}
}

// Pending reports whether an attempt is still running.
func (a *AsyncConn) Pending() bool {
	return a != nil && a.results != nil
}

// Cancel stops the in-flight attempt, if any.
func (a *AsyncConn) Cancel() {
	if a == nil {
		return
	}
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
}
