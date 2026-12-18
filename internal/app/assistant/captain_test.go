package assistantctl

import (
	"encoding/json"
	"strings"
	"testing"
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
