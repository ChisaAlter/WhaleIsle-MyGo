package main

import (
	"context"
	"sync/atomic"
	"testing"

	"whaleisle/internal/desktop/previewprocess"
	desktopwebview "whaleisle/internal/desktop/webview"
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
