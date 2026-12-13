package startup

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartColdStoresAsyncRunsAllTasksAndClosesDone(t *testing.T) {
	done := make(chan struct{})
	var count atomic.Int32
	var completed atomic.Bool
	tasks := []func(context.Context){
		func(context.Context) { count.Add(1) },
		func(context.Context) { count.Add(1) },
		nil,
	}
	StartColdStoresAsync(context.Background(), done, tasks, func() {
		completed.Store(true)
	})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cold store loader")
	}
	if count.Load() != 2 || !completed.Load() {
		t.Fatalf("count=%d completed=%v, want 2 true", count.Load(), completed.Load())
	}
}

func TestRunBootPreparationAndWarmupAndOnce(t *testing.T) {
	var began atomic.Bool
	finished := make(chan struct{})
	RunBootPreparationAsync(
		func() { began.Store(true) },
		func() {
			if !began.Load() {
				t.Error("onBegin must run synchronously before prepare")
			}
		},
		func() { close(finished) },
	)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for boot preparation")
	}

	warmDone := make(chan struct{})
	RunWarmupAsync(func() { close(warmDone) })
	select {
	case <-warmDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for warmup")
	}

	var once sync.Once
	var hits atomic.Int32
	onceDone := make(chan struct{})
	RunOnceAsync(&once, func() {
		hits.Add(1)
		close(onceDone)
	})
	RunOnceAsync(&once, func() { hits.Add(1) })
	select {
	case <-onceDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RunOnceAsync")
	}
	if hits.Load() != 1 {
		t.Fatalf("hits=%d, want 1", hits.Load())
	}
	if HasPendingInteractions(nil) {
		t.Fatal("expected nil interaction store to have no pending interactions")
	}
}

func TestRunWarmupAsyncRunsConcurrently(t *testing.T) {
	firstStarted := make(chan struct{})
	secondFinished := make(chan struct{})
	firstFinished := make(chan struct{})

	RunWarmupAsync(func() {
		close(firstStarted)
		<-secondFinished
		close(firstFinished)
	})
	RunWarmupAsync(func() {
		<-firstStarted
		close(secondFinished)
	})

	select {
	case <-firstFinished:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for concurrent RunWarmupAsync tasks")
	}
}
