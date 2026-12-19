package installctrl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"whaleisle/internal/desktop/bots"
)

func newBotsServer(t *testing.T) (*Server, *bots.Backend) {
	t.Helper()
	service, err := bots.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SaveProfile(bots.ProfileInput{
		ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a",
	}, 0); err != nil {
		t.Fatal(err)
	}
	backend := bots.NewBackend(service)
	srv := New(Options{Desktop: DesktopOps{
		Bots: func(ctx context.Context, action, sessionID string, payload json.RawMessage) (any, error) {
			if bots.SessionlessAction(action) {
				return backend.DispatchBridged(ctx, action, "", payload)
			}
			item, ok := service.ItemBySession(sessionID)
			if !ok || item.Kind == "room" {
				return nil, fmt.Errorf("this session is not a registered bot")
			}
			return backend.DispatchBridged(ctx, action, item.ID, payload)
		},
	}})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv, backend
}

func TestBotsControlRoundTrip(t *testing.T) {
	srv, _ := newBotsServer(t)
	post := func(body string, auth bool, status int, out any) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL()+"/desktop/bots", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+srv.Token())
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("status=%d want=%d", res.StatusCode, status)
		}
		if out != nil {
			if err := json.NewDecoder(res.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Auth and envelope validation mirror the captain route.
	post(`{"action":"catalog","sessionId":"","payload":{}}`, false, 401, nil)
	post(`{"sessionId":"session-bot-a","payload":{}}`, true, 400, nil)
	post(`{"action":"catalog","sessionId":"x","payload":[]}`, true, 400, nil)
	// Bot-scoped actions keep requiring the envelope session id; sessionless
	// bridge infrastructure (the cache feed, the plan/drain polls, the webhook
	// forward) is admitted without one — the overlay polls these outside any
	// bot session, and the production bridge never reached the catalog before
	// this admission existed.
	post(`{"action":"persona","payload":{}}`, true, 400, nil)
	post(`{"action":"memory/apply","payload":{"ops":[]}}`, true, 400, nil)

	// The catalog cache feed is sessionless end to end: no session id in the
	// envelope at all.
	var sessionlessCatalog map[string]any
	post(`{"action":"catalog","payload":{}}`, true, 200, &sessionlessCatalog)
	rawSessionless, _ := json.Marshal(sessionlessCatalog)
	if !bytes.Contains(rawSessionless, []byte("bot-a")) {
		t.Fatalf("sessionless catalog = %s", rawSessionless)
	}
	for _, action := range []string{"plan/next", "drain/pending"} {
		var out map[string]any
		post(`{"action":"`+action+`","payload":{}}`, true, 200, &out)
	}
	// plan/settle validates its payload domain-side, so an empty payload is a
	// domain error (500) — the invariant here is that the envelope does not
	// reject the sessionless call with a 400 before dispatch ever sees it.
	post(`{"action":"plan/settle","payload":{}}`, true, 500, nil)

	// The catalog cache feed is session-scoped in the envelope but not
	// principal-bound.
	var catalog map[string]any
	post(`{"action":"catalog","sessionId":"any-session","payload":{}}`, true, 200, &catalog)
	raw, _ := json.Marshal(catalog)
	if !bytes.Contains(raw, []byte("bot-a")) {
		t.Fatalf("catalog = %s", raw)
	}

	// Bot-scoped actions derive the principal: a payload botId is never
	// honored, and unknown sessions are refused.
	post(`{"action":"persona","sessionId":"session-user","payload":{"botId":"bot-a"}}`, true, 500, nil)
	var persona map[string]any
	post(`{"action":"persona","sessionId":"session-bot-a","payload":{"botId":"forged"}}`, true, 200, &persona)
	if persona["botId"] != "bot-a" {
		t.Fatalf("persona = %v", persona)
	}

	// guard/check evaluates the derived bot's policy.
	var guard map[string]any
	post(`{"action":"guard/check","sessionId":"session-bot-a","payload":{"name":"run_code"}}`, true, 200, &guard)
	if guard["deny"] != "" {
		t.Fatalf("guard = %v", guard)
	}
	var missing map[string]any
	post(`{"action":"teammates","sessionId":"session-bot-a","payload":{}}`, true, 200, &missing)
	if missing["text"] == nil {
		t.Fatalf("teammates = %v", missing)
	}
	// Unknown actions surface as errors, never as silent success.
	post(`{"action":"nope","sessionId":"session-bot-a","payload":{}}`, true, 500, nil)
}

func TestBotsControlNotConfigured(t *testing.T) {
	srv := New(Options{Desktop: DesktopOps{
		State: func(context.Context) (any, error) { return map[string]any{"ok": true}, nil },
	}})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	req, err := http.NewRequest(http.MethodPost, srv.URL()+"/desktop/bots", strings.NewReader(`{"action":"catalog","sessionId":"s","payload":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotImplemented {
		t.Fatalf("status=%d want 501", res.StatusCode)
	}
}
