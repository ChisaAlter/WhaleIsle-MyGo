package schedule

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"whaleisle/internal/dsh"
)

type runnerTransportFunc func(*http.Request) (*http.Response, error)

func (f runnerTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDetailRunnerCancelsAndDropsRetiredHistoryRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		var ctxCanceled atomic.Bool
		client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "https://detail-runner.fixture.invalid"}}
		client.HTTP = &http.Client{Transport: runnerTransportFunc(func(r *http.Request) (*http.Response, error) {
			close(started)
			<-r.Context().Done()
			ctxCanceled.Store(true)
			return nil, r.Context().Err()
		})}
		store := New()
		store.Attach(client, nil)

		var runner DetailRunner
		var delivered atomic.Int32
		runner.LoadDeliveryHistory(store, Entry{ID: "task-1", SessionID: "s1", Origin: client.Endpoint.Origin}, "", 5*time.Second, func(DeliveryPage, uint64, error) {
			delivered.Add(1)
		})
		<-started
		runner.CancelHistory()
		synctest.Wait()

		if !ctxCanceled.Load() {
			t.Fatal("CancelHistory did not cancel in-flight delivery history context")
		}
		if delivered.Load() != 0 {
			t.Fatalf("retired delivery history callback fired %d times, want 0", delivered.Load())
		}
	})
}

func TestDetailRunnerDropsCompletionAfterConnectionReattach(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		rawRecord := json.RawMessage(`{"id":"task-1","sessionId":"s1","title":"Demo","prompt":"p","kind":"daily","time":"09:00:00","timeZone":"UTC","status":"active"}`)
		client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "https://detail-runner.fixture.invalid"}}
		client.HTTP = &http.Client{Transport: runnerTransportFunc(func(r *http.Request) (*http.Response, error) {
			var req struct {
				RPCID string `json:"rpcId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				return nil, err
			}
			var value any = []any{}
			if strings.HasSuffix(r.URL.Path, "schedule/edit") {
				close(started)
				<-release
				value = map[string]any{"deleted": true}
			}
			body, err := json.Marshal(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}
		store := New()
		store.Attach(client, nil)

		var runner DetailRunner
		var delivered atomic.Int32
		runner.DeleteTask(store, Entry{ID: "task-1", SessionID: "s1", Origin: client.Endpoint.Origin, Raw: rawRecord}, func(ViewState, error) {
			delivered.Add(1)
		})
		<-started
		store.Detach()
		store.Attach(client, nil)
		close(release)
		synctest.Wait()

		if delivered.Load() != 0 {
			t.Fatalf("stale connection completion fired %d times, want 0", delivered.Load())
		}
	})
}
