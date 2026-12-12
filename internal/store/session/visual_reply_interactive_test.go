package session

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"whaleisle/internal/dsh"
)

type interactiveFixtureHandle struct {
	done chan struct{}
	once sync.Once
}

func (h *interactiveFixtureHandle) Done() <-chan struct{} { return h.done }
func (h *interactiveFixtureHandle) Close() error {
	h.once.Do(func() { close(h.done) })
	return nil
}

func interactiveFixtureStore(t *testing.T) (*Store, string, <-chan struct{}) {
	t.Helper()
	// Deliberately contains interactive source; this test only transports bytes.
	html := `<form onsubmit="event.preventDefault();out.textContent=input.value"><input id="input"><button>Apply</button><output id="out"></output></form><div style="height:9000px">bottom</div>`
	ref := VisualReplyFile{AttachmentID: "page", Name: "page.html", Bytes: int64(len(html))}
	raw, _ := json.Marshal(map[string]any{"type": "tool/result", "surfaceOp": "append", "data": map[string]any{"message": map[string]any{"content": []any{map[string]any{"type": "file", "attachment": ref}}}, "meta": map[string]any{"visualReply": map[string]any{"version": 1, "title": "Fixture"}}}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/readVisualReply" {
			t.Errorf("unexpected read: %s", r.URL.Path)
			http.Error(w, "unexpected", 400)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rpcOK(w, body["rpcId"], map[string]any{"attachment": ref, "html": html})
	}))
	t.Cleanup(srv.Close)
	s := New()
	changed := make(chan struct{}, 16)
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	s.selectedID = "A"
	s.messages = []Message{{Raw: raw}}
	t.Cleanup(s.CloseVisualReply)
	return s, html, changed
}

func waitInteractiveFixture(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("interactive fixture did not settle")
	}
}

// No renderer, model page, external URL or OS helper runs in these fixtures.
func TestInteractiveVisualReplyAuthorizedLifetime(t *testing.T) {
	s, source, changed := interactiveFixtureStore(t)
	calls := 0
	fail := func(context.Context, string) (VisualReplyInteractive, error) {
		calls++
		return nil, errors.New("containment unavailable")
	}
	s.OpenInteractiveVisualReply(context.Background(), "B", "page", fail)
	s.OpenInteractiveVisualReply(context.Background(), "A", "unknown", fail)
	if calls != 0 {
		t.Fatal("unpublished or cross-session page reached the opener")
	}
	s.OpenInteractiveVisualReply(context.Background(), "A", "page", fail)
	state := s.VisualReplySnapshot()
	if calls != 1 || !state.Ready || state.HTML != source || state.InteractiveActive || state.InteractiveError == "" || strings.Contains(state.InteractiveError, "containment unavailable") {
		t.Fatalf("failed launch did not preserve authorized source or leaked raw text: %+v", state)
	}

	handle := &interactiveFixtureHandle{done: make(chan struct{})}
	finished := make(chan struct{})
	go func() {
		s.OpenInteractiveVisualReply(context.Background(), "A", "page", func(_ context.Context, html string) (VisualReplyInteractive, error) {
			if html != source {
				t.Error("interactive source was not the exact authorized attachment")
			}
			return handle, nil
		})
		close(finished)
	}()
	deadline := time.After(3 * time.Second)
	for !s.VisualReplySnapshot().InteractiveActive {
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("interactive handle never became active")
		}
	}
	if s.VisualReplySnapshot().PreviewID != 0 {
		t.Fatal("interactive launch substituted a PNG")
	}
	s.StopInteractiveVisualReply()
	waitInteractiveFixture(t, finished)
	waitInteractiveFixture(t, handle.Done())
	if state = s.VisualReplySnapshot(); !state.Ready || state.HTML != source || state.InteractiveActive || state.InteractiveLoading {
		t.Fatal("stop lost source or kept interaction active", state)
	}
}

func TestInteractiveVisualReplyLateLaunchRevocation(t *testing.T) {
	for _, revoke := range []string{"close", "host", "session"} {
		t.Run(revoke, func(t *testing.T) {
			s, _, _ := interactiveFixtureStore(t)
			entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			handle := &interactiveFixtureHandle{done: make(chan struct{})}
			go func() {
				s.OpenInteractiveVisualReply(context.Background(), "A", "page", func(ctx context.Context, _ string) (VisualReplyInteractive, error) {
					close(entered)
					<-release // Simulate an opener finishing after cancellation.
					if ctx.Err() == nil {
						t.Error("revocation did not cancel the helper context")
					}
					return handle, nil
				})
				close(finished)
			}()
			waitInteractiveFixture(t, entered)
			switch revoke {
			case "close":
				s.CloseVisualReply()
			case "host":
				s.Attach(nil, nil)
			case "session":
				s.mu.Lock()
				s.selectSessionLocked("B")
				s.mu.Unlock()
			}
			close(release)
			waitInteractiveFixture(t, finished)
			waitInteractiveFixture(t, handle.Done())
			if state := s.VisualReplySnapshot(); state.Ready || state.InteractiveActive || state.InteractiveLoading {
				t.Fatal("late helper was published after revocation", state)
			}
		})
	}
}

type blockingCloseHandle struct {
	done         chan struct{}
	closeEntered chan struct{}
	releaseClose chan struct{}
	once         sync.Once
	closed       bool
	mu           sync.Mutex
}

func (h *blockingCloseHandle) Done() <-chan struct{} { return h.done }

func (h *blockingCloseHandle) Close() error {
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

func (h *blockingCloseHandle) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func multiCardInteractiveFixtureStore(t *testing.T) (*Store, <-chan struct{}) {
	t.Helper()
	htmlA := `<div>card A</div>`
	htmlB := `<div>card B</div>`
	refA := VisualReplyFile{AttachmentID: "page-a", Name: "a.html", Bytes: int64(len(htmlA))}
	refB := VisualReplyFile{AttachmentID: "page-b", Name: "b.html", Bytes: int64(len(htmlB))}
	rawA, _ := json.Marshal(map[string]any{"type": "tool/result", "surfaceOp": "append", "data": map[string]any{"message": map[string]any{"content": []any{map[string]any{"type": "file", "attachment": refA}}}, "meta": map[string]any{"visualReply": map[string]any{"version": 1, "title": "Card A"}}}})
	rawB, _ := json.Marshal(map[string]any{"type": "tool/result", "surfaceOp": "append", "data": map[string]any{"message": map[string]any{"content": []any{map[string]any{"type": "file", "attachment": refB}}}, "meta": map[string]any{"visualReply": map[string]any{"version": 1, "title": "Card B"}}}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RPCID   any `json:"rpcId"`
			Payload struct {
				Args struct {
					Request struct {
						AttachmentID string `json:"attachmentId"`
					} `json:"request"`
				} `json:"args"`
			} `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body.Payload.Args.Request.AttachmentID {
		case "page-a":
			rpcOK(w, body.RPCID, map[string]any{"attachment": refA, "html": htmlA})
		case "page-b":
			rpcOK(w, body.RPCID, map[string]any{"attachment": refB, "html": htmlB})
		default:
			http.Error(w, "unknown attachment", 404)
		}
	}))
	t.Cleanup(srv.Close)
	s := New()
	changed := make(chan struct{}, 32)
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	s.selectedID = "A"
	s.messages = []Message{{Raw: rawA}, {Raw: rawB}}
	t.Cleanup(func() {
		s.CloseVisualReply()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.WaitInteractiveVisualReplyClosed(ctx)
	})
	return s, changed
}

func TestInteractiveVisualReplySingleSessionReplacement(t *testing.T) {
	s, changed := multiCardInteractiveFixtureStore(t)

	handleA := &blockingCloseHandle{
		done:         make(chan struct{}),
		closeEntered: make(chan struct{}),
		releaseClose: make(chan struct{}),
	}
	finishedA := make(chan struct{})
	go func() {
		s.OpenInteractiveVisualReply(context.Background(), "A", "page-a", func(_ context.Context, _ string) (VisualReplyInteractive, error) {
			return handleA, nil
		})
		close(finishedA)
	}()

	deadline := time.After(3 * time.Second)
	for !s.VisualReplySnapshot().InteractiveActive {
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("card A never became active")
		}
	}

	handleB := &interactiveFixtureHandle{done: make(chan struct{})}
	bOpened := make(chan struct{})
	var aClosedBeforeBOpen bool
	finishedB := make(chan struct{})
	go func() {
		s.OpenInteractiveVisualReply(context.Background(), "A", "page-b", func(_ context.Context, _ string) (VisualReplyInteractive, error) {
			aClosedBeforeBOpen = handleA.isClosed()
			close(bOpened)
			return handleB, nil
		})
		close(finishedB)
	}()

	// Card B's request must cancel card A and enter Close().
	waitInteractiveFixture(t, handleA.closeEntered)
	select {
	case <-bOpened:
		t.Fatal("card B opened before card A finished closing")
	case <-time.After(30 * time.Millisecond):
	}

	// Releasing card A's Close() unblocks card B.
	close(handleA.releaseClose)
	waitInteractiveFixture(t, finishedA)
	waitInteractiveFixture(t, bOpened)
	if !aClosedBeforeBOpen {
		t.Fatal("card A handle was not closed before card B opener ran")
	}

	deadline = time.After(3 * time.Second)
	for snap := s.VisualReplySnapshot(); !snap.InteractiveActive || snap.AttachmentID != "page-b"; snap = s.VisualReplySnapshot() {
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("card B never became active: %+v", snap)
		}
	}

	s.StopInteractiveVisualReply()
	waitInteractiveFixture(t, finishedB)
	waitInteractiveFixture(t, handleB.Done())
}

func TestInteractiveVisualReplyWaitClosedAndTimeout(t *testing.T) {
	t.Run("waits_until_close_finishes", func(t *testing.T) {
		s, _, changed := interactiveFixtureStore(t)
		handle := &blockingCloseHandle{
			done:         make(chan struct{}),
			closeEntered: make(chan struct{}),
			releaseClose: make(chan struct{}),
		}
		finished := make(chan struct{})
		go func() {
			s.OpenInteractiveVisualReply(context.Background(), "A", "page", func(_ context.Context, _ string) (VisualReplyInteractive, error) {
				return handle, nil
			})
			close(finished)
		}()

		deadline := time.After(3 * time.Second)
		for !s.VisualReplySnapshot().InteractiveActive {
			select {
			case <-changed:
			case <-deadline:
				t.Fatal("interactive handle never became active")
			}
		}

		// StopInteractiveVisualReply must remain non-blocking even while Close() blocks.
		s.StopInteractiveVisualReply()
		waitInteractiveFixture(t, handle.closeEntered)

		waitErr := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			waitErr <- s.WaitInteractiveVisualReplyClosed(ctx)
		}()

		select {
		case err := <-waitErr:
			t.Fatalf("WaitInteractiveVisualReplyClosed returned before Close() completed: %v", err)
		case <-time.After(30 * time.Millisecond):
		}

		close(handle.releaseClose)
		select {
		case err := <-waitErr:
			if err != nil {
				t.Fatalf("WaitInteractiveVisualReplyClosed returned error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("WaitInteractiveVisualReplyClosed did not return after Close() finished")
		}
		if !handle.isClosed() {
			t.Fatal("handle was not closed when WaitInteractiveVisualReplyClosed returned")
		}
		waitInteractiveFixture(t, finished)
	})

	t.Run("respects_context_timeout_when_close_wedged", func(t *testing.T) {
		s, _, changed := interactiveFixtureStore(t)
		handle := &blockingCloseHandle{
			done:         make(chan struct{}),
			closeEntered: make(chan struct{}),
			releaseClose: make(chan struct{}),
		}
		finished := make(chan struct{})
		t.Cleanup(func() {
			close(handle.releaseClose)
			waitInteractiveFixture(t, finished)
		})
		go func() {
			s.OpenInteractiveVisualReply(context.Background(), "A", "page", func(_ context.Context, _ string) (VisualReplyInteractive, error) {
				return handle, nil
			})
			close(finished)
		}()

		deadline := time.After(3 * time.Second)
		for !s.VisualReplySnapshot().InteractiveActive {
			select {
			case <-changed:
			case <-deadline:
				t.Fatal("interactive handle never became active")
			}
		}

		s.StopInteractiveVisualReply()
		waitInteractiveFixture(t, handle.closeEntered)

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		err := s.WaitInteractiveVisualReplyClosed(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("WaitInteractiveVisualReplyClosed err = %v, want context.DeadlineExceeded", err)
		}
	})
}
