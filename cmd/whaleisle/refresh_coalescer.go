package main

import (
	"time"

	"whaleisle/internal/app/workbench"
)

const storeRefreshCoalesceWindow = workbench.DefaultStoreRefreshCoalesceWindow

type storeRefreshCoalescer = workbench.StoreRefreshCoalescer

func newStoreRefreshCoalescer(window time.Duration, onFlush func()) *storeRefreshCoalescer {
	return workbench.NewStoreRefreshCoalescer(window, onFlush)
}

type storeRefreshDispatcher = workbench.StoreRefreshDispatcher
