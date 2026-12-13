package cottranslation

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

type rpcEnvelope struct {
	Type    string `json:"type"`
	RPCID   string `json:"rpcId"`
	Method  string `json:"method"`
	Payload struct {
		Args json.RawMessage `json:"args"`
	} `json:"payload"`
}

func writeRPCResult(w http.ResponseWriter, rpcID string, val any) {
	raw, _ := json.Marshal(val)
	resp := map[string]any{
		"type":  "server-response",
		"rpcId": rpcID,
		"result": map[string]any{
			"ok":    true,
			"value": json.RawMessage(raw),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func writeRPCError(w http.ResponseWriter, rpcID, code, msg string) {
	resp := map[string]any{
		"type":  "server-response",
		"rpcId": rpcID,
		"result": map[string]any{
			"ok": false,
			"error": map[string]any{
				"code":    code,
				"message": msg,
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestSegmentTextPreservesFencedAndInlineCodeAndRespectsMaxChars(t *testing.T) {
	body := "First sentence with `inlineCode()` and ``double `tick` ``.\n\n```go\nfunc main() {\n\tprintln(\"keep\")\n}\n```\n\n" +
		strings.Repeat("word ", 25) + "end."

	segs := SegmentText(body, 40, false)
	var rebuilt strings.Builder
	var translatable []string
	for _, seg := range segs {
		rebuilt.WriteString(seg.Text)
		if seg.Translatable {
			if utf16Len(seg.Text) > 40 {
				t.Fatalf("translatable segment exceeded maxChars=40: len=%d text=%q", utf16Len(seg.Text), seg.Text)
			}
			if strings.Contains(seg.Text, "inlineCode()") || strings.Contains(seg.Text, "func main()") {
				t.Fatalf("code leaked into translatable segment: %q", seg.Text)
			}
			translatable = append(translatable, seg.Text)
		}
	}
	if rebuilt.String() != body {
		t.Fatalf("rebuilt text differs from original:\ngot:  %q\nwant: %q", rebuilt.String(), body)
	}
	if len(translatable) < 4 {
		t.Fatalf("expected multiple translatable chunks, got %d: %#v", len(translatable), translatable)
	}
}

func TestSegmentTextStreamingGateNeverSendsPartialLine(t *testing.T) {
	// No completed paragraph yet.
	segs := SegmentText("Partial streaming line without paragraph break", 200, true)
	for _, seg := range segs {
		if seg.Translatable {
			t.Fatalf("partial streaming line marked translatable: %q", seg.Text)
		}
	}

	// Single newline is still within the same incomplete paragraph.
	segs = SegmentText("Line one\nstill streaming line two", 200, true)
	for _, seg := range segs {
		if seg.Translatable {
			t.Fatalf("incomplete paragraph marked translatable: %q", seg.Text)
		}
	}

	// Once a blank line completes paragraph 1, only paragraph 1 is translatable.
	segs = SegmentText("Completed paragraph one.\n\nStill streaming tail", 200, true)
	var gotTranslatable []string
	for _, seg := range segs {
		if seg.Translatable {
			gotTranslatable = append(gotTranslatable, seg.Text)
		}
	}
	if len(gotTranslatable) != 1 || gotTranslatable[0] != "Completed paragraph one." {
		t.Fatalf("unexpected translatable segments while streaming: %#v", gotTranslatable)
	}

	// Blank line inside an unclosed fenced code block must not translate the code block.
	segs = SegmentText("Intro.\n\n```go\nline1\n\nline2", 200, true)
	gotTranslatable = nil
	for _, seg := range segs {
		if seg.Translatable {
			gotTranslatable = append(gotTranslatable, seg.Text)
		}
	}
	if len(gotTranslatable) != 1 || gotTranslatable[0] != "Intro." {
		t.Fatalf("unclosed fence should only translate intro, got: %#v", gotTranslatable)
	}
}

func TestStoreLimitsProbeTranslateCacheAndReexpandZeroRPC(t *testing.T) {
	var translateCalls atomic.Int32
	var mu sync.Mutex
	var capturedReqs []api.TranslationRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars: 100,
				Preferences: api.CotTranslationSnapshotPreferences{
					Provider:       "google",
					TargetLanguage: "auto",
				},
				AvailableProviders: []string{"bing", "google", "deepseek-account"},
			})
		case "cotTranslation/translate":
			var args struct {
				Request api.TranslationRequest `json:"request"`
			}
			_ = json.Unmarshal(env.Payload.Args, &args)
			translateCalls.Add(1)
			mu.Lock()
			capturedReqs = append(capturedReqs, args.Request)
			mu.Unlock()
			writeRPCResult(w, env.RPCID, "[ZH:"+args.Request.Text+"]")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool {
		v := store.Published().Value
		return v.Probed && v.Available
	})

	body := "Check `foo()` now.\n\n```go\nfmt.Println(1)\n```\n\nDone."
	req := BlockRequest{
		BlockKey:     "sess-1|msg-1",
		SessionID:    "sess-1",
		Body:         body,
		Streaming:    false,
		TargetLocale: "zh",
	}
	store.RequestBlock(req)

	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["sess-1|msg-1"]
		return b.Complete && !b.Translating
	})

	got := store.Published().Value.Blocks["sess-1|msg-1"].TranslatedText
	want := "[ZH:Check] `foo()` [ZH:now.]\n\n```go\nfmt.Println(1)\n```\n\n[ZH:Done.]"
	if got != want {
		t.Fatalf("translated text mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	firstCallCount := translateCalls.Load()
	if firstCallCount != 3 {
		t.Fatalf("expected 3 translate RPCs for 3 prose fragments, got %d", firstCallCount)
	}

	mu.Lock()
	for _, r := range capturedReqs {
		if r.TargetLanguage != "zh" {
			t.Fatalf("expected auto targetLanguage to resolve to zh, got %q", r.TargetLanguage)
		}
		if r.Provider == nil || *r.Provider != "google" {
			t.Fatalf("expected provider=google, got %v", r.Provider)
		}
		if r.SessionId == nil || *r.SessionId != "sess-1" {
			t.Fatalf("expected sessionId=sess-1, got %v", r.SessionId)
		}
	}
	mu.Unlock()

	// Re-expanding the same block (or a different block with identical text) must hit cache with 0 new RPCs.
	req2 := req
	req2.BlockKey = "sess-1|msg-1-reopen"
	store.RequestBlock(req2)
	b2 := store.Published().Value.Blocks["sess-1|msg-1-reopen"]
	if !b2.Complete || b2.TranslatedText != want {
		t.Fatalf("re-expand did not synchronously hit cache: %+v", b2)
	}
	if translateCalls.Load() != firstCallCount {
		t.Fatalf("re-expand triggered extra RPCs: before=%d after=%d", firstCallCount, translateCalls.Load())
	}
}

func TestStoreDeduplicatesConcurrentIdenticalFragments(t *testing.T) {
	var translateCalls atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{}, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "bing", TargetLanguage: "en"},
				AvailableProviders: []string{"bing"},
			})
		case "cotTranslation/translate":
			translateCalls.Add(1)
			started <- struct{}{}
			<-gate
			writeRPCResult(w, env.RPCID, "Translated shared")
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	store.RequestBlock(BlockRequest{BlockKey: "b1", Body: "Shared reasoning", TargetLocale: "en"})
	<-started
	store.RequestBlock(BlockRequest{BlockKey: "b2", Body: "Shared reasoning", TargetLocale: "en"})
	time.Sleep(30 * time.Millisecond)
	close(gate)

	waitUntil(t, 2*time.Second, func() bool {
		v := store.Published().Value
		return v.Blocks["b1"].Complete && v.Blocks["b2"].Complete
	})
	if translateCalls.Load() != 1 {
		t.Fatalf("expected concurrent identical fragment to deduplicate to 1 RPC, got %d", translateCalls.Load())
	}
}

func TestStoreStreamingNeverTriggersPartialRPCs(t *testing.T) {
	var translateCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "bing", TargetLanguage: "zh"},
				AvailableProviders: []string{"bing"},
			})
		case "cotTranslation/translate":
			translateCalls.Add(1)
			writeRPCResult(w, env.RPCID, "已翻译")
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	for _, partial := range []string{"Hel", "Hello", "Hello world", "Hello world\nnext line"} {
		store.RequestBlock(BlockRequest{BlockKey: "stream-1", Body: partial, Streaming: true, TargetLocale: "zh"})
	}
	time.Sleep(30 * time.Millisecond)
	if translateCalls.Load() != 0 {
		t.Fatalf("streaming partial lines triggered %d RPCs", translateCalls.Load())
	}
}

func TestStoreUnsupportedLimitsHidesCleanly(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "not available", status)
		}))
		store := New()
		store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
		waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Probed })
		if store.Published().Value.Available {
			srv.Close()
			t.Fatalf("status %d should mark Available=false", status)
		}
		srv.Close()
	}

	// Method not found RPC error also hides cleanly.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		writeRPCError(w, env.RPCID, "METHOD_NOT_FOUND", "method not found")
	}))
	defer srv.Close()
	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Probed })
	if store.Published().Value.Available {
		t.Fatal("METHOD_NOT_FOUND should mark Available=false")
	}
}

func TestStoreTranslateFailureSetsFailedWithoutRawErrorLeak(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "bing", TargetLanguage: "zh"},
				AvailableProviders: []string{"bing"},
			})
		case "cotTranslation/translate":
			writeRPCError(w, env.RPCID, "UPSTREAM_503", "secret internal upstream stack trace")
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	store.RequestBlock(BlockRequest{BlockKey: "fail-1", Body: "Some thought", TargetLocale: "zh"})
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["fail-1"]
		return b.Failed && !b.Translating
	})
	b := store.Published().Value.Blocks["fail-1"]
	if b.TranslatedText != "" {
		t.Fatalf("failed block should have empty TranslatedText, got %q", b.TranslatedText)
	}
}

func TestStoreHostDetachLeaseFencesStaleResponses(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "google", TargetLanguage: "zh"},
				AvailableProviders: []string{"google"},
			})
		case "cotTranslation/translate":
			started <- struct{}{}
			<-gate
			writeRPCResult(w, env.RPCID, "stale host translation")
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	store.RequestBlock(BlockRequest{BlockKey: "b-stale", Body: "Reasoning", TargetLocale: "zh"})
	<-started

	// Detach before the RPC finishes.
	store.Detach()
	close(gate)
	time.Sleep(40 * time.Millisecond)

	v := store.Published().Value
	if v.ClientReady || v.Available || len(v.Blocks) != 0 {
		t.Fatalf("stale response mutated detached store state: %+v", v)
	}
}

func TestStoreApplyPreferencesInvalidatesStaleKeys(t *testing.T) {
	var translateCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "google", TargetLanguage: "zh"},
				AvailableProviders: []string{"bing", "google"},
			})
		case "cotTranslation/translate":
			var args struct {
				Request api.TranslationRequest `json:"request"`
			}
			_ = json.Unmarshal(env.Payload.Args, &args)
			translateCalls.Add(1)
			prov := ""
			if args.Request.Provider != nil {
				prov = *args.Request.Provider
			}
			writeRPCResult(w, env.RPCID, prov+":"+args.Request.TargetLanguage+":"+args.Request.Text)
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	store.RequestBlock(BlockRequest{BlockKey: "b1", Body: "Hello", TargetLocale: "zh"})
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Blocks["b1"].Complete })
	if got := store.Published().Value.Blocks["b1"].TranslatedText; got != "google:zh:Hello" {
		t.Fatalf("got %q", got)
	}

	store.ApplyPreferences("bing", "ja")
	if len(store.Published().Value.Blocks) != 0 {
		t.Fatal("ApplyPreferences did not clear stale active block state")
	}

	store.RequestBlock(BlockRequest{BlockKey: "b1", Body: "Hello", TargetLocale: "zh"})
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Blocks["b1"].Complete })
	if got := store.Published().Value.Blocks["b1"].TranslatedText; got != "bing:ja:Hello" {
		t.Fatalf("after preference change got %q", got)
	}
	if translateCalls.Load() != 2 {
		t.Fatalf("expected 2 RPCs (before and after pref change), got %d", translateCalls.Load())
	}
}

func TestStoreSteadyStateFastPathZeroRPCAndSurvivesCacheEviction(t *testing.T) {
	var translateCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "google", TargetLanguage: "zh"},
				AvailableProviders: []string{"google"},
			})
		case "cotTranslation/translate":
			var args struct {
				Request api.TranslationRequest `json:"request"`
			}
			_ = json.Unmarshal(env.Payload.Args, &args)
			translateCalls.Add(1)
			writeRPCResult(w, env.RPCID, "[ZH:"+args.Request.Text+"]")
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	req := BlockRequest{BlockKey: "steady-1", Body: "Steady thought", Streaming: false, TargetLocale: "zh"}
	store.RequestBlock(req)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Blocks["steady-1"].Complete })
	if translateCalls.Load() != 1 {
		t.Fatalf("expected 1 initial RPC, got %d", translateCalls.Load())
	}

	// Repeated steady-state calls must emit zero RPCs and not churn published snapshots.
	pubBefore := store.Published()
	for i := 0; i < 20; i++ {
		store.RequestBlock(req)
	}
	if store.Published() != pubBefore {
		t.Fatal("steady-state RequestBlock unexpectedly republished ViewState")
	}
	if translateCalls.Load() != 1 {
		t.Fatalf("steady-state RequestBlock triggered extra RPCs: got %d", translateCalls.Load())
	}

	// Simulate cache eviction (e.g. exceeding maxCacheEntries): existing block
	// still hits steady-state fast path with zero new RPCs.
	store.mu.Lock()
	store.cache = map[cacheKey]string{}
	store.cacheOrder = nil
	store.mu.Unlock()

	store.RequestBlock(req)
	if translateCalls.Load() != 1 {
		t.Fatalf("evicted cache caused steady-state block to re-RPC: got %d", translateCalls.Load())
	}
	if got := store.Published().Value.Blocks["steady-1"].TranslatedText; got != "[ZH:Steady thought]" {
		t.Fatalf("unexpected translated text after cache eviction: %q", got)
	}

	// A new BlockKey with the same body has no blockInputs entry and must miss
	// the fast path and issue an RPC because the cache was evicted.
	reqNewKey := req
	reqNewKey.BlockKey = "steady-2"
	store.RequestBlock(reqNewKey)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Blocks["steady-2"].Complete })
	if translateCalls.Load() != 2 {
		t.Fatalf("expected new BlockKey after cache eviction to trigger RPC, got %d", translateCalls.Load())
	}

	// Pure code block (!hasTranslatable) also stays steady-state with zero RPCs.
	codeReq := BlockRequest{BlockKey: "code-only", Body: "```go\nfmt.Println(1)\n```", Streaming: false, TargetLocale: "zh"}
	store.RequestBlock(codeReq)
	pubCode := store.Published()
	if !pubCode.Value.Blocks["code-only"].Complete || pubCode.Value.Blocks["code-only"].TranslatedText != codeReq.Body {
		t.Fatalf("unexpected pure code block state: %+v", pubCode.Value.Blocks["code-only"])
	}
	for i := 0; i < 10; i++ {
		store.RequestBlock(codeReq)
	}
	if store.Published() != pubCode {
		t.Fatal("steady-state pure code block unexpectedly republished ViewState")
	}
	if translateCalls.Load() != 2 {
		t.Fatalf("pure code block triggered unexpected RPCs: got %d", translateCalls.Load())
	}
}

func TestStoreStreamingToFinalTransitionsBypassFastPath(t *testing.T) {
	var translateCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "bing", TargetLanguage: "zh"},
				AvailableProviders: []string{"bing"},
			})
		case "cotTranslation/translate":
			var args struct {
				Request api.TranslationRequest `json:"request"`
			}
			_ = json.Unmarshal(env.Payload.Args, &args)
			translateCalls.Add(1)
			writeRPCResult(w, env.RPCID, "[ZH:"+args.Request.Text+"]")
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	// Case 1: streaming with no completed paragraph yet, then Streaming flips to false with same Body.
	req1 := BlockRequest{BlockKey: "stream-single", Body: "Tail only", Streaming: true, TargetLocale: "zh"}
	store.RequestBlock(req1)
	store.RequestBlock(req1)
	if translateCalls.Load() != 0 {
		t.Fatalf("expected 0 RPCs for incomplete streaming paragraph, got %d", translateCalls.Load())
	}
	req1.Streaming = false
	store.RequestBlock(req1)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Blocks["stream-single"].Complete })
	if got := store.Published().Value.Blocks["stream-single"].TranslatedText; got != "[ZH:Tail only]" {
		t.Fatalf("expected tail to translate when streaming ends, got %q", got)
	}
	if translateCalls.Load() != 1 {
		t.Fatalf("expected 1 RPC after streaming ended, got %d", translateCalls.Load())
	}

	// Case 2: streaming with completed paragraph + tail, then Streaming flips to false with same Body.
	req2 := BlockRequest{BlockKey: "stream-multi", Body: "First para.\n\nSecond tail", Streaming: true, TargetLocale: "zh"}
	store.RequestBlock(req2)
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["stream-multi"]
		return !b.Translating && b.TranslatedText == "[ZH:First para.]\n\nSecond tail"
	})
	// Repeated streaming frame hits fast path with zero extra RPCs.
	store.RequestBlock(req2)
	if translateCalls.Load() != 2 {
		t.Fatalf("expected 2 total RPCs before finalization, got %d", translateCalls.Load())
	}
	req2.Streaming = false
	store.RequestBlock(req2)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Blocks["stream-multi"].Complete })
	if got := store.Published().Value.Blocks["stream-multi"].TranslatedText; got != "[ZH:First para.]\n\n[ZH:Second tail]" {
		t.Fatalf("expected tail to translate on streaming=false, got %q", got)
	}
	if translateCalls.Load() != 3 {
		t.Fatalf("expected 3 total RPCs after tail translation, got %d", translateCalls.Load())
	}
}

func TestStoreFailedBlockStaysSilentOnRequestBlockAndRetriesOnRetryBlock(t *testing.T) {
	var translateCalls atomic.Int32
	var shouldFail atomic.Bool
	shouldFail.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       500,
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "bing", TargetLanguage: "zh"},
				AvailableProviders: []string{"bing"},
			})
		case "cotTranslation/translate":
			var args struct {
				Request api.TranslationRequest `json:"request"`
			}
			_ = json.Unmarshal(env.Payload.Args, &args)
			translateCalls.Add(1)
			if shouldFail.Load() {
				writeRPCError(w, env.RPCID, "UPSTREAM_503", "temporary error")
				return
			}
			writeRPCResult(w, env.RPCID, "[ZH:"+args.Request.Text+"]")
		}
	}))
	defer srv.Close()

	store := New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	req := BlockRequest{BlockKey: "retry-1", Body: "Retryable thought", TargetLocale: "zh"}
	store.RequestBlock(req)
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["retry-1"]
		return b.Failed && !b.Translating
	})
	if translateCalls.Load() != 1 {
		t.Fatalf("expected 1 failed RPC, got %d", translateCalls.Load())
	}

	// Subsequent RequestBlock calls hit the steady-state fast path and stay silent.
	shouldFail.Store(false)
	pubFailed := store.Published()
	for i := 0; i < 10; i++ {
		store.RequestBlock(req)
	}
	if store.Published() != pubFailed {
		t.Fatal("failed block RequestBlock unexpectedly republished ViewState")
	}
	if translateCalls.Load() != 1 {
		t.Fatalf("failed block RequestBlock triggered unexpected retry RPCs: got %d", translateCalls.Load())
	}

	// Explicit RetryBlock bypasses the fast path and succeeds.
	store.RetryBlock(req)
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["retry-1"]
		return b.Complete && !b.Failed && !b.Translating
	})
	if got := store.Published().Value.Blocks["retry-1"].TranslatedText; got != "[ZH:Retryable thought]" {
		t.Fatalf("unexpected text after RetryBlock: %q", got)
	}
	if translateCalls.Load() != 2 {
		t.Fatalf("expected 2 total RPCs after RetryBlock, got %d", translateCalls.Load())
	}
}

func TestStoreFastPathInvalidatesOnPrefsAttachDetachLocaleAndMaxChars(t *testing.T) {
	var translateCalls atomic.Int32
	var maxTextChars atomic.Int32
	maxTextChars.Store(500)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env rpcEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		switch env.Method {
		case "cotTranslation/limits":
			writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
				MaxTextChars:       float64(maxTextChars.Load()),
				Preferences:        api.CotTranslationSnapshotPreferences{Provider: "google", TargetLanguage: "auto"},
				AvailableProviders: []string{"google", "bing"},
			})
		case "cotTranslation/translate":
			var args struct {
				Request api.TranslationRequest `json:"request"`
			}
			_ = json.Unmarshal(env.Payload.Args, &args)
			translateCalls.Add(1)
			prov := ""
			if args.Request.Provider != nil {
				prov = *args.Request.Provider
			}
			writeRPCResult(w, env.RPCID, "["+prov+":"+args.Request.TargetLanguage+":"+args.Request.Text+"]")
		}
	}))
	defer srv.Close()

	store := New()
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}
	store.Attach(client, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available })

	body := "Alpha beta gamma delta epsilon zeta."
	req := BlockRequest{BlockKey: "inv-1", Body: body, TargetLocale: "zh"}
	store.RequestBlock(req)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Blocks["inv-1"].Complete })
	if got := store.Published().Value.Blocks["inv-1"].TranslatedText; got != "[google:zh:"+body+"]" {
		t.Fatalf("initial translation mismatch: %q", got)
	}

	// 1. TargetLocale changes while preference is "auto" -> bypasses fast path.
	req.TargetLocale = "ja"
	store.RequestBlock(req)
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["inv-1"]
		return b.Complete && b.TargetLanguage == "ja"
	})
	if got := store.Published().Value.Blocks["inv-1"].TranslatedText; got != "[google:ja:"+body+"]" {
		t.Fatalf("locale change translation mismatch: %q", got)
	}

	// 2. RefreshLimits changes maxTextChars -> bypasses fast path and re-chunks.
	beforeMaxCharsCalls := translateCalls.Load()
	maxTextChars.Store(16)
	store.RefreshLimits()
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.MaxTextChars == 16 })
	store.RequestBlock(req)
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["inv-1"]
		return b.Complete && !b.Translating && b.TranslatedText != "[google:ja:"+body+"]"
	})
	if translateCalls.Load() <= beforeMaxCharsCalls+1 {
		t.Fatalf("expected smaller maxTextChars to split into multiple chunks, calls before=%d after=%d", beforeMaxCharsCalls, translateCalls.Load())
	}

	// 3. ApplyPreferences clears blockInputs and translates with new provider/language.
	store.ApplyPreferences("bing", "fr")
	if len(store.Published().Value.Blocks) != 0 {
		t.Fatal("ApplyPreferences did not clear blocks")
	}
	store.RequestBlock(req)
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["inv-1"]
		return b.Complete && b.Provider == "bing" && b.TargetLanguage == "fr"
	})

	// 4. Detach and re-Attach clears blockInputs and re-resolves cleanly.
	store.Detach()
	if store.Published().Value.Available || len(store.Published().Value.Blocks) != 0 {
		t.Fatalf("Detach did not clear state: %+v", store.Published().Value)
	}
	maxTextChars.Store(500)
	store.Attach(client, nil)
	waitUntil(t, 2*time.Second, func() bool { return store.Published().Value.Available && store.Published().Value.MaxTextChars == 500 })
	store.RequestBlock(req)
	waitUntil(t, 2*time.Second, func() bool {
		b := store.Published().Value.Blocks["inv-1"]
		return b.Complete && b.Provider == "google" && b.TargetLanguage == "ja"
	})
}

func makeThinkingBody(approxBytes int) string {
	const paragraph = "We should verify the state transition carefully, check `segmentKey()` invariants, " +
		"and ensure lock contention stays bounded while streaming long reasoning chains.\n\n" +
		"```go\nfunc verify(x int) bool {\n\treturn x > 0\n}\n```\n\n"
	repeats := approxBytes/len(paragraph) + 1
	return strings.Repeat(paragraph, repeats)
}

func BenchmarkRequestBlockSteadyState(b *testing.B) {
	for _, tc := range []struct {
		name  string
		bytes int
	}{
		{name: "4KB", bytes: 4 * 1024},
		{name: "32KB", bytes: 32 * 1024},
	} {
		b.Run(tc.name, func(b *testing.B) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var env rpcEnvelope
				_ = json.NewDecoder(r.Body).Decode(&env)
				switch env.Method {
				case "cotTranslation/limits":
					writeRPCResult(w, env.RPCID, api.CotTranslationSnapshot{
						MaxTextChars:       2000,
						Preferences:        api.CotTranslationSnapshotPreferences{Provider: "google", TargetLanguage: "zh"},
						AvailableProviders: []string{"google"},
					})
				case "cotTranslation/translate":
					var args struct {
						Request api.TranslationRequest `json:"request"`
					}
					_ = json.Unmarshal(env.Payload.Args, &args)
					writeRPCResult(w, env.RPCID, "[ZH] "+args.Request.Text)
				}
			}))
			defer srv.Close()

			store := New()
			store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
			deadline := time.Now().Add(5 * time.Second)
			for !store.Published().Value.Available {
				if time.Now().After(deadline) {
					b.Fatal("timed out waiting for store to become available")
				}
				time.Sleep(5 * time.Millisecond)
			}

			req := BlockRequest{
				BlockKey:     "sess-bench|msg-1",
				SessionID:    "sess-bench",
				Body:         makeThinkingBody(tc.bytes),
				Streaming:    false,
				TargetLocale: "zh",
			}
			store.RequestBlock(req)
			deadline = time.Now().Add(5 * time.Second)
			for !store.Published().Value.Blocks[req.BlockKey].Complete {
				if time.Now().After(deadline) {
					b.Fatal("timed out waiting for initial translation to complete")
				}
				time.Sleep(5 * time.Millisecond)
			}

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				store.RequestBlock(req)
			}
		})
	}
}
