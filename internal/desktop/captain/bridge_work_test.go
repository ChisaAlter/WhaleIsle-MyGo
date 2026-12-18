package captain

import "testing"

func TestDispatchBridgedWorkStartListStatus(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{OwnerBotID: "bot-a"})

	value, err := dispatchBridge(t, s, "work/start", BotPrincipal("bot-a"),
		`{"title":"fix it","prompt":"do the work","cwd":"/tmp/repo","itemUid":"#1","verifyArgv":["go","test","./..."],"requestId":"wr-1"}`)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	x, ok := value.(*Execution)
	if !ok {
		if ptr, isPtr := value.(*Execution); isPtr {
			x = ptr
		} else {
			t.Fatalf("start result = %#v", value)
		}
	}
	if x.ItemUID != item.UID {
		t.Fatalf("item ref resolution: %q want %q", x.ItemUID, item.UID)
	}
	if x.State != WorkQueued {
		t.Fatalf("state %s", x.State)
	}

	// Idempotent replay through the bridge.
	again, err := dispatchBridge(t, s, "work/start", BotPrincipal("bot-a"),
		`{"title":"fix it","prompt":"do the work","cwd":"/tmp/repo","itemUid":"#1","verifyArgv":["go","test","./..."],"requestId":"wr-1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if again.(*Execution).DispatchID != x.DispatchID {
		t.Fatal("bridge replay must return the original execution")
	}

	// work/list with mine.
	listValue, err := dispatchBridge(t, s, "work/list", BotPrincipal("bot-a"), `{"mine":true}`)
	if err != nil {
		t.Fatal(err)
	}
	list := listValue.([]*Execution)
	if len(list) != 1 || list[0].DispatchID != x.DispatchID {
		t.Fatalf("list = %#v", list)
	}
	// Another bot sees nothing under mine.
	otherList, err := dispatchBridge(t, s, "work/list", BotPrincipal("bot-b"), `{"mine":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(otherList.([]*Execution)) != 0 {
		t.Fatal("mine must scope to the calling bot")
	}

	// work/status.
	statusValue, err := dispatchBridge(t, s, "work/status", BotPrincipal("bot-a"),
		`{"dispatchId":"`+x.DispatchID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if statusValue.(*Execution).Spec.Title != "fix it" {
		t.Fatalf("status = %#v", statusValue)
	}
	if _, err := dispatchBridge(t, s, "work/status", BotPrincipal("bot-a"), `{"dispatchId":"wd-missing"}`); errCode(err) != ErrCodeNotFound {
		t.Fatalf("missing err = %v", err)
	}
}

func TestDispatchBridgedWorkStartRejectsForgedPrincipal(t *testing.T) {
	s := openTest(t)
	// Owner principals can never dispatch work.
	if _, err := dispatchBridge(t, s, "work/start", OwnerPrincipal(),
		`{"title":"x","prompt":"y","cwd":"/tmp/r"}`); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("owner err = %v", err)
	}
	// A forged principal key in the payload is stripped; the derived bot is used.
	value, err := dispatchBridge(t, s, "work/start", BotPrincipal("bot-a"),
		`{"principal":{"kind":"bot","botId":"bot-z"},"title":"x","prompt":"y","cwd":"/tmp/r"}`)
	if err != nil {
		t.Fatal(err)
	}
	if value.(*Execution).BotID != "bot-a" {
		t.Fatalf("forged bot reached the execution: %s", value.(*Execution).BotID)
	}
}

func TestDispatchBridgedWorkStartValidation(t *testing.T) {
	s := openTest(t)
	if _, err := dispatchBridge(t, s, "work/start", BotPrincipal("bot-a"),
		`{"title":"x","prompt":"y","cwd":"/tmp/r","into":"same-folder","baseRef":"main"}`); err == nil {
		t.Fatal("same-folder with baseRef must be rejected")
	}
	if _, err := dispatchBridge(t, s, "work/start", BotPrincipal("bot-a"),
		`{"title":"x","prompt":"y","cwd":"/tmp/r","verifyArgv":["sh","-c","x"]}`); err == nil {
		t.Fatal("shell verify argv must be rejected")
	}
}
