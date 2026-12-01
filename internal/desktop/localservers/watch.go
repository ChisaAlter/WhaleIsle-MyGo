package localservers

import (
	"context"
	"slices"
	"time"
)

// Watch polls local development servers every interval in the background until
// ctx is cancelled, invoking onChange only when the discovered server list or
// error state actually changes.
func Watch(ctx context.Context, interval time.Duration, onChange func(Discovery)) {
	if ctx == nil || onChange == nil {
		return
	}
	if interval <= 0 {
		interval = 3 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		WatchLoop(ctx, ticker.C, DiscoverStatus, onChange)
	}()
}

// WatchLoop runs the deduplicated discovery poll loop synchronously until ctx
// is cancelled. Callers supply tick and discover for deterministic testing.
func WatchLoop(ctx context.Context, tick <-chan time.Time, discover func(context.Context) Discovery, onChange func(Discovery)) {
	var (
		hasLast     bool
		lastServers []Server
		lastError   string
	)
	for {
		result := discover(ctx)
		if ctx.Err() != nil {
			return
		}
		if !hasLast || result.Error != lastError || !slices.Equal(lastServers, result.Servers) {
			hasLast = true
			lastError = result.Error
			lastServers = slices.Clone(result.Servers)
			onChange(result)
			if ctx.Err() != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
	}
}
