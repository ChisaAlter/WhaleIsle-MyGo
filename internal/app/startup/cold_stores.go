package startup

import (
	"context"
	"sync"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/startuptrace"
	settingsstore "whaleisle/internal/store/settings"
)

// StartColdStoresAsync runs the non-critical cold-store open tasks in parallel
// off the UI thread, marks "stores.opened" once all tasks finish (if ctx is not
// canceled), invokes onComplete, and closes done.
func StartColdStoresAsync(ctx context.Context, done chan struct{}, tasks []func(context.Context), onComplete func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		if done != nil {
			defer close(done)
		}
		if ctx.Err() != nil {
			return
		}
		var wg sync.WaitGroup
		for _, task := range tasks {
			if task == nil {
				continue
			}
			wg.Add(1)
			go func(fn func(context.Context)) {
				defer wg.Done()
				if ctx.Err() != nil {
					return
				}
				fn(ctx)
			}(task)
		}
		wg.Wait()
		if ctx.Err() != nil {
			return
		}
		startuptrace.Mark("stores.opened")
		if onComplete != nil {
			onComplete()
		}
	}()
}

// RunBootPreparationAsync runs boot preparation work off the UI thread, calling
// onBegin synchronously before launching the goroutine and onFinish via defer
// when preparation completes.
func RunBootPreparationAsync(onBegin, prepare, onFinish func()) {
	if onBegin != nil {
		onBegin()
	}
	go func() {
		if onFinish != nil {
			defer onFinish()
		}
		if prepare != nil {
			prepare()
		}
	}()
}

// RunWarmupAsync executes a startup pre-warm task (fonts, brand assets, hero
// inks) off the main thread.
func RunWarmupAsync(fn func()) {
	if fn == nil {
		return
	}
	go fn()
}

// ReportDesktopReadyAsync reports the desktop.ready product event off the Tier B
// drain goroutine so a slow Host RPC cannot delay subsequent Tier B jobs.
func ReportDesktopReadyAsync(client *dsh.Client) {
	if client == nil {
		return
	}
	go func() {
		_ = settingsstore.ReportProductEvent(context.Background(), client, api.ProductEvent(
			[]byte(`{"name":"desktop.ready","source":"whaleisle"}`),
		))
	}()
}

// RunOnceAsync ensures fn executes at most once, running it off the caller's
// goroutine.
func RunOnceAsync(once *sync.Once, fn func()) {
	if once == nil || fn == nil {
		return
	}
	once.Do(func() {
		go fn()
	})
}
