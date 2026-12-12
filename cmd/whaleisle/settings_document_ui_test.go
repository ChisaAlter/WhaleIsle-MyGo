package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh"
	settingsstore "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
	settingsui "whaleisle/internal/ui/settings"
)

type documentUIHost struct {
	calls   atomic.Int32
	opening chan chan bool
}

func newDocumentUIHost() *documentUIHost {
	return &documentUIHost{opening: make(chan chan bool, 5)}
}

func (h *documentUIHost) client() *dsh.Client {
	return &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://settings-surface-fixture.invalid"},
		HTTP: &http.Client{Transport: viewTabsTransport(h.serve)}}
}

func (h *documentUIHost) serve(r *http.Request) (*http.Response, error) {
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
	var result string
	switch r.URL.Path {
	case "/api/settings/describe":
		result = `{"ok":true,"value":{"hasDocument":true,"writable":true,"namespaces":[]}}`
	case "/api/settings/openSettingsDocument":
		if len(env.Payload.Args) != 0 {
			return nil, fmt.Errorf("unexpected argument in Host-owned document action")
		}
		h.calls.Add(1)
		answer := make(chan bool, 1)
		h.opening <- answer
		select {
		case accepted := <-answer:
			if accepted {
				result = `{"ok":true,"value":{"opened":true}}`
			} else {
				result = `{"ok":false,"error":{"code":"gateway/internal","message":"fixture: refused open"}}`
			}
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	default:
		return nil, fmt.Errorf("isolated settings fixture rejects unexpected request %s", r.URL.Path)
	}
	body := fmt.Sprintf(`{"type":"server-response","rpcId":%q,"result":%s}`, env.RPCID, result)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func waitDocumentSurface(t *testing.T, store *settingsstore.Store, ready func(settingsstore.ViewState) bool) {
	t.Helper()
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for {
		changed := store.Changed()
		snap := store.Published().Value
		if ready(snap) {
			return
		}
		select {
		case <-changed:
		case <-timeout.C:
			t.Fatalf("settings surface did not reach the expected document state: %+v", snap.DocumentOpen)
		}
	}
}

func (h *documentUIHost) awaitOpen(t *testing.T) chan bool {
	t.Helper()
	select {
	case answer := <-h.opening:
		return answer
	case <-time.After(3 * time.Second):
		t.Fatal("visible configuration action did not reach the Host")
		return nil
	}
}

func TestSettingsDocumentHeaderShowsPendingAndFailedOpens(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	host := newDocumentUIHost()
	st := settingsstore.New()
	st.Attach(host.client(), nil)
	t.Cleanup(st.Detach)
	st.RefreshDescribe(context.Background())
	waitDocumentSurface(t, st, func(v settingsstore.ViewState) bool { return v.Described && v.HasDocument })

	uiState := &mainState{settings: st}
	tt := ui.NewTester(func(c *ui.Context) {
		m := settingsui.Model{Store: st}
		uiState.wireSettingsBodies(&m)
		ui.Column(c).Fill().Children(func() { settingsui.View(c, m) })
	}, 560, 630)
	label := i18n.T(i18n.KeySurfacesSettingsOpenConfig)
	action, found := tt.Find(label)
	if !found {
		t.Fatalf("could not find configuration action %q", label)
	}
	before := bytes.Clone(tt.Pixels())
	tt.ClickAt(action.X+action.W/2, action.Y+action.H/2)
	response := host.awaitOpen(t)
	tt.Frame()
	if bytes.Equal(before, tt.Pixels()) || !st.Published().Value.DocumentOpen.Opening {
		t.Fatal("visible header did not enter its loading state")
	}
	// A burst on the same control is ignored while the RPC is unresolved.
	for range 4 {
		tt.ClickAt(action.X+action.W/2, action.Y+action.H/2)
	}
	response <- false
	waitDocumentSurface(t, st, func(v settingsstore.ViewState) bool { return !v.DocumentOpen.Opening && v.DocumentOpen.Failed })
	tt.Frame()
	const failure = "Could not open the configuration file. Try again."
	if _, seen := tt.Find(failure); !seen || tt.HasText("fixture: refused open") || host.calls.Load() != 1 {
		t.Fatalf("inline error should be useful and path-free; calls=%d texts=%q", host.calls.Load(), tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	response = host.awaitOpen(t)
	tt.Frame()
	if tt.HasText(failure) {
		t.Fatal("retry did not remove the prior error")
	}
	response <- true
	waitDocumentSurface(t, st, func(v settingsstore.ViewState) bool {
		return !v.DocumentOpen.Opening && v.LastAction == "settings document opened"
	})
	tt.Frame()
	if host.calls.Load() != 2 || tt.HasText(failure) || len(tt.OpenedURLs()) != 0 {
		t.Fatal("the retry did not settle without navigation")
	}
}
