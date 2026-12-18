package assistantctl

import (
	"os"
	"path/filepath"

	"encoding/json"
	"strings"
	"testing"
	dshbotstore "whaleisle/internal/store/dshbot"
)

func TestCaptainLazyOpenAndDispatch(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	if svc.CaptainService() != nil {
		t.Fatal("captain service must stay unattached before the deferred open")
	}
	if _, err := svc.DispatchCaptain(t.Context(), "items/list", json.RawMessage(`{}`)); err == nil {
		t.Fatal("dispatch before open must fail")
	}
	svc.OpenCaptain(dir)
	if svc.CaptainService() == nil {
		t.Fatal("captain service not attached")
	}
	payload := json.RawMessage(`{"principal":{"kind":"bot","botId":"bot-a"},"command":{"ownerBotId":"bot-a","title":"wired"}}`)
	res, err := svc.DispatchCaptain(t.Context(), "items/add", payload)
	if err != nil {
		t.Fatal(err)
	}
	_ = res
	list, err := svc.DispatchCaptain(t.Context(), "items/list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list)
	if !strings.Contains(string(raw), "wired") {
		t.Fatalf("list = %s", raw)
	}
}

func TestCaptainOpenErrorSurfaces(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.AttachCaptain(nil, errTestCaptain)
	if svc.CaptainService() != nil {
		t.Fatal("failed open must not attach a service")
	}
	if _, err := svc.DispatchCaptain(t.Context(), "items/list", json.RawMessage(`{}`)); err == nil {
		t.Fatal("dispatch must surface the load error")
	}
}

type captainTestError struct{}

func (captainTestError) Error() string { return "boom" }

var errTestCaptain error = captainTestError{}

func openBridgeRoster(t *testing.T, userData string) {
	t.Helper()
	dir := filepath.Join(userData, "assistant", "dshbot")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	snap := `{"fetchedAt":"now","rows":[{"id":"bot-a","kind":"bot","name":"Alpha","sessionId":"session-bot-a","displayLabel":"Alpha"},{"id":"room-1","kind":"room","name":"Room","sessionId":"session-room-1","displayLabel":"Room"}]}`
	if err := os.WriteFile(filepath.Join(dir, "roster.json"), []byte(snap), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchCaptainFromHostDerivesBotPrincipal(t *testing.T) {
	dir := t.TempDir()
	openBridgeRoster(t, dir)
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	roster, err := dshbotstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc.AttachDshbotRoster(roster)

	// A known bot session writes with the derived bot principal even when the
	// payload forges an owner principal.
	payload := json.RawMessage(`{"principal":{"kind":"owner"},"command":{"ownerBotId":"bot-a","title":"bridged"}}`)
	if _, err := svc.DispatchCaptainFromHost(t.Context(), "items/add", "session-bot-a", payload); err != nil {
		t.Fatal(err)
	}
	list, err := svc.DispatchCaptainFromHost(t.Context(), "items/list", "session-bot-a", json.RawMessage(`{"mine":true}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list)
	if !strings.Contains(string(raw), "bridged") || !strings.Contains(string(raw), "bot-a") {
		t.Fatalf("list = %s", raw)
	}

	// Unknown sessions, room sessions and empty sessions never write.
	for _, sessionID := range []string{"session-user", "session-room-1", ""} {
		_, err := svc.DispatchCaptainFromHost(t.Context(), "items/add", sessionID, payload)
		if err == nil || !strings.Contains(err.Error(), "items_unavailable") {
			t.Fatalf("session %q err = %v", sessionID, err)
		}
	}
}

func TestDispatchCaptainFromHostWithoutRosterFailsClosed(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	payload := json.RawMessage(`{"command":{"ownerBotId":"bot-a","title":"x"}}`)
	if _, err := svc.DispatchCaptainFromHost(t.Context(), "items/add", "session-bot-a", payload); err == nil {
		t.Fatal("no roster means no bot mapping; the write must be refused")
	}
}
