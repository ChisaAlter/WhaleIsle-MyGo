package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/ui/i18n"
)

func TestNativeManagedTaskLifecycle(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(old) })

	const (
		root        = `C:\fixture\reports`
		instruction = "A local synthetic task"
		session     = "session-fixture"
		complex     = "DTSTART:20300101T090000Z\nRRULE:FREQ=MONTHLY;COUNT=5;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1"
		updated     = "DTSTART:20300101T090000Z\nRRULE:FREQ=MONTHLY;COUNT=7;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1"
	)
	var mu sync.Mutex
	row := map[string]any{}
	var calls []string
	generation := 0
	updateVersion := func() {
		generation++
		row["updatedAt"] = time.Date(2026, 12, 9, 0, 0, generation, 0, time.UTC).Format(time.RFC3339Nano)
	}
	var openedSession string
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://schedule-management-fixture.invalid"}}
	client.HTTP = &http.Client{Transport: scheduleUITransport(func(req *http.Request) (*http.Response, error) {
		var rpc struct {
			RPCID   string                                    `json:"rpcId"`
			Method  string                                    `json:"method"`
			Payload struct{ Args map[string]json.RawMessage } `json:"payload"`
		}
		if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
			return nil, err
		}
		var out any
		mu.Lock()
		defer mu.Unlock()
		switch rpc.Method {
		case "schedule/catalog":
			if len(row) == 0 {
				out = []any{}
			} else {
				out = []any{row}
			}
		case "schedule/deliveryLimits":
			out = map[string]int{"newSessionIntervalSeconds": 360}
		case "schedule/create":
			if len(row) != 0 {
				t.Error("manual confirmation created twice")
			}
			var call struct {
				Title, Prompt string
				Timing        struct{ Kind, RRule string }
				Target        struct {
					Kind   string
					Create struct{ CWD string }
				}
			}
			if err := json.Unmarshal(rpc.Payload.Args["request"], &call); err != nil {
				return nil, err
			}
			if call.Title != "Weekly summary" || call.Prompt != instruction || call.Target.Kind != "new" || call.Target.Create.CWD != root ||
				call.Timing.Kind != "rrule" || !strings.Contains(call.Timing.RRule, "\nRRULE:FREQ=MONTHLY;INTERVAL=1;BYMONTHDAY=31,-1;BYSETPOS=1") {
				t.Errorf("unexpected monthly create: %+v", call)
			}
			row = map[string]any{"id": "fixture-task", "const": "kept", "title": call.Title, "prompt": call.Prompt, "kind": "rrule", "rrule": call.Timing.RRule, "scheduledAt": "2030-12-09T08:00:00.000Z",
				"status": "active", "target": map[string]any{"kind": "new", "create": map[string]any{"cwd": root}}}
			updateVersion()
			calls = append(calls, "create")
			out = row
		case "schedule/edit":
			var call struct {
				ID, Action, ExpectedUpdatedAt string
				Patch                         struct {
					Target *schedstore.ScheduleDestination
					Active *bool
					Timing *struct{ Kind, RRule string }
				}
			}
			if err := json.Unmarshal(rpc.Payload.Args["request"], &call); err != nil {
				return nil, err
			}
			if call.ID != "fixture-task" || call.Action != "update" || call.ExpectedUpdatedAt != row["updatedAt"] {
				t.Errorf("edit was not bound to the exact shown revision: %+v", call)
				out = map[string]string{"code": "schedule_conflict"}
				break
			}
			switch {
			case call.Patch.Target != nil && call.Patch.Active == nil:
				if call.Patch.Timing != nil || row["rrule"] != complex {
					t.Errorf("saving a destination rewrote the existing complex recurrence: %+v", call.Patch.Timing)
				}
				if call.Patch.Target.Kind != "session" || call.Patch.Target.SessionID != session || call.Patch.Target.Create != nil {
					t.Errorf("incorrect destination: %+v", call.Patch.Target)
				}
				row["target"] = map[string]string{"kind": "session", "sessionId": session}
				calls = append(calls, "target")
			case call.Patch.Timing != nil && call.Patch.Target == nil && call.Patch.Active == nil:
				if call.Patch.Timing.Kind != "rrule" || call.Patch.Timing.RRule != updated {
					t.Errorf("explicit edit lost complex RRULE fields: %+v", call.Patch.Timing)
				}
				row["rrule"] = call.Patch.Timing.RRule
				calls = append(calls, "rrule")
			case call.Patch.Target == nil && call.Patch.Active != nil:
				if *call.Patch.Active {
					row["status"] = "active"
					calls = append(calls, "resume")
				} else {
					row["status"] = "paused"
					calls = append(calls, "pause")
				}
			default:
				t.Errorf("unexpected edit patch: %+v", call)
			}
			updateVersion()
			out = row // actual Host result is flat, without the old record wrapper.
		case "schedule/history":
			receipt, _ := row["lastDelivery"].(map[string]string)
			if receipt == nil {
				t.Error("history was read before the explicit navigation")
			}
			out = map[string]any{"id": "fixture-task", "records": []any{receipt}}
		case "schedule/view", "schedule/run":
			if string(rpc.Payload.Args["request"]) != `{"id":"fixture-task"}` {
				t.Errorf("unexpected run request %s", rpc.Payload.Args["request"])
			}
			if rpc.Method == "schedule/run" {
				calls = append(calls, "run")
				row["lastDelivery"] = map[string]string{
					"messageId": "fixture-notice", "targetSessionId": session,
					"scheduledAt": "2026-12-09T08:00:00.000Z", "deliveredAt": "2026-12-09T08:00:01.000Z",
				}
				updateVersion()
			}
			out = row
		default:
			t.Errorf("unexpected method (including prompt, profile and cleanup): %q", rpc.Method)
			return nil, fmt.Errorf("unsupported schedule fixture call")
		}
		data, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		body := fmt.Sprintf(`{"type":"server-response","rpcId":%q,"result":{"ok":true,"value":%s}}`, rpc.RPCID, data)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	store := schedstore.New()
	store.AttachWithVerifiedCleanup(client, nil, true)
	t.Cleanup(store.Detach)
	store.Refresh(context.Background(), "")
	start := awaitNativeCleanup(t, store, func(v schedstore.ViewState) bool { return v.OperationsAvailable })
	p := &Panel{initialized: true, connectionEpoch: start.ConnectionEpoch, statusFilter: "all"}
	model := Model{Store: store, OnNewTask: func(string) { t.Error("manual operation use chat prefill") }, SessionLinks: map[string]string{session: "Reports session"},
		OnOpenSession: func(link schedstore.Entry) {
			if link.Origin != client.Endpoint.Origin {
				t.Error("record link lost host ownership")
			}
			openedSession = link.SessionID
		},
		DeliveryLocations:        []DeliveryLocation{{ID: "registered-reports", Title: "Reports", Path: root}},
		ValidateDeliveryLocation: func(id, path string) bool { return id == "registered-reports" && path == root },
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c, model) }, 1070, 820)
	now := time.Now()
	tt.SetTime(now)
	anim := func() { now = now.Add(280 * time.Millisecond); tt.SetTime(now); tt.Frame() }
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v\n%s", label, err, strings.Join(tt.Texts(), " | "))
		}
		anim()
	}
	ready := func(valid func(schedstore.ViewState) bool) schedstore.ViewState {
		t.Helper()
		s := awaitNativeCleanup(t, store, func(v schedstore.ViewState) bool { return v.OperationsAvailable && valid(v) })
		anim()
		return s
	}
	assertCalls := func(want string) {
		t.Helper()
		mu.Lock()
		got := strings.Join(calls, ",")
		mu.Unlock()
		if got != want {
			t.Fatalf("calls = %s, want %s", got, want)
		}
	}

	click("Create manually")
	if !tt.Focused("Task name") {
		t.Fatal("manual form must place focus on its name field")
	}
	tt.Type("Weekly summary")
	tt.Key(0, ui.KeyTab)
	tt.Type(instruction)
	click("Create one session and reuse it")
	click("Create a new session each time")
	click("Host default working directory")
	click("Reports · " + root)
	ready(func(v schedstore.ViewState) bool { return v.DeliveryLimitSeconds == 360 })
	if !tt.HasText("at least 360 seconds") {
		t.Fatalf("missing Host limit: %v", tt.Texts())
	}
	assertCalls("")
	click("Once")
	click("Repeat from a date")
	if _, ok := tt.Find("Recurrence interval"); !ok {
		t.Fatalf("explicit anchor preset was not rendered: %v", tt.Texts())
	}
	click("Repeat from a date")
	click("Monthly")
	tt.Scroll(535, 435, 0, -350)
	tt.SettleScroll()
	anim()
	fields := tt.FindAll("Day of month")
	if len(fields) < 2 {
		t.Fatalf("missing monthly day field: %v", tt.Texts())
	}
	box := fields[len(fields)-1]
	tt.ClickAt(box.X+box.W/2, box.Y+box.H/2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("31")
	anim()
	click("Create task")
	ready(func(v schedstore.ViewState) bool {
		return len(v.Rows) == 1 && v.Rows[0].Target.Kind == "new" && v.Rows[0].SessionID == ""
	})
	assertCalls("create")

	click("Open task: Weekly summary")
	if d := p.drafts[p.selected]; d == nil || d.Kind != monthlyKind || d.MonthDay != "31" {
		t.Fatal("the committed supported recurrence did not reopen as a monthly rule")
	}
	revision := store.Published().Value.CatalogRevision
	mu.Lock()
	row["rrule"] = complex
	updateVersion()
	mu.Unlock()
	store.Refresh(context.Background(), "")
	ready(func(v schedstore.ViewState) bool { return v.CatalogRevision > revision })
	if d := p.drafts[p.selected]; d == nil || d.Kind != rawRRuleKind || d.RRule != complex {
		t.Fatal("complex recurrence was not rendered verbatim in the Advanced editor")
	}
	click("Create a new session each time")
	click("Existing session")
	click("Choose an existing session")
	click("Reports session")
	click("Save changes")
	ready(func(v schedstore.ViewState) bool { return len(v.Rows) == 1 && v.Rows[0].SessionID == session })
	assertCalls("create,target")
	if p.drafts[p.selected] == nil || p.drafts[p.selected].dirty() {
		t.Fatal("confirmed target edit lost its selection or left a misleading draft")
	}

	if d := p.drafts[p.selected]; d == nil || d.RRule != complex {
		t.Fatal("metadata-only save did not preserve the stored recurrence")
	}
	tt.Scroll(825, 620, 0, -330)
	tt.SettleScroll()
	anim()
	click("RRULE recurrence")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(updated)
	anim()
	click("Save changes")
	ready(func(v schedstore.ViewState) bool {
		var row struct{ RRule string }
		_ = json.Unmarshal(v.Rows[0].Raw, &row)
		return row.RRule == updated
	})
	assertCalls("create,target,rrule")
	menu := func(item string) { t.Helper(); click("Automation task actions"); click(item) }
	menu("Pause task")
	ready(func(v schedstore.ViewState) bool { return v.Rows[0].Status == "paused" })
	menu("Resume task")
	ready(func(v schedstore.ViewState) bool { return v.Rows[0].Status == "active" })
	menu("Run now")
	if !tt.Focused("Cancel running now") {
		t.Fatalf("confirmation must default to cancel: review=%t, rects=%v, texts=%v", p.runReview != nil, tt.FindAll("Cancel running now"), tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	anim()
	assertCalls("create,target,rrule,pause,resume")

	menu("Run now")
	before := store.Published().Value.CatalogRevision
	mu.Lock()
	updateVersion()
	mu.Unlock()
	store.Refresh(context.Background(), "")
	ready(func(v schedstore.ViewState) bool { return v.CatalogRevision > before })
	if !tt.HasText("Catalog or destination changed.") {
		t.Fatal("open review did not become stale")
	}
	assertCalls("create,target,rrule,pause,resume")
	click("Cancel running now")
	menu("Run now")
	click("Confirm delivery now")
	ready(func(v schedstore.ViewState) bool {
		return v.OperationNotice != nil && v.OperationNotice.Operation == schedstore.RunTask
	})
	assertCalls("create,target,rrule,pause,resume,run")
	if !tt.HasText("confirmed message delivery") || tt.HasText("task execution completed") {
		t.Fatalf("settled UI must report only acknowledged delivery: %v", tt.Texts())
	}
	click("Records")
	for deadline := time.Now().Add(2 * time.Second); !tt.HasText("Reports session") && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
	click("Reports session")
	if openedSession != session {
		t.Fatalf("history did not open the exact linked session: %q", openedSession)
	}
	assertCalls("create,target,rrule,pause,resume,run")
}

func TestValidationMessageLocalizesTypedValidationWithoutRawLeak(t *testing.T) {
	old := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(old) })

	err := validationError{zh: "请输入任务内容", en: "Enter a task instruction."}
	i18n.SetLocale(i18n.LocaleZH)
	if got := validationMessage(err); got != "请输入任务内容" {
		t.Fatalf("zh validationMessage = %q", got)
	}
	i18n.SetLocale(i18n.LocaleEN)
	if got := validationMessage(err); got != "Enter a task instruction." {
		t.Fatalf("en validationMessage = %q", got)
	}

	raw := errors.New("opaque internal fault token")
	if got := validationMessage(raw); strings.Contains(got, "opaque internal fault token") || got == "" {
		t.Fatalf("unexpected raw fallback validationMessage = %q", got)
	}
}
