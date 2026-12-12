package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh"
	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

// An in-process transport exercises the actual native card and Host adapter
// without credentials, a model connection, or an external service.
func TestOrderedModelCatalogSavesRevisionScopedArrayAndCancelsDraft(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	const ns = "llm-deepseek-api-key"
	const alphaFirst = "Reorder model alpha (1 of 2)"
	const alphaSecond = "Reorder model alpha (2 of 2)"
	schema := json.RawMessage(`{"type":"object","dict":{"models":{"type":"array","inner":{"type":"object","dict":{"id":{"type":"string"}}}}}}`)
	type mutation struct {
		Namespace string `json:"ns"`
		Revision  int    `json:"expectedRevision"`
		Ops       []struct {
			Op    string           `json:"op"`
			Path  []string         `json:"path"`
			Value []map[string]any `json:"value"`
		} `json:"ops"`
	}
	var mu sync.Mutex
	saved := json.RawMessage(`{"models":[{"id":"alpha","untouched":{"note":"preserve"}},{"id":"beta"}]}`)
	revision := 7
	writes := []mutation{}
	wireView := func() map[string]any {
		return map[string]any{"ns": ns, "schema": schema, "revision": revision, "value": saved, "user": saved}
	}
	s := store.New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://model-reorder.fixture.invalid"}, HTTP: &http.Client{Transport: galleryTransport(func(r *http.Request) (*http.Response, error) {
		var request struct {
			Method  string `json:"method"`
			RPCID   any    `json:"rpcId"`
			Payload struct {
				Args mutation `json:"args"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		var answer any
		switch request.Method {
		case "settings/describe":
			answer = map[string]any{"writable": true, "hasDocument": true, "namespaces": []any{wireView()}}
		case "settings/mutate":
			m := request.Payload.Args
			writes = append(writes, m)
			if len(m.Ops) == 1 {
				data, err := json.Marshal(map[string]any{"models": m.Ops[0].Value})
				if err != nil {
					return nil, err
				}
				saved, revision = data, revision+1
			}
			answer = wireView()
		default:
			answer = []any{}
		}
		rec := httptest.NewRecorder()
		_ = json.NewEncoder(rec).Encode(map[string]any{"type": "server-response", "rpcId": request.RPCID, "result": map[string]any{"ok": true, "value": answer}})
		return rec.Result(), nil
	})}}, nil)
	s.RefreshDescribe(context.Background())
	for deadline := time.Now().Add(time.Second); s.Snapshot().Value.Loading && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	snapshot := s.Snapshot().Value
	if !snapshot.Described || !snapshot.Writable {
		t.Fatalf("fixture not ready: %+v", snapshot)
	}

	newEditor := func() (*ui.Tester, *bool) {
		closed := new(bool)
		editor := ui.NewTester(func(c *ui.Context) {
			ui.Scroll(c).Fill().Padding(16).Children(func() {
				if !*closed {
					modelNamespaceEditor(c, Model{Store: s, Models: &ModelsAccess{}}, ns, func() { *closed = true })
				}
			})
		}, 600, 740)
		return editor, closed
	}
	click := func(tt *ui.Tester, label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("missing %q: %v (%v)", label, err, tt.Texts())
		}
	}
	draft, _ := newEditor()
	click(draft, alphaFirst)
	click(draft, "Move down")
	if !draft.HasText(alphaSecond) {
		t.Fatal("native editor did not show the new draft order")
	}
	mu.Lock()
	count := len(writes)
	mu.Unlock()
	if count != 0 {
		t.Fatal("reorder unexpectedly wrote before Save")
	}
	click(draft, i18n.T(i18n.KeySettingsWhaleCancel))
	editor, closed := newEditor()
	if !editor.HasText(alphaFirst) {
		t.Fatal("cancel retained the uncommitted order")
	}
	click(editor, alphaFirst)
	click(editor, "Move down")
	click(editor, i18n.T(i18n.KeySettingsSave))
	for deadline := time.Now().Add(time.Second); !*closed && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		editor.Frame()
	}
	if !*closed {
		t.Fatalf("save did not finish: %v", editor.Texts())
	}
	mu.Lock()
	observed := append([]mutation(nil), writes...)
	mu.Unlock()
	if len(observed) != 1 || observed[0].Namespace != ns || observed[0].Revision != 7 || len(observed[0].Ops) != 1 {
		t.Fatalf("expected one scoped revision-bound update, got %+v", observed)
	}
	op := observed[0].Ops[0]
	if op.Op != "set" || len(op.Path) != 1 || op.Path[0] != "models" || len(op.Value) != 2 ||
		op.Value[0]["id"] != "beta" || op.Value[1]["id"] != "alpha" || configurationObjectValue(op.Value[1]["untouched"])["note"] != "preserve" {
		t.Fatalf("write did not preserve order/hidden payload: %+v", op)
	}
	reopened, _ := newEditor()
	if !reopened.HasText(alphaSecond) {
		t.Fatal("reopened native editor lost the saved order")
	}
}
