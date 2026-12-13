package bridge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func TestScriptSerializesConfigAndEmbedsBridgeSource(t *testing.T) {
	cfg := Config{
		Platform: "linux",
		WindowID: 42,
		Version:  "0.3.1",
		Secret:   "secret-token",
	}
	script := Script(cfg)
	if !strings.HasPrefix(script, "(function(__MYGO_CONFIG__){\n") {
		t.Fatalf("unexpected Script prefix: %q", script[:min(len(script), 40)])
	}
	if !strings.Contains(script, source) || len(source) == 0 {
		t.Fatal("Script did not embed non-empty bridge.js source")
	}
	suffixIdx := strings.LastIndex(script, "})(")
	if suffixIdx < 0 || !strings.HasSuffix(script, ");") {
		t.Fatalf("Script missing IIFE config argument wrapper")
	}
	rawJSON := script[suffixIdx+len("})(") : len(script)-len(");")]
	var got Config
	if err := json.Unmarshal([]byte(rawJSON), &got); err != nil {
		t.Fatalf("unmarshal injected config %q: %v", rawJSON, err)
	}
	if got != cfg {
		t.Fatalf("injected config = %+v, want %+v", got, cfg)
	}
}

func TestNewTitleBarZoomConversionAndFallback(t *testing.T) {
	tb := platform.TitleBar{Height: 40, Left: 80, Right: 120}

	gotNormal := NewTitleBar(tb, 2.0)
	wantNormal := TitleBar{Height: 20, Left: 40, Right: 60}
	if gotNormal != wantNormal {
		t.Fatalf("NewTitleBar(zoom=2) = %+v, want %+v", gotNormal, wantNormal)
	}

	for _, badZoom := range []float64{0, -1, -0.5} {
		gotFallback := NewTitleBar(tb, badZoom)
		wantFallback := TitleBar{Height: 40, Left: 80, Right: 120}
		if gotFallback != wantFallback {
			t.Fatalf("NewTitleBar(zoom=%v) = %+v, want %+v", badZoom, gotFallback, wantFallback)
		}
	}
}

func TestTitleBarScriptEventFormat(t *testing.T) {
	tb := platform.TitleBar{Height: 36, Left: 72, Right: 18}
	script := TitleBarScript(tb, 1.5)
	const prefix = `window.__mygo&&window.__mygo.receive(`
	const suffix = `);`
	if !strings.HasPrefix(script, prefix) || !strings.HasSuffix(script, suffix) {
		t.Fatalf("TitleBarScript wrapper mismatch: %q", script)
	}
	var env struct {
		Type string   `json:"t"`
		Name string   `json:"n"`
		Pay  TitleBar `json:"p"`
	}
	payload := script[len(prefix) : len(script)-len(suffix)]
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		t.Fatalf("unmarshal TitleBarScript payload %q: %v", payload, err)
	}
	want := TitleBar{Height: 24, Left: 48, Right: 12}
	if env.Type != "event" || env.Name != TitleBarEvent || env.Pay != want {
		t.Fatalf("TitleBarScript envelope = %+v, want event/%s/%+v", env, TitleBarEvent, want)
	}
}
