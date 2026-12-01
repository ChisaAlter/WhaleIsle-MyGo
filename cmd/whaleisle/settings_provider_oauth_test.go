package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"whaleisle/internal/desktop/provideroauth"
	"whaleisle/internal/dsh"
	settingsstore "whaleisle/internal/store/settings"
)

type providerOAuthTransport func(*http.Request) (*http.Response, error)

func (f providerOAuthTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type providerOAuthActivationHost struct {
	mu        sync.Mutex
	revision  int
	providers map[string]any
	writes    int
}

func (h *providerOAuthActivationHost) client() *dsh.Client {
	schema := json.RawMessage(`{"type":"object","dict":{"providers":{"type":"dict","inner":{"type":"object"}}}}`)
	return &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://provider-oauth.fixture"}, HTTP: &http.Client{Transport: providerOAuthTransport(func(r *http.Request) (*http.Response, error) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			return nil, err
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		namespace := func() map[string]any {
			return map[string]any{"ns": "llm-pi-ai", "revision": h.revision, "schema": schema, "value": map[string]any{"providers": h.providers}, "user": map[string]any{}, "base": map[string]any{}}
		}
		var value any
		switch request["method"] {
		case "settings/describe":
			value = map[string]any{"writable": true, "namespaces": []any{namespace()}}
		case "llm/listConfigurableProviders":
			value = []any{map[string]any{"provider": "openai-codex", "displayName": "OpenAI Codex", "settingsNs": "llm-pi-ai", "settingsPath": []string{"providers", "openai-codex"}, "nativeAuth": map[string]any{"env": []string{}, "oauth": true}}}
		case "settings/mutate":
			args := request["payload"].(map[string]any)["args"].(map[string]any)
			for _, raw := range args["ops"].([]any) {
				op := raw.(map[string]any)
				path := op["path"].([]any)
				if len(path) == 1 && path[0] == "providers" {
					if object, ok := op["value"].(map[string]any); ok {
						h.providers = object
					}
				}
				if len(path) == 2 && path[0] == "providers" {
					h.providers[path[1].(string)] = op["value"]
				}
			}
			h.revision++
			h.writes++
			value = namespace()
		default:
			value = nil
		}
		recorder := httptest.NewRecorder()
		_ = json.NewEncoder(recorder).Encode(map[string]any{"type": "server-response", "rpcId": request["rpcId"], "result": map[string]any{"ok": true, "value": value}})
		return recorder.Result(), nil
	})}}
}

func providerOAuthActivationStore(t *testing.T, h *providerOAuthActivationHost) *settingsstore.Store {
	t.Helper()
	st := settingsstore.New()
	st.Attach(h.client(), nil)
	st.RefreshDescribe(context.Background())
	st.RefreshProviderDirectory(context.Background())
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		entries, loading, errText := st.ConfigurableProviders()
		if !loading && errText == "" && len(entries) == 1 && !st.Snapshot().Value.Loading {
			return st
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("provider OAuth fixture did not load")
	return nil
}

func TestProviderOAuthActivationWritesOnlyMissingEmptyProfile(t *testing.T) {
	h := &providerOAuthActivationHost{providers: map[string]any{}}
	st := providerOAuthActivationStore(t, h)
	s := &mainState{settings: st}
	s.activateProviderOAuth(provideroauth.CredentialKey("openai-codex"))
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		h.mu.Lock()
		writes, profile := h.writes, h.providers["openai-codex"]
		h.mu.Unlock()
		if writes == 1 {
			object, ok := profile.(map[string]any)
			if !ok || len(object) != 0 {
				t.Fatalf("activation wrote non-empty profile %#v", profile)
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
	h.mu.Lock()
	if h.writes != 1 {
		h.mu.Unlock()
		t.Fatalf("activation writes = %d", h.writes)
	}
	h.mu.Unlock()

	// An existing profile is user data: a repeated settlement must not replace it.
	h.mu.Lock()
	h.providers["openai-codex"] = map[string]any{"baseURL": "https://keep.invalid"}
	h.mu.Unlock()
	st.RefreshDescribe(context.Background())
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		binding := st.BindProviderEditor("llm-pi-ai", "openai-codex", []string{"providers", "openai-codex"})
		if binding != nil && len(binding.Snapshot().Namespaces) != 0 {
			// BindProviderEditor snapshots expose the namespace through Drafts; the
			// refresh is complete once the root draft carries the mutated profile.
			if strings.Contains(binding.Snapshot().Drafts["providers"], "keep.invalid") {
				break
			}
		}
		time.Sleep(time.Millisecond)
	}
	s.activateProviderOAuth(provideroauth.CredentialKey("openai-codex"))
	time.Sleep(50 * time.Millisecond)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.writes != 1 || h.providers["openai-codex"].(map[string]any)["baseURL"] != "https://keep.invalid" {
		t.Fatalf("existing provider profile was overwritten: writes=%d value=%#v", h.writes, h.providers)
	}
}
