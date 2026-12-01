package mathrender

import (
	"context"
	"time"
)

// DefaultAsyncTimeout bounds offline math rendering when callers do not pass a
// positive timeout.
const DefaultAsyncTimeout = 12 * time.Second

var asyncWorkers = make(chan struct{}, 2)

// RenderAsync schedules offline math rendering on a bounded worker pool and
// invokes onDone on the worker goroutine once rendering finishes or fails.
func RenderAsync(formula Formula, timeout time.Duration, onDone func(Result, error)) {
	renderAsyncWith(asyncWorkers, BundledNode, Render, formula, timeout, onDone)
}

func renderAsyncWith(
	workers chan struct{},
	findNode func() (string, error),
	renderFn func(context.Context, string, Formula) (Result, error),
	formula Formula,
	timeout time.Duration,
	onDone func(Result, error),
) {
	if timeout <= 0 {
		timeout = DefaultAsyncTimeout
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var (
			res Result
			err error
		)
		select {
		case workers <- struct{}{}:
			defer func() { <-workers }()
			var node string
			node, err = findNode()
			if err == nil {
				res, err = renderFn(ctx, node, formula)
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
		if onDone != nil {
			onDone(res, err)
		}
	}()
}
