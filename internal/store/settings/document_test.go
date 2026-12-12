package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
)

func TestIsDocumentUpdatedEmit(t *testing.T) {
	if !IsDocumentUpdatedEmit("settings/document-updated", "") {
		t.Fatal("document-updated")
	}
	if !IsDocumentUpdatedEmit("settings.updated", `{"ns":"x"}`) {
		t.Fatal("settings updated")
	}
	if IsDocumentUpdatedEmit("session/follow", "") {
		t.Fatal("unrelated")
	}
}

type settingsDocumentTransport func(*http.Request) (*http.Response, error)

func (f settingsDocumentTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type settingsDocumentRequest struct {
	context context.Context
	answer  chan string
}

type settingsDocumentHost struct {
	describe atomic.Int32
	open     atomic.Int32
	requests chan settingsDocumentRequest
}

func (h *settingsDocumentHost) client(t *testing.T, hasDocument bool) *dsh.Client {
	h.requests = make(chan settingsDocumentRequest, 5)
	transport := settingsDocumentTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var env struct {
			RPCID   string `json:"rpcId"`
			Payload struct {
				Args map[string]json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			return nil, err
		}
		var value string
		switch r.URL.Path {
		case "/api/settings/describe":
			h.describe.Add(1)
			value = fmt.Sprintf(`{"hasDocument":%t,"writable":true,"namespaces":[]}`, hasDocument)
		case "/api/settings/openSettingsDocument":
			if len(env.Payload.Args) != 0 {
				t.Errorf("unexpected path or fields in native open: %v", env.Payload.Args)
			}
			h.open.Add(1)
			req := settingsDocumentRequest{context: r.Context(), answer: make(chan string, 1)}
			h.requests <- req
			select {
			case value = <-req.answer:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		default:
			return nil, fmt.Errorf("unexpected method %s", r.URL.Path)
		}
		body := fmt.Sprintf(`{"type":"server-response","rpcId":%q,"result":{"ok":true,"value":%s}}`, env.RPCID, value)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	return &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://settings-fixture.invalid"}, HTTP: &http.Client{Transport: transport}}
}

func waitForDocumentView(t *testing.T, st *Store, reached func(ViewState) bool) ViewState {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		changed := st.Changed()
		v := st.Published().Value
		if reached(v) {
			return v
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("settings document did not settle; opening=%v failed=%v action=%q err=%q", v.DocumentOpen.Opening, v.DocumentOpen.Failed, v.LastAction, v.Err)
		}
	}
}

func (h *settingsDocumentHost) next(t *testing.T) settingsDocumentRequest {
	t.Helper()
	select {
	case req := <-h.requests:
		return req
	case <-time.After(3 * time.Second):
		t.Fatal("settings document open did not reach the Host")
		return settingsDocumentRequest{}
	}
}

func TestOpenSettingsDocumentSingleFlightAndRetry(t *testing.T) {
	var host settingsDocumentHost
	st := New()
	st.Attach(host.client(t, true), nil)
	t.Cleanup(st.Detach)
	if st.BindSettingsDocument() != nil {
		t.Fatal("before describe the document must not be actionable")
	}
	st.RefreshDescribe(context.Background())
	waitForDocumentView(t, st, func(v ViewState) bool { return v.Described && v.HasDocument })
	open := st.BindSettingsDocument()
	if open == nil {
		t.Fatal("ready document has no action")
	}
	open()
	req := host.next(t)
	if v := st.Published().Value; !v.DocumentOpen.Opening || v.DocumentOpen.Failed || v.Loading {
		t.Fatalf("document request did not publish independent progress: %+v", v.DocumentOpen)
	}
	var taps sync.WaitGroup
	for range 16 {
		taps.Go(open)
	}
	taps.Wait()
	// Even an ok envelope must contain the Host's positive confirmation.
	req.answer <- `{"opened":false}`
	waitForDocumentView(t, st, func(v ViewState) bool { return !v.DocumentOpen.Opening && v.DocumentOpen.Failed })
	if host.open.Load() != 1 || host.describe.Load() != 1 {
		t.Fatalf("duplicate opens or undesired refresh on failure: opens=%d describes=%d", host.open.Load(), host.describe.Load())
	}
	open()
	req = host.next(t)
	if v := st.Published().Value; !v.DocumentOpen.Opening || v.DocumentOpen.Failed {
		t.Fatalf("retry did not reset the failure: %+v", v.DocumentOpen)
	}
	req.answer <- `{"opened":true}`
	waitForDocumentView(t, st, func(v ViewState) bool {
		return !v.DocumentOpen.Opening && !v.DocumentOpen.Failed && v.LastAction == "settings document opened"
	})
	// A successful external open can refresh the description without dropping
	// the accepted settings form. Let the background refresh finish.
	deadline := time.After(3 * time.Second)
	for host.describe.Load() < 2 {
		select {
		case <-deadline:
			t.Fatal("a confirmed open never refreshed settings")
		case <-time.After(time.Millisecond):
		}
	}
	if !st.Published().Value.Described || host.open.Load() != 2 {
		t.Fatal("description or retry unexpectedly changed")
	}
}

func TestOpenSettingsDocumentIgnoresRetiredGeneration(t *testing.T) {
	var host settingsDocumentHost
	st := New()
	client := host.client(t, true)
	st.Attach(client, nil)
	t.Cleanup(st.Detach)
	st.RefreshDescribe(context.Background())
	waitForDocumentView(t, st, func(v ViewState) bool { return v.Described && v.HasDocument })
	stale := st.BindSettingsDocument()
	stale()
	old := host.next(t)

	// Rebinding the same transport still retires the former generation.
	st.Attach(client, nil)
	select {
	case <-old.context.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("owner change did not cancel the old native-open request")
	}
	st.RefreshDescribe(context.Background())
	waitForDocumentView(t, st, func(v ViewState) bool { return v.Described && v.HasDocument })
	if open := st.BindSettingsDocument(); open != nil {
		open()
	} else {
		t.Fatal("current generation lost the native-open action")
	}
	current := host.next(t)
	stale()
	if v := st.Published().Value; !v.DocumentOpen.Opening || v.DocumentOpen.Failed {
		t.Fatalf("old request changed the new generation: %+v", v.DocumentOpen)
	}
	current.answer <- `{"opened":true}`
	waitForDocumentView(t, st, func(v ViewState) bool { return !v.DocumentOpen.Opening && v.LastAction == "settings document opened" })
	// Check after the current request has settled, not just while blocked by it.
	stale()
	if host.open.Load() != 2 || st.Published().Value.DocumentOpen.Opening {
		t.Fatal("a callback from the retired generation opened the current document")
	}
}

func TestOpenSettingsDocumentUnavailableWithNoHostDocument(t *testing.T) {
	var host settingsDocumentHost
	st := New()
	st.Attach(host.client(t, false), nil)
	t.Cleanup(st.Detach)
	st.RefreshDescribe(context.Background())
	waitForDocumentView(t, st, func(v ViewState) bool { return v.Described })
	if v := st.Published().Value; v.HasDocument || st.BindSettingsDocument() != nil || host.open.Load() != 0 {
		t.Fatal("the Host did not advertise a document")
	}
}
