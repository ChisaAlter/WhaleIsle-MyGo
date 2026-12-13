package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/cottranslation"
	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

func TestThinkingMarkdownDisclosureStreamingAndCopy(t *testing.T) {
	body := "  **reasoning**\n\n```go\nprintln(1)\n```\n\n" + strings.Repeat("tail ", 100) + "END  "
	expanded := map[string]bool{}
	tt := ui.NewTester(func(c *ui.Context) { ThinkingBlockView(c, "reasoning", body, &expanded, ThinkingStyle{Size: 12}) }, 800, 1000)
	if _, ok := tt.Find(i18n.T(i18n.KeyMarkdownCopyCode)); ok {
		t.Fatal("collapsed reasoning exposed full markdown")
	}
	// The row is a disclosure whose title is the localized "思考".
	if err := tt.Click(i18n.T(i18n.KeyChatThinking)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !expanded["reasoning"] {
		t.Fatal("thinking row did not open")
	}
	if _, ok := tt.Find(i18n.T(i18n.KeyMarkdownCopyCode)); !ok {
		t.Fatal("expanded reasoning is not shared Markdown")
	}
	if err := tt.Click(i18n.T(i18n.KeyMarkdownCopyCode)); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != "println(1)\n" {
		t.Fatalf("code clipboard %q", tt.Clipboard())
	}
	if !tt.HasText("END") {
		t.Fatal("expanded reasoning dropped its tail")
	}
	body = strings.Replace(body, "println(1)", "println(2)", 1) + " streaming update"
	tt.Frame()
	if !tt.HasText("println(2)") {
		t.Fatal("stream update stuck on previous render")
	}
	if err := tt.Click(i18n.T(i18n.KeyChatThinking)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if expanded["reasoning"] {
		t.Fatal("collapse state lost")
	}
	if _, ok := tt.Find(i18n.T(i18n.KeyMarkdownCopyCode)); ok {
		t.Fatal("collapsed code remained visible")
	}
}

func TestThinkingPreviewAdvancesOnlyOnCompletedParagraphFirstLine(t *testing.T) {
	body := "**First line**\ncontinuation\n\n**Second paragraph**"
	streaming := true
	expanded := map[string]bool{}
	tt := ui.NewTester(func(c *ui.Context) {
		ThinkingBlockView(c, "summary", body, &expanded, ThinkingStyle{Size: 12, Streaming: streaming})
	}, 700, 130)
	if _, ok := tt.Find("First line"); !ok {
		t.Fatal("incomplete trailing paragraph replaced completed preview")
	}
	if _, ok := tt.Find("Second paragraph"); ok {
		t.Fatal("partial streaming tail shown as summary")
	}
	body += "\nunfinished continuation"
	tt.Frame()
	if _, ok := tt.Find("Second paragraph"); !ok {
		t.Fatal("completed new paragraph did not advance preview")
	}
	streaming = false
	tt.Frame()
	if _, ok := tt.Find("First line"); !ok {
		t.Fatal("settled reasoning did not return to first-line summary")
	}
}

func newTestCotRPCServer(t *testing.T, handler func(method string, rpcID string, args json.RawMessage, w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			RPCID   string `json:"rpcId"`
			Method  string `json:"method"`
			Payload struct {
				Args json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		handler(env.Method, env.RPCID, env.Payload.Args, w)
	}))
}

func writeCotRPCValue(w http.ResponseWriter, rpcID string, val any) {
	raw, _ := json.Marshal(val)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "server-response",
		"rpcId": rpcID,
		"result": map[string]any{
			"ok":    true,
			"value": json.RawMessage(raw),
		},
	})
}

func waitCotUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for CoT translation state")
}

func TestThinkingBlockCotTranslationToggleCopyAndReadOnlyReuse(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	var translateCalls atomic.Int32
	srv := newTestCotRPCServer(t, func(method, rpcID string, args json.RawMessage, w http.ResponseWriter) {
		switch method {
		case "cotTranslation/limits":
			writeCotRPCValue(w, rpcID, api.CotTranslationSnapshot{
				MaxTextChars:       1000,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "google", TargetLanguage: "auto"},
				AvailableProviders: []string{"bing", "google"},
			})
		case "cotTranslation/translate":
			var p struct {
				Request api.TranslationRequest `json:"request"`
			}
			_ = json.Unmarshal(args, &p)
			translateCalls.Add(1)
			writeCotRPCValue(w, rpcID, "TRANSLATED("+p.Request.Text+")")
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	})
	defer srv.Close()

	store := cottranslation.New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitCotUntil(t, func() bool { return store.Published().Value.Available })

	body := "Inspect `fn()` first.\n\n```go\nreturn 42\n```"
	expanded := map[string]bool{"m1": true}
	tt := ui.NewTester(func(c *ui.Context) {
		cotBody := cotTranslationThinkingBody(store, "s1", "m1", body, false, 12)
		ThinkingBlockView(c, "m1", body, &expanded, ThinkingStyle{
			Body:          cotBody,
			CustomActions: cotBody != nil,
			Size:          12,
		})
	}, 800, 900)

	waitCotUntil(t, func() bool { return store.Published().Value.Blocks["s1|m1"].Complete })
	tt.Frame()

	if !tt.HasText("TRANSLATED(Inspect)") {
		t.Fatalf("translated text not rendered: %v", tt.Texts())
	}
	if !tt.HasText("return 42") {
		t.Fatal("fenced code block not preserved")
	}
	if !tt.HasText(CotTranslationLocale("privacy")) {
		t.Fatal("privacy notice missing")
	}
	// Copy while viewing translation copies translated text.
	if err := tt.Click(i18n.Pick("复制思考过程 ", "Copy reasoning ") + "m1"); err != nil {
		t.Fatal(err)
	}
	wantTranslated := "TRANSLATED(Inspect) `fn()` TRANSLATED(first.)\n\n```go\nreturn 42\n```"
	if tt.Clipboard() != wantTranslated {
		t.Fatalf("clipboard in translated view = %q, want %q", tt.Clipboard(), wantTranslated)
	}

	// Switch to original view.
	if err := tt.Click(i18n.Pick("查看原文 ", "View original ") + "m1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("TRANSLATED(Inspect)") {
		t.Fatal("original view still shows translated text")
	}
	if err := tt.Click(i18n.Pick("复制思考过程 ", "Copy reasoning ") + "m1"); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != body {
		t.Fatalf("clipboard in original view = %q, want %q", tt.Clipboard(), body)
	}

	// Switch back to translation view -> zero extra RPCs.
	beforeCalls := translateCalls.Load()
	if err := tt.Click(i18n.Pick("查看译文 ", "View translation ") + "m1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("TRANSLATED(Inspect)") {
		t.Fatal("failed to toggle back to translation")
	}
	if translateCalls.Load() != beforeCalls {
		t.Fatalf("toggling back triggered extra RPCs: before=%d after=%d", beforeCalls, translateCalls.Load())
	}

	// ReadOnlyHistoryWithPreferences reuses the same renderer and cached fragments with 0 extra RPCs.
	msgs := []session.Message{{ID: "ro-1", Role: "assistant", Kind: session.MessageKindThinking, Body: body}}
	ro := ui.NewTester(func(c *ui.Context) {
		ReadOnlyHistoryWithPreferences(c, "scope-ro", msgs, "", ToolCardStyle{}, false, settings.ChatPreferences{}, ReadOnlyResourceOptions{
			Scope:               "scope-ro",
			SessionID:           "s1",
			CotTranslationStore: store,
		})
	}, 800, 900)
	if err := ro.Click(i18n.T(i18n.KeyChatThinking)); err != nil {
		t.Fatal(err)
	}
	ro.Frame()
	if !ro.HasText("TRANSLATED(Inspect)") {
		t.Fatalf("ReadOnlyHistoryWithPreferences did not render cached translation: %v", ro.Texts())
	}
	if translateCalls.Load() != beforeCalls {
		t.Fatalf("ReadOnlyHistoryWithPreferences triggered extra RPCs: before=%d after=%d", beforeCalls, translateCalls.Load())
	}
}

func TestThinkingBlockCotTranslationUnsupportedAndFailureFallback(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	// 1. Unsupported Host (HTTP 404 on cotTranslation/limits): hide controls and no error banner.
	srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv404.Close()
	unsupportedStore := cottranslation.New()
	unsupportedStore.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv404.URL}}, nil)
	waitCotUntil(t, func() bool { return unsupportedStore.Published().Value.Probed })

	expanded := map[string]bool{"m404": true}
	tt404 := ui.NewTester(func(c *ui.Context) {
		cotBody := cotTranslationThinkingBody(unsupportedStore, "s1", "m404", "Plain thought", false, 12)
		ThinkingBlockView(c, "m404", "Plain thought", &expanded, ThinkingStyle{
			Body:          cotBody,
			CustomActions: cotBody != nil,
			Size:          12,
		})
	}, 800, 500)
	if tt404.HasText(CotTranslationLocale("original")) || tt404.HasText(CotTranslationLocale("failed")) {
		t.Fatalf("unsupported Host should hide CoT controls and error banners: %v", tt404.Texts())
	}
	if _, ok := tt404.Find(i18n.Pick("复制思考过程 ", "Copy reasoning ") + "m404"); !ok {
		t.Fatal("unsupported Host should still show standard Copy button")
	}

	// 2. Translate RPC error: show original Markdown + localized CotTranslationLocale("failed"), no raw error.
	srvFail := newTestCotRPCServer(t, func(method, rpcID string, _ json.RawMessage, w http.ResponseWriter) {
		switch method {
		case "cotTranslation/limits":
			writeCotRPCValue(w, rpcID, api.CotTranslationSnapshot{
				MaxTextChars:       1000,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "google", TargetLanguage: "en"},
				AvailableProviders: []string{"google"},
			})
		case "cotTranslation/translate":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":  "server-response",
				"rpcId": rpcID,
				"result": map[string]any{
					"ok":    false,
					"error": map[string]any{"code": "INTERNAL", "message": "raw secret backend failure"},
				},
			})
		}
	})
	defer srvFail.Close()
	failStore := cottranslation.New()
	failStore.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srvFail.URL}}, nil)
	waitCotUntil(t, func() bool { return failStore.Published().Value.Available })

	expandedFail := map[string]bool{"mfail": true}
	ttFail := ui.NewTester(func(c *ui.Context) {
		cotBody := cotTranslationThinkingBody(failStore, "s1", "mfail", "Original thought body", false, 12)
		ThinkingBlockView(c, "mfail", "Original thought body", &expandedFail, ThinkingStyle{
			Body:          cotBody,
			CustomActions: cotBody != nil,
			Size:          12,
		})
	}, 800, 500)
	waitCotUntil(t, func() bool { return failStore.Published().Value.Blocks["s1|mfail"].Failed })
	ttFail.Frame()

	if !ttFail.HasText("Original thought body") {
		t.Fatal("failed translation did not fall back to original Markdown")
	}
	if !ttFail.HasText(CotTranslationLocale("failed")) {
		t.Fatalf("failed translation did not show localized failure notice: %v", ttFail.Texts())
	}
	if ttFail.HasText("raw secret backend failure") {
		t.Fatal("raw RPC error leaked to UI")
	}
}

func TestThinkingPreviewSinglePassEdgeCases(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		maxRunes int
		want     string
	}{
		{name: "empty", body: "", maxRunes: 120, want: ""},
		{name: "unicode whitespace only", body: " \t\n\r\u00a0\u3000\u2003 ", maxRunes: 120, want: ""},
		{name: "collapses unicode whitespace", body: " \t\u00a0hello\u3000\n\tworld\u2003 ", maxRunes: 120, want: "hello world"},
		{name: "exact limit no trailing", body: "hello", maxRunes: 5, want: "hello"},
		{name: "exact limit with trailing whitespace no ellipsis", body: "hello   \t\n\u3000", maxRunes: 5, want: "hello"},
		{name: "truncates before next word", body: "hello world", maxRunes: 5, want: "hello…"},
		{name: "truncates on collapsed interior space", body: "hello world", maxRunes: 6, want: "hello …"},
		{name: "multibyte runes with unicode space", body: "你好\u3000世界测试", maxRunes: 4, want: "你好 世…"},
		{name: "multibyte exact with trailing space", body: "你好\u3000世界  ", maxRunes: 5, want: "你好 世界"},
		{name: "non-positive maxRunes returns full normalized", body: "  alpha\t\tbeta\n\ngamma  ", maxRunes: 0, want: "alpha beta gamma"},
		{name: "negative maxRunes returns full normalized", body: "  alpha\u3000beta  ", maxRunes: -5, want: "alpha beta"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := thinkingPreview(tc.body, tc.maxRunes); got != tc.want {
				t.Fatalf("thinkingPreview(%q, %d) = %q, want %q", tc.body, tc.maxRunes, got, tc.want)
			}
		})
	}

	longBody := strings.Repeat("thought ", 5000)
	got := thinkingPreview(longBody, 120)
	want := strings.Repeat("thought ", 15) + "…"
	if got != want {
		t.Fatalf("long payload thinkingPreview = %q (len=%d), want %q (len=%d)", got, len([]rune(got)), want, len([]rune(want)))
	}
}
