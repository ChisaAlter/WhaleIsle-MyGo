package previewprocess

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/desktop/openui"
)

type stubWorkbenchSession struct {
	mu         sync.Mutex
	done       chan struct{}
	events     chan json.RawMessage
	closeOnce  sync.Once
	updates    []openui.Render
	themeCalls []string
	replies    []openui.APIResponse
}

func newStubWorkbenchSession() *stubWorkbenchSession {
	return &stubWorkbenchSession{
		done:   make(chan struct{}),
		events: make(chan json.RawMessage, 4),
	}
}

func (s *stubWorkbenchSession) UpdateOpenUI(r openui.Render) error {
	s.mu.Lock()
	s.updates = append(s.updates, r)
	s.mu.Unlock()
	return nil
}

func (s *stubWorkbenchSession) SetTheme(appearance string, _ map[string]string) error {
	s.mu.Lock()
	s.themeCalls = append(s.themeCalls, appearance)
	s.mu.Unlock()
	return nil
}

func (s *stubWorkbenchSession) Events() <-chan json.RawMessage { return s.events }

func (s *stubWorkbenchSession) ReplyOpenUIAPI(resp openui.APIResponse) error {
	s.mu.Lock()
	s.replies = append(s.replies, resp)
	s.mu.Unlock()
	return nil
}

func (s *stubWorkbenchSession) Done() <-chan struct{} { return s.done }

func (s *stubWorkbenchSession) Close() error {
	s.closeOnce.Do(func() { close(s.done) })
	return nil
}

func TestOpenUIWorkbenchBlockPendingActionSendAndDismiss(t *testing.T) {
	sess := newStubWorkbenchSession()
	submitted := make(chan string, 1)
	invalidated := make(chan struct{}, 2)

	b := NewOpenUIWorkbenchBlock("prog", "light", nil, false, sess, 1)
	b.mu.Lock()
	b.submit = func(_ context.Context, text string) error {
		submitted <- text
		return nil
	}
	b.valid = func() bool { return true }
	b.action = &openui.Event{
		InstanceID: "inst-1",
		RequestID:  "req-1",
		Type:       "assistant",
		Message:    "Run action",
	}
	b.mu.Unlock()

	st := b.Status()
	if !st.Open || st.Action == nil || st.Action.ActionText() != "Run action" {
		t.Fatalf("unexpected status before send: %+v", st)
	}

	b.SendPendingAction(func() {
		select {
		case invalidated <- struct{}{}:
		default:
		}
	})

	select {
	case got := <-submitted:
		if got != "Run action" {
			t.Fatalf("submitted = %q, want Run action", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending action submit did not run")
	}
	select {
	case <-invalidated:
	case <-time.After(2 * time.Second):
		t.Fatal("invalidate not called after submit")
	}

	sess.mu.Lock()
	nReplies := len(sess.replies)
	sess.mu.Unlock()
	if nReplies != 1 {
		t.Fatalf("expected 1 API reply after send, got %d", nReplies)
	}

	// DismissPendingAction replies with dismissal error off-UI.
	b.mu.Lock()
	b.action = &openui.Event{
		InstanceID: "inst-1",
		RequestID:  "req-2",
		Type:       "assistant",
		Message:    "Cancel me",
	}
	b.mu.Unlock()
	b.DismissPendingAction()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		nReplies = len(sess.replies)
		sess.mu.Unlock()
		if nReplies >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if nReplies != 2 {
		t.Fatalf("expected dismissal reply, got %d replies", nReplies)
	}
}

func TestOpenUIWorkbenchOpenCaptureFailureAndClose(t *testing.T) {
	wb := &OpenUIWorkbench{}
	defer wb.Reset()

	var invalidated atomic.Int32
	wb.Open(OpenUIWorkbenchRequest{
		InstanceID: "inst-fail",
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			return nil, nil, errors.New("dial tcp 127.0.0.1:9: connection refused")
		},
		Invalidate: func() { invalidated.Add(1) },
	})

	b := wb.For("inst-fail")
	if b == nil {
		t.Fatal("expected block recorded for inst-fail")
	}
	st := b.Status()
	if st.Open || st.Err == "" {
		t.Fatalf("expected closed block with user-facing error copy, got %+v", st)
	}
	if invalidated.Load() != 1 {
		t.Fatalf("expected 1 invalidate call, got %d", invalidated.Load())
	}
	wb.Close("inst-fail")
}

func TestOpenUIWorkbenchLoopEventsAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sess := newStubWorkbenchSession()
	b := NewOpenUIWorkbenchBlock("initial", "light", map[string]string{"--bg": "#fff"}, false, sess, 1)

	var invalidations atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunOpenUILoop(
			ctx, b, sess, "inst-loop", "", t.TempDir(), "store-loop",
			"initial", "light", map[string]string{"--bg": "#fff"},
			false, false,
			func() bool { return true },
			func() { invalidations.Add(1) },
			b.Finish,
		)
	}()

	// Push an error event and then a matching resolved event.
	errEvt, _ := json.Marshal(map[string]any{
		"channel":    "whale-openui",
		"version":    1,
		"instanceId": "inst-loop",
		"type":       "error",
		"message":    "render failed",
		"revision":   1,
	})
	sess.events <- errEvt

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && b.ErrorText() == "" {
		time.Sleep(5 * time.Millisecond)
	}
	if b.ErrorText() == "" {
		t.Fatal("error event did not set user-facing error copy")
	}

	resolvedEvt, _ := json.Marshal(map[string]any{
		"channel":    "whale-openui",
		"version":    1,
		"instanceId": "inst-loop",
		"type":       "resolved",
		"revision":   1,
	})
	sess.events <- resolvedEvt

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && b.ErrorText() != "" {
		time.Sleep(5 * time.Millisecond)
	}
	if b.ErrorText() != "" {
		t.Fatalf("resolved event did not clear error copy: %q", b.ErrorText())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunOpenUILoop did not exit on cancel")
	}
}

func TestOpenUIWorkbenchCloseAllCancelsLiveSessionAndClearsSlot(t *testing.T) {
	wb := &OpenUIWorkbench{}
	defer wb.Reset()

	// Case 1: block with active cancel func.
	var canceled atomic.Bool
	sess := newStubWorkbenchSession()
	b := NewOpenUIWorkbenchBlock("prog", "light", nil, false, sess, 1)
	b.instanceID = "inst-live"
	b.cancel = func() { canceled.Store(true) }
	wb.mu.Lock()
	wb.block = b
	wb.mu.Unlock()

	if wb.For("inst-live") != b {
		t.Fatal("expected live block before CloseAll")
	}
	wb.CloseAll()
	if !canceled.Load() {
		t.Fatal("CloseAll did not invoke live block cancel func")
	}
	if wb.For("inst-live") != nil {
		t.Fatal("CloseAll did not clear active workbench slot")
	}

	// Case 2: block with live handle and nil cancel falls back to handle.Close().
	sess2 := newStubWorkbenchSession()
	b2 := NewOpenUIWorkbenchBlock("prog", "light", nil, false, sess2, 1)
	b2.instanceID = "inst-handle-only"
	wb.mu.Lock()
	wb.block = b2
	wb.mu.Unlock()

	wb.CloseAll()
	select {
	case <-sess2.Done():
	default:
		t.Fatal("CloseAll did not close session handle when cancel was nil")
	}
	if wb.For("inst-handle-only") != nil {
		t.Fatal("CloseAll did not clear slot for handle-only block")
	}
}

func TestOpenUIWorkbenchOpenRespectsLifecycleContext(t *testing.T) {
	wb := &OpenUIWorkbench{}
	defer wb.Reset()

	// Pre-canceled lifecycle context prevents spawning a helper session.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	wb.SetLifecycleContext(func() context.Context { return canceledCtx })

	var invalidated atomic.Int32
	wb.Open(OpenUIWorkbenchRequest{
		InstanceID: "inst-canceled",
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			return nil, func() bool { return true }, nil
		},
		Invalidate: func() { invalidated.Add(1) },
	})
	b := wb.For("inst-canceled")
	if b == nil {
		t.Fatal("expected finished block recorded for inst-canceled")
	}
	if st := b.Status(); st.Open || st.Err == "" {
		t.Fatalf("expected closed block when lifecycle context is canceled, got %+v", st)
	}
	if invalidated.Load() != 1 {
		t.Fatalf("expected 1 invalidate call, got %d", invalidated.Load())
	}

	// Explicit request Context also takes precedence and rejects when canceled.
	wb.SetLifecycleContext(nil)
	wb.Open(OpenUIWorkbenchRequest{
		Context:    canceledCtx,
		InstanceID: "inst-req-canceled",
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			return nil, func() bool { return true }, nil
		},
	})
	b2 := wb.For("inst-req-canceled")
	if b2 == nil || b2.Status().Open {
		t.Fatalf("expected closed block when req.Context is canceled, got %+v", b2)
	}
}
