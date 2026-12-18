package captain

import (
	"context"
	"encoding/json"
	"testing"
)

func dispatchBridge(t *testing.T, s *Service, action string, p Principal, payload string) (any, error) {
	t.Helper()
	return s.DispatchBridged(context.Background(), action, p, json.RawMessage(payload))
}

func TestDispatchBridgedCreatesWithDerivedPrincipal(t *testing.T) {
	s := openTest(t)
	value, err := dispatchBridge(t, s, "items/add", BotPrincipal("bot-a"),
		`{"principal":{"kind":"owner"},"command":{"title":"bridge item","ownerBotId":"bot-a"},"requestId":"r1"}`)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	res, ok := value.(Result)
	if !ok || res.Item == nil {
		t.Fatalf("result = %#v", value)
	}
	if res.Item.MadeByBotID != "bot-a" || res.Item.OwnerBotID != "bot-a" {
		t.Fatalf("attribution = %q/%q", res.Item.MadeByBotID, res.Item.OwnerBotID)
	}
}

func TestDispatchBridgedRejectsOwnerPrincipal(t *testing.T) {
	s := openTest(t)
	if _, err := dispatchBridge(t, s, "items/add", OwnerPrincipal(), `{"command":{"title":"x"}}`); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("err = %v", err)
	}
	if _, err := dispatchBridge(t, s, "items/add", Principal{}, `{"command":{"title":"x"}}`); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("empty principal err = %v", err)
	}
}

func TestDispatchBridgedStripsForgedOwnerPayloadPrincipal(t *testing.T) {
	s := openTest(t)
	// A forged owner principal in the payload must not enable owner-only
	// transitions; the derived bot principal governs.
	if _, err := dispatchBridge(t, s, "items/add", BotPrincipal("bot-a"), `{"command":{"title":"x","ownerBotId":"bot-a"}}`); err != nil {
		t.Fatal(err)
	}
	item := s.List(ListFilter{}).Items[0]
	payload, _ := json.Marshal(map[string]any{
		"principal": map[string]string{"kind": "owner"},
		"command":   map[string]any{"uid": item.UID, "status": StatusDone},
	})
	if _, err := s.DispatchBridged(context.Background(), "items/set", BotPrincipal("bot-a"), payload); err == nil {
		t.Fatal("forged owner principal reached done")
	}
	if got := s.List(ListFilter{}).Items[0].Status; got != StatusPlanned {
		t.Fatalf("status = %q", got)
	}
}

func TestDispatchBridgedMineFilterAndNumberRefs(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	mine := createItem(t, s, owner, Command{OwnerBotID: "bot-a"})
	createItem(t, s, owner, Command{OwnerBotID: "bot-b"})
	value, err := dispatchBridge(t, s, "items/list", BotPrincipal("bot-a"), `{"mine":true}`)
	if err != nil {
		t.Fatal(err)
	}
	page := value.(ListPage)
	if len(page.Items) != 1 || page.Items[0].UID != mine.UID {
		t.Fatalf("mine page = %#v", page.Items)
	}
	// #number resolves in command uid and in top-level uid.
	commentPayload, _ := json.Marshal(map[string]any{"command": map[string]any{"uid": "#1", "text": "hi"}})
	if _, err := s.DispatchBridged(context.Background(), "items/comment", BotPrincipal("bot-a"), commentPayload); err != nil {
		t.Fatalf("comment by number: %v", err)
	}
	show, err := dispatchBridge(t, s, "items/show", BotPrincipal("bot-a"), `{"uid":"1"}`)
	if err != nil {
		t.Fatalf("show by number: %v", err)
	}
	if shown := show.(Show); shown.Item.UID != mine.UID {
		t.Fatalf("show = %#v", shown.Item)
	}
}

func TestDispatchBridgedListDoesNotRequireOwnership(t *testing.T) {
	s := openTest(t)
	createItem(t, s, OwnerPrincipal(), Command{OwnerBotID: "bot-b"})
	value, err := dispatchBridge(t, s, "items/list", BotPrincipal("bot-a"), `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.(ListPage).Items) != 1 {
		t.Fatal("reads are not ownership-restricted")
	}
}
