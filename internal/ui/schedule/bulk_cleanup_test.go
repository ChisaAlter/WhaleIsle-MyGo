package schedule

import (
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
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/ui/i18n"
)

func bulkCleanupNativeFixture(t *testing.T, verified bool) (*Panel, Model, *atomic.Int32) {
	t.Helper()
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(old) })
	var cleaned atomic.Int32
	store := schedstore.New()
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://schedule-ui-fixture.invalid"}}
	client.HTTP = &http.Client{Transport: scheduleUITransport(func(req *http.Request) (*http.Response, error) {
		var call struct {
			RPCID   string `json:"rpcId"`
			Method  string
			Payload struct {
				Args map[string]json.RawMessage
			}
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			return nil, err
		}
		result := ""
		switch call.Method {
		case "schedule/catalog":
			catalog := `[{"id":"active","sessionId":"fixture-a","title":"Active fixture","status":"active"}`
			if cleaned.Load() == 0 {
				catalog += `,{"id":"ended-b","sessionId":"fixture-b","title":"Ended fixture B","status":"ended"},{"id":"ended-c","sessionId":"fixture-c","title":"Ended fixture C","status":"ended"}`
			}
			result = catalog + "]"
		case "schedule/deleteInactive":
			if len(call.Payload.Args) != 0 {
				t.Errorf("search/workspace selector leaked into a Host-wide action: %v", call.Payload.Args)
			}
			cleaned.Add(1)
			result = `{"deleted":2}`
		default:
			t.Errorf("unexpected RPC, including per-task fallback: %q", call.Method)
			return nil, fmt.Errorf("unexpected schedule fixture RPC")
		}
		body := fmt.Sprintf(`{"type":"server-response","rpcId":%q,"result":{"ok":true,"value":%s}}`, call.RPCID, result)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	store.AttachWithVerifiedCleanup(client, nil, verified)
	t.Cleanup(store.Detach)
	store.Refresh(context.Background(), "fixture-a")
	snap := awaitNativeCleanup(t, store, func(v schedstore.ViewState) bool { return v.CatalogReady })
	p := &Panel{initialized: true, connectionEpoch: snap.ConnectionEpoch, statusFilter: "all", recentZones: []string{"UTC"}}
	return p, Model{Store: store, SessionID: "fixture-a", ThemeID: "deepseek.light", OnNewTask: func(string) {}}, &cleaned
}

func awaitNativeCleanup(t *testing.T, store *schedstore.Store, settled func(schedstore.ViewState) bool) schedstore.ViewState {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		changed := store.Changed()
		v := store.Published().Value
		if settled(v) {
			return v
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("fixture did not settle: %+v", v)
		}
	}
}

func TestNativeEndedBulkCleanupReviewScopeAndDefaultCancel(t *testing.T) {
	p, model, writes := bulkCleanupNativeFixture(t, true)
	p.query = "not a matching task"
	tt := ui.NewTester(func(c *ui.Context) { p.View(c, model) }, 540, 700)
	now := time.Now()
	tt.SetTime(now)
	settleDialogMotion := func() {
		now = now.Add(250 * time.Millisecond)
		tt.SetTime(now)
	}
	open := func() {
		t.Helper()
		if err := tt.Click("Clear ended tasks"); err != nil {
			t.Fatal(err)
		}
		settleDialogMotion()
	}
	open()
	for _, text := range []string{
		"Clear all ended tasks on this Host?",
		"across all workspaces and sessions on the current Host",
		"saved run records",
		"cannot be undone",
		"search and filters do not restrict the scope",
	} {
		if !tt.HasText(text) {
			t.Fatalf("confirmation omitted %q: %v", text, tt.Texts())
		}
	}
	if !tt.Focused("Cancel clearing ended tasks") || writes.Load() != 0 {
		t.Fatal("dialog did not default to Cancel, or opening it sent a mutation")
	}
	tt.Key(0, ui.KeyEnter)
	if tt.HasText("Clear all ended tasks on this Host?") || writes.Load() != 0 {
		t.Fatal("activating the default Cancel did not dismiss without mutation")
	}
	settleDialogMotion()
	open()
	tt.Key(0, ui.KeyEscape)
	if tt.HasText("Clear all ended tasks on this Host?") || writes.Load() != 0 {
		t.Fatal("Escape did not dismiss without mutation")
	}
	settleDialogMotion()
	open()
	before := model.Store.Published().Value.CatalogRevision
	if err := tt.Click("Confirm clearing ended tasks"); err != nil {
		t.Fatal(err)
	}
	after := awaitNativeCleanup(t, model.Store, func(v schedstore.ViewState) bool {
		return v.CatalogRevision > before && v.CatalogReady && v.EndedCleanupNotice != nil
	})
	tt.Frame()
	if writes.Load() != 1 || !tt.HasText("Cleared 2 ended tasks.") || len(after.Rows) != 1 || after.Rows[0].ID != "active" {
		t.Fatalf("one confirmed batch and its readback expected: writes=%d view=%v rows=%v", writes.Load(), tt.Texts(), after.Rows)
	}
}

func TestNativeEndedBulkCleanupIsAbsentForUnverifiedHost(t *testing.T) {
	p, model, writes := bulkCleanupNativeFixture(t, false)
	tt := ui.NewTester(func(c *ui.Context) { p.View(c, model) }, 540, 700)
	if _, exists := tt.Find("Clear ended tasks"); exists || writes.Load() != 0 {
		t.Fatal("unsupported Host exposed a cleanup command")
	}
}
