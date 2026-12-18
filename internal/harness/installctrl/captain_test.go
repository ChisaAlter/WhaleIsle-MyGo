package installctrl

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"whaleisle/internal/desktop/captain"
)

func TestCaptainControlRoundTrip(t *testing.T) {
	dir := t.TempDir()
	service, err := captain.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{Desktop: DesktopOps{
		Captain: func(ctx context.Context, action, sessionID string, payload json.RawMessage) (any, error) {
			if sessionID != "session-bot-a" {
				return nil, captain.NewError(captain.ErrCodeItemsUnavailable, "this session is not a registered bot")
			}
			return service.DispatchBridged(ctx, action, captain.BotPrincipal("bot-a"), payload)
		},
	}})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	post := func(body string, auth bool, status int, out any) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL()+"/desktop/captain", bytes.NewBufferString(body))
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
	post(`{"action":"items/add","sessionId":"session-bot-a","payload":{"command":{"title":"unauthorized"}}}`, false, 401, nil)
	post(`{"action":"items/add","payload":{"command":{"title":"x"}}}`, true, 400, nil)
	post(`{"sessionId":"session-bot-a","payload":{}}`, true, 400, nil)
	post(`{"action":"items/add","sessionId":"session-bot-a","payload":[]}`, true, 400, nil)
	var created map[string]any
	post(`{"action":"items/add","sessionId":"session-bot-a","payload":{"command":{"title":"route item","ownerBotId":"bot-a"},"requestId":"req-1"}}`, true, 200, &created)
	if created["Item"] == nil && created["item"] == nil {
		t.Fatalf("created = %v", created)
	}
	// Unknown session is refused by the derived-principal boundary.
	post(`{"action":"items/add","sessionId":"session-user","payload":{"command":{"title":"nope","ownerBotId":"bot-a"}}}`, true, 500, nil)
	var list map[string]any
	post(`{"action":"items/list","sessionId":"session-bot-a","payload":{"mine":true}}`, true, 200, &list)
	raw, _ := json.Marshal(list)
	if !bytes.Contains(raw, []byte("route item")) {
		t.Fatalf("list = %s", raw)
	}
	if items := service.List(captain.ListFilter{}).Items; len(items) != 1 || items[0].MadeByBotID != "bot-a" {
		t.Fatalf("items = %#v", items)
	}
}

func TestCaptainControlWorkRoundTrip(t *testing.T) {
	dir := t.TempDir()
	service, err := captain.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{Desktop: DesktopOps{
		Captain: func(ctx context.Context, action, sessionID string, payload json.RawMessage) (any, error) {
			if sessionID != "session-bot-a" {
				return nil, captain.NewError(captain.ErrCodeItemsUnavailable, "this session is not a registered bot")
			}
			return service.DispatchBridged(ctx, action, captain.BotPrincipal("bot-a"), payload)
		},
	}})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	post := func(body string, status int, out any) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL()+"/desktop/captain", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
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
	var started map[string]any
	post(`{"action":"work/start","sessionId":"session-bot-a","payload":{"title":"fix flake","prompt":"do it","cwd":"/tmp/repo","verifyArgv":["go","test","./..."],"requestId":"wr-1"}}`, 200, &started)
	raw, _ := json.Marshal(started)
	if !bytes.Contains(raw, []byte("queued")) {
		t.Fatalf("started = %s", raw)
	}
	// The overlay-shaped retry dedupes through the same route.
	var replay map[string]any
	post(`{"action":"work/start","sessionId":"session-bot-a","payload":{"title":"fix flake","prompt":"do it","cwd":"/tmp/repo","verifyArgv":["go","test","./..."],"requestId":"wr-1"}}`, 200, &replay)
	if started["dispatchId"] != replay["dispatchId"] {
		t.Fatalf("idempotent replay mismatch: %v vs %v", started["dispatchId"], replay["dispatchId"])
	}
	// Dangerous verify argv never reaches the domain.
	post(`{"action":"work/start","sessionId":"session-bot-a","payload":{"title":"x","prompt":"y","cwd":"/r","verifyArgv":["sh","-c","id"]}}`, 500, nil)
	// Status reads back through the route.
	dispatchID, _ := started["dispatchId"].(string)
	var status map[string]any
	post(`{"action":"work/status","sessionId":"session-bot-a","payload":{"dispatchId":"`+dispatchID+`"}}`, 200, &status)
	if status["state"] != "queued" {
		t.Fatalf("status = %v", status)
	}
}
