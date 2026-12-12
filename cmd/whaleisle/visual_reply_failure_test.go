package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
)

type testInteractiveHandle struct {
	done         chan struct{}
	closeEntered chan struct{}
	releaseClose chan struct{}
	once         sync.Once
	mu           sync.Mutex
	closed       bool
}

func (h *testInteractiveHandle) Done() <-chan struct{} { return h.done }

func (h *testInteractiveHandle) Close() error {
	h.once.Do(func() {
		if h.closeEntered != nil {
			close(h.closeEntered)
		}
		if h.releaseClose != nil {
			<-h.releaseClose
		}
		h.mu.Lock()
		h.closed = true
		h.mu.Unlock()
		close(h.done)
	})
	return nil
}

func (h *testInteractiveHandle) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func seedInteractiveVisualReplyState(t *testing.T, handle *testInteractiveHandle) (*mainState, *session.Store, chan struct{}) {
	t.Helper()
	html := `<div>published interactive card</div>`
	ref := session.VisualReplyFile{AttachmentID: "page-1", Name: "card.html", Bytes: int64(len(html))}
	rawEvent, _ := json.Marshal(map[string]any{
		"type":      "tool/result",
		"seq":       1,
		"surfaceOp": "append",
		"data": map[string]any{
			"message": map[string]any{
				"content": []any{map[string]any{"type": "file", "attachment": ref}},
			},
			"meta": map[string]any{
				"visualReply": map[string]any{"version": 1, "title": "Fixture Card"},
			},
		},
	})
	snapshotValue, _ := json.Marshal(map[string]any{
		"type": "snapshot",
		"records": []map[string]any{
			{"type": "event", "event": json.RawMessage(rawEvent)},
		},
		"hasMore": false,
	})

	rpcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RPCID any `json:"rpcId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		var value any
		switch r.URL.Path {
		case "/api/session/list":
			value = map[string]any{"items": []map[string]any{{"id": "sess-1", "title": "Fixture"}}}
		case "/api/session/readVisualReply":
			value = map[string]any{"attachment": ref, "html": html}
		default:
			value = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  body.RPCID,
			"result": map[string]any{"ok": true, "value": value},
		})
	}))
	t.Cleanup(rpcSrv.Close)

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var req dsh.ClientFrame
			if wsjson.Read(r.Context(), conn, &req) != nil {
				return
			}
			if req.Type != dsh.FrameOpen || req.Endpoint != "session/follow" {
				continue
			}
			if wsjson.Write(r.Context(), conn, dsh.ServerFrame{
				Type:     dsh.FrameItem,
				StreamID: req.StreamID,
				Value:    snapshotValue,
			}) != nil {
				return
			}
		}
	}))

	store := session.New()
	changed := make(chan struct{}, 32)
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: rpcSrv.URL}}, func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	mux := &dsh.Mux{Endpoint: dsh.Endpoint{Origin: wsSrv.URL}}
	store.AttachMux(mux)
	followCtx, cancelFollow := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancelFollow()
		_ = mux.Close()
		wsSrv.Close()
	})

	store.Select("sess-1")
	store.FollowSelected(followCtx)
	deadline := time.After(3 * time.Second)
	for len(store.Snapshot().Messages) == 0 {
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("fixture transcript did not load")
		}
	}

	finished := make(chan struct{})
	go func() {
		store.OpenInteractiveVisualReply(context.Background(), "sess-1", "page-1", func(_ context.Context, _ string) (session.VisualReplyInteractive, error) {
			return handle, nil
		})
		close(finished)
	}()

	deadline = time.After(3 * time.Second)
	for !store.VisualReplySnapshot().InteractiveActive {
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("interactive visual reply did not become active")
		}
	}

	state := &mainState{sessions: store}
	t.Cleanup(func() {
		store.StopInteractiveVisualReply()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = store.WaitInteractiveVisualReplyClosed(ctx)
	})
	return state, store, finished
}

func TestRouteSwitchRetiresInteractiveVisualReply(t *testing.T) {
	handle := &testInteractiveHandle{done: make(chan struct{})}
	state, store, finished := seedInteractiveVisualReplyState(t, handle)

	// Staying on RouteConversation keeps the active interactive preview alive.
	state.selectMainPanel("")
	if !store.VisualReplySnapshot().InteractiveActive {
		t.Fatal("selecting conversation route stopped active interactive visual reply")
	}

	// Navigating away from RouteConversation immediately stops and closes it.
	state.selectMainPanel("assistant")
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("interactive visual reply did not terminate on route switch")
	}
	if !handle.isClosed() {
		t.Fatal("interactive helper handle was not closed on route switch")
	}
	if store.VisualReplySnapshot().InteractiveActive {
		t.Fatal("interactive visual reply remained active after route switch")
	}
}

func TestShutdownTeardownWaitsForInteractiveVisualReplyClose(t *testing.T) {
	handle := &testInteractiveHandle{
		done:         make(chan struct{}),
		closeEntered: make(chan struct{}),
		releaseClose: make(chan struct{}),
	}
	state, store, finished := seedInteractiveVisualReplyState(t, handle)

	waitDone := make(chan struct{})
	go func() {
		state.stopInteractiveVisualReplyAndWait()
		close(waitDone)
	}()

	select {
	case <-handle.closeEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown teardown did not cancel active interactive helper")
	}

	select {
	case <-waitDone:
		t.Fatal("shutdown teardown returned before handle.Close() finished")
	case <-time.After(30 * time.Millisecond):
	}

	close(handle.releaseClose)
	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown teardown did not return after handle.Close() finished")
	}
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("interactive visual reply goroutine did not exit")
	}
	if !handle.isClosed() {
		t.Fatal("handle was not closed after stopInteractiveVisualReplyAndWait")
	}
	if store.VisualReplySnapshot().InteractiveActive {
		t.Fatal("interactive visual reply remained active after shutdown teardown")
	}
}
