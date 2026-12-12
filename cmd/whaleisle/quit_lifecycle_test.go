package main

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/desktop/previewprocess"
	desktopwebview "whaleisle/internal/desktop/webview"
	"whaleisle/internal/recovery"
	"whaleisle/internal/ui/browserpreview"
	"whaleisle/internal/ui/frame"
)

func TestFinalizeQuitClosesOpenUIWorkbenchAndDisposesWorkspaceSessionsOnMain(t *testing.T) {
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	t.Cleanup(func() {
		previewprocess.DefaultOpenUIWorkbench.SetLifecycleContext(nil)
		previewprocess.DefaultOpenUIWorkbench.Reset()
	})

	var s mainState
	previewprocess.DefaultOpenUIWorkbench.SetLifecycleContext(s.lifecycleContext)

	// Spy on runOnMain to verify UI-thread disposal runs without holding s.mu.
	prevRunOnMain := runOnMain
	var mainCalls atomic.Int32
	runOnMain = func(fn func()) {
		if !s.mu.TryLock() {
			t.Error("runOnMain called while holding mainState.mu")
		} else {
			s.mu.Unlock()
		}
		mainCalls.Add(1)
		fn()
	}
	t.Cleanup(func() { runOnMain = prevRunOnMain })

	// Open a compatibility workbench tied to the app lifecycle context.
	previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{
		InstanceID: "openui-live",
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			return nil, func() bool { return true }, nil
		},
	})
	if previewprocess.DefaultOpenUIWorkbench.For("openui-live") == nil {
		t.Fatal("expected live OpenUI workbench block before finalizeQuit")
	}

	// Set up browserController and multiple workspace sessions without firing win.OnClosed.
	b1 := browserpreview.NewController(nil)
	t1 := &browserpreview.Tab{ID: 1, Draft: "https://example.com/one", Host: &desktopwebview.Host{}}
	b1.Tabs = []*browserpreview.Tab{t1}
	s.browserController = b1

	p1 := &frame.WorkspacePanes{
		Root: &frame.WorkspacePane{ID: "p1", Kind: "browser"},
	}
	p2 := &frame.WorkspacePanes{
		Root: &frame.WorkspacePane{ID: "p2", Kind: "browser"},
	}
	s.workspaceSessions.BySession = map[string]*workspaceSessionLayout{
		"session-1": {Panes: p1},
		"session-2": {Panes: p2},
	}
	s.layout.Workspace = p1

	s.finalizeQuit(nil)

	if previewprocess.DefaultOpenUIWorkbench.For("openui-live") != nil {
		t.Fatal("finalizeQuit did not clear DefaultOpenUIWorkbench")
	}
	if mainCalls.Load() != 2 {
		t.Fatalf("expected runOnMain to run browserController.Close and disposeWorkspaceSessions (2 calls), got %d", mainCalls.Load())
	}
	if len(b1.Tabs) != 0 || t1.Host != nil {
		t.Fatalf("finalizeQuit did not close browserController: tabs=%d host=%v", len(b1.Tabs), t1.Host)
	}
	s.mu.Lock()
	finished := s.quitCleanupFinished
	s.mu.Unlock()
	if !finished {
		t.Fatal("finalizeQuit did not mark quitCleanupFinished")
	}

	// Post-quit Open against DefaultOpenUIWorkbench with s.lifecycleContext must not spawn.
	previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{
		InstanceID: "openui-after-quit",
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			return nil, func() bool { return true }, nil
		},
	})
	if b := previewprocess.DefaultOpenUIWorkbench.For("openui-after-quit"); b == nil || b.Status().Open {
		t.Fatalf("expected post-quit OpenUIWorkbench.Open to stay closed, got %+v", b)
	}
}

func TestFinalizeQuitDrainsAndClosesResumeCheckpointBeforeReleasingProfile(t *testing.T) {
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	s, q, tab, _ := checkpointFixture(t)
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	held, release, blockerDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		blockerDone <- s.resumeStore.Update(func(state *recovery.State) {
			close(held)
			<-release
		})
	}()
	<-held

	go writeCheckpointNow(q)
	deadline := time.Now().Add(3 * time.Second)
	for {
		q.mu.Lock()
		running := q.running != nil
		q.mu.Unlock()
		if running {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("checkpoint worker did not enter Store.Update")
		}
		time.Sleep(time.Millisecond)
	}

	s.composerDrafts["owned-session"].Text, tab.Draft = "draft during confirmation", "file during confirmation"
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(2*time.Hour))

	var releaseCalled atomic.Bool
	var releaseErr atomic.Value
	s.releaseProfile = func() {
		q.mu.Lock()
		drained := q.closed && q.running == nil && q.pending == nil
		q.mu.Unlock()
		if !drained {
			releaseErr.Store("resume checkpoint was not closed and drained before releaseProfile")
		} else if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "draft during confirmation" || fileText != "file during confirmation" {
			releaseErr.Store("pending resume snapshot was not persisted before releaseProfile")
		}
		releaseCalled.Store(true)
	}

	done := make(chan struct{})
	go func() {
		s.finalizeQuit(nil)
		close(done)
	}()

	select {
	case <-done:
		close(release)
		t.Fatal("finalizeQuit completed before in-flight resume checkpoint write finished")
	case <-time.After(40 * time.Millisecond):
	}
	if releaseCalled.Load() {
		close(release)
		t.Fatal("releaseProfile ran before resume checkpoint finished draining")
	}

	close(release)
	if err := <-blockerDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("finalizeQuit did not complete after resume checkpoint write released")
	}

	if !releaseCalled.Load() {
		t.Fatal("finalizeQuit did not invoke releaseProfile")
	}
	if msg, ok := releaseErr.Load().(string); ok && msg != "" {
		t.Fatal(msg)
	}
	s.mu.Lock()
	finished := s.quitCleanupFinished
	s.mu.Unlock()
	if !finished {
		t.Fatal("finalizeQuit did not mark quitCleanupFinished")
	}
}

func TestFinalizeQuitDoesNotBlockWhenResumeCheckpointFlushFails(t *testing.T) {
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	s, q, _, dir := checkpointFixture(t)

	blocker := filepath.Join(dir, recovery.FileName)
	if err := os.Mkdir(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(blocker) })

	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	var releaseCalled atomic.Bool
	s.releaseProfile = func() {
		releaseCalled.Store(true)
	}

	s.finalizeQuit(nil)

	if !releaseCalled.Load() {
		t.Fatal("finalizeQuit blocked releaseProfile when resume checkpoint flush failed")
	}
	q.mu.Lock()
	drained := q.closed && q.running == nil && q.pending == nil
	q.mu.Unlock()
	if !drained {
		t.Fatal("resume checkpoint was not left closed and drained after failed flush")
	}
	s.mu.Lock()
	finished := s.quitCleanupFinished
	s.mu.Unlock()
	if !finished {
		t.Fatal("finalizeQuit did not mark quitCleanupFinished after failed resume checkpoint flush")
	}
}
