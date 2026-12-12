package terminalruntime

import (
	"context"
	"sync"
)

// CloseConcurrently invokes closeFn for indices 0..count-1 in parallel under
// one shared context and waits for all calls to return.
func CloseConcurrently(ctx context.Context, count int, closeFn func(context.Context, int)) {
	if count <= 0 || closeFn == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var wg sync.WaitGroup
	wg.Add(count)
	for i := range count {
		go func(idx int) {
			defer wg.Done()
			closeFn(ctx, idx)
		}(i)
	}
	wg.Wait()
}
