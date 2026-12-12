package settings

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"
	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

func TestOrderedModelCatalogKeyboardMovesWholeRowsAndKeepsFocus(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	// Configuration order is the model array's order, not a separately stored list.
	alpha := map[string]any{"id": "alpha", "unknown": map[string]any{"keep": "this model's data"}}
	rows := []any{alpha, map[string]any{"id": "beta"}, map[string]any{"id": "gamma"}}
	m := Model{Store: store.New()}
	changes := 0
	tt := ui.NewTester(func(c *ui.Context) {
		configurationModels(c, m, store.ViewState{Writable: true}, "fixture", true, rows, nil, func(next []any) {
			changes++
			rows = next
		}, nil, c.Theme().Text, c.Theme().TextMuted)
	}, 520, 520)

	tt.Key(0, ui.KeyTab)
	if !tt.Focused("Reorder model alpha (1 of 3)") {
		t.Fatalf("first model reorder handle did not receive keyboard focus: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyDown)
	if !tt.Focused("Reorder model alpha (2 of 3)") || configurationObjectValue(rows[0])["id"] != "beta" ||
		!reflect.DeepEqual(rows[1], alpha) || changes != 1 {
		t.Fatalf("model order, unchanged fields or focus lost: %#v changes=%d", rows, changes)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	if !tt.Focused("Reorder model alpha (3 of 3)") || !reflect.DeepEqual(rows[2], alpha) || changes != 2 {
		t.Fatalf("moving at end must not wrap or commit again: %#v changes=%d", rows, changes)
	}
}

func TestOrderedModelCatalogDragKeepsTheExpandedModelsDraft(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	drafts := map[string]*string{}
	m := Model{Store: store.New(), DraftPtr: func(key, seed string) *string {
		if drafts[key] == nil {
			drafts[key] = &seed
		}
		return drafts[key]
	}}
	rows := []any{
		map[string]any{"id": "alpha", "contextWindow": float64(16000)},
		map[string]any{"id": "beta", "contextWindow": float64(8000)},
		map[string]any{"id": "gamma"},
	}
	saving, writable, ordered := false, true, true
	changes := 0
	const width = 350
	tt := ui.NewTester(func(c *ui.Context) {
		configurationModels(c, m, store.ViewState{Writable: writable, Saving: saving}, "fixture", ordered, rows, []store.Field{{Key: "name"}, {Key: "contextWindow"}}, func(next []any) {
			changes++
			rows = next
		}, nil, c.Theme().Text, c.Theme().TextMuted)
	}, width, 520)
	tt.SetDark(true)
	if err := tt.Click("Model options"); err != nil {
		t.Fatal(err)
	}
	if err := tt.SetValue("Context window", "24K"); err != nil {
		t.Fatal(err)
	}
	position := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > width {
			t.Fatalf("missing/clipped model control %q at %v", label, r)
		}
		return r
	}
	from := position("Reorder model alpha (1 of 3)")
	to := position("Reorder model gamma (3 of 3)")
	x, y := from.X+from.W/2, from.Y+from.H/2
	yAfter := to.Y + to.H - 1
	tt.Press(x, y)
	tt.Move(x+6, y)
	tt.Move(to.X+to.W/2, yAfter)
	tt.Release(to.X+to.W/2, yAfter)
	active := position("Reorder model alpha (3 of 3)")
	expanded := position("Context window")
	if expanded.Y <= active.Y || configurationObjectValue(rows[2])["contextWindow"] != float64(24000) ||
		configurationObjectValue(rows[0])["contextWindow"] != float64(8000) || changes != 2 {
		t.Fatalf("row draft or disclosure attached to its former index: %#v changes=%d", rows, changes)
	}
	for _, lock := range []struct {
		name             string
		writable, saving bool
	}{{"read-only", false, false}, {"saving", true, true}} {
		t.Run(lock.name, func(t *testing.T) {
			writable, saving = lock.writable, lock.saving
			tt.Frame()
			active = position("Reorder model alpha (3 of 3)")
			tt.ClickAt(active.X+active.W/2, active.Y+active.H/2)
			tt.Key(0, ui.KeyUp)
			if tt.HasText("Move up") || changes != 2 {
				t.Fatalf("locked control exposed or took actions: %v, changes=%d", tt.Texts(), changes)
			}
		})
	}
	ordered, writable, saving = false, true, false
	tt.Frame()
	if tt.HasText("Reorder model alpha (3 of 3)") {
		t.Fatal("the ID-map editor advertised durable ordering")
	}
}

func TestOrderedModelCatalogEnterOpensMoveActions(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	m := Model{Store: store.New()}
	rows := []any{map[string]any{"id": "alpha"}, map[string]any{"id": "beta"}}
	tt := ui.NewTester(func(c *ui.Context) {
		configurationModels(c, m, store.ViewState{Writable: true}, "fixture", true, rows, nil, func(next []any) { rows = next }, nil, c.Theme().Text, c.Theme().TextMuted)
	}, 360, 480)
	tt.Key(0, ui.KeyTab)
	tt.Key(0, ui.KeyEnter)
	if !tt.HasText("Move up") || !tt.HasText("Move down") {
		t.Fatalf("no accessible move menu: %v", tt.Texts())
	}
	if err := tt.Click("Move up"); err != nil {
		t.Fatal(err)
	}
	if configurationObjectValue(rows[0])["id"] != "alpha" {
		t.Fatal("disabled boundary action moved first row")
	}
	if err := tt.Click("Move down"); err != nil {
		t.Fatal(err)
	}
	if configurationObjectValue(rows[1])["id"] != "alpha" || !tt.Focused("Reorder model alpha (2 of 2)") {
		t.Fatalf("menu moved the wrong row or did not restore focus: %#v %v", rows, tt.Texts())
	}
}
