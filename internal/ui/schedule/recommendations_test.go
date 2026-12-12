package schedule

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func emptyScheduleFixture(t *testing.T) *scheduleUIFixture {
	t.Helper()
	f := newScheduleUIFixture(t)
	f.mu.Lock()
	f.rows = []map[string]any{}
	f.methods = nil
	f.mu.Unlock()
	f.store.Refresh(context.Background(), "viewer")
	f.wait(t, func() bool { return f.store.Published().Value.CatalogReady })
	return f
}

func TestScheduleRecommendationsOpenOnlyAnUnsentDraft(t *testing.T) {
	f := emptyScheduleFixture(t)
	p, m := f.panel()
	var opened []string
	m.OnNewTask = func(prompt string) { opened = append(opened, prompt) }
	tt := ui.NewTester(func(c *ui.Context) { p.View(c, m) }, 1080, 720)

	for _, item := range taskRecommendations() {
		if !tt.HasText(item.title) {
			t.Fatalf("missing recommendation %q", item.title)
		}
	}
	tt.SetSize(392, 720)
	if err := tt.Click("Daily brief"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || !strings.Contains(opened[0], "09:00") || !strings.Contains(opened[0], "in this workspace") {
		t.Fatalf("recommendation delivered wrong draft: %q", opened)
	}
	if err := tt.Click("New automation task"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 2 || opened[1] != defaultAutomationDraft() {
		t.Fatalf("Empty-state New delivered wrong draft: %q; New bounds: %v; daily recommendation bounds: %v",
			opened, tt.FindAll("New automation task"), tt.FindAll("Daily brief"))
	}
	if err := tt.Click("New"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 3 || opened[2] != defaultAutomationDraft() {
		t.Fatalf("Header New delivered wrong draft: %q", opened)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, method := range f.methods {
		if method != "schedule/catalog" && method != "schedule/list" {
			t.Fatalf("draft gesture made unexpected RPC %q", method)
		}
	}
	if len(f.writes) != 0 {
		t.Fatalf("draft gesture mutated schedules: %v", f.writes)
	}
}

func TestScheduleRecommendationsRequireAnAuthoritativeUnfilteredEmptyCatalog(t *testing.T) {
	f := emptyScheduleFixture(t)
	p, m := f.panel()
	m.OnNewTask = func(string) { t.Error("a state change started a draft") }
	tt := ui.NewTester(func(c *ui.Context) { p.View(c, m) }, 1100, 740)
	if !tt.HasText("Recommended templates") {
		t.Fatal("ready empty catalog did not show recommendations")
	}
	p.query = "not registered"
	tt.Frame()
	if tt.HasText("Recommended templates") || !tt.HasText("No matching tasks") {
		t.Fatalf("search results misrepresented as an unfiltered empty catalog: %v", tt.Texts())
	}
	p.query, p.statusFilter = "", "inactive"
	tt.Frame()
	if tt.HasText("Recommended templates") || !tt.HasText("No inactive automation tasks") {
		t.Fatalf("inactive filter misrepresented as an unfiltered empty catalog: %v", tt.Texts())
	}
	p.statusFilter = "all"
	f.mu.Lock()
	f.failRead = true
	f.mu.Unlock()
	f.store.Refresh(context.Background(), "viewer")
	f.wait(t, func() bool { return f.store.Published().Value.Err != nil })
	tt.Frame()
	if tt.HasText("Recommended templates") || !tt.HasText("Could not load tasks.") {
		t.Fatalf("failed catalog misrepresented as empty: %v", tt.Texts())
	}
	f.store.Attach(nil, nil)
	tt.Frame()
	if tt.HasText("Recommended templates") || !tt.HasText("Connect to the Host to manage tasks.") {
		t.Fatalf("disconnected catalog misrepresented as empty: %v", tt.Texts())
	}
}
