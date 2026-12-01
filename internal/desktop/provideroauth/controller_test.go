package provideroauth

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type controlledStart struct {
	started chan struct{}
	finish  chan struct{}
	emit    func(Event)
}

type fakeHost struct {
	mu          sync.Mutex
	flows       []Flow
	records     map[Key]Record
	listErr     error
	describeErr error
	deleteErr   error
	startErr    error
	starts      chan controlledStart
	cancels     chan Key
	responds    chan string
	deletes     chan Key
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		records:  map[Key]Record{},
		starts:   make(chan controlledStart, 8),
		cancels:  make(chan Key, 8),
		responds: make(chan string, 8),
		deletes:  make(chan Key, 8),
	}
}

func (h *fakeHost) List(context.Context) ([]Flow, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Flow(nil), h.flows...), h.listErr
}
func (h *fakeHost) Start(ctx context.Context, key Key, method string, emit func(Event)) error {
	if h.startErr != nil {
		return h.startErr
	}
	start := controlledStart{started: make(chan struct{}), finish: make(chan struct{}), emit: emit}
	close(start.started)
	h.starts <- start
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-start.finish:
		return nil
	}
}
func (h *fakeHost) Cancel(ctx context.Context, key Key) error {
	select {
	case h.cancels <- key:
	default:
	}
	return nil
}
func (h *fakeHost) RespondPrompt(ctx context.Context, promptID string, answer *string) error {
	value := "<nil>"
	if answer != nil {
		value = promptID + "=" + *answer
	}
	h.responds <- value
	return nil
}
func (h *fakeHost) DescribeRecords(ctx context.Context, keys []Key) (map[Key]Record, error) {
	if h.describeErr != nil {
		return nil, h.describeErr
	}
	out := map[Key]Record{}
	for _, key := range keys {
		out[key] = h.records[key]
	}
	return out, nil
}
func (h *fakeHost) DeleteRecord(ctx context.Context, key Key) error {
	h.deletes <- key
	return h.deleteErr
}

type fakeSession struct{ done chan struct{} }

func (s fakeSession) Done() <-chan struct{} { return s.done }

type fakeBrowser struct {
	mu       sync.Mutex
	urls     []string
	sessions []fakeSession
	err      error
}

func (b *fakeBrowser) Open(raw string) (Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return nil, b.err
	}
	b.urls = append(b.urls, raw)
	s := fakeSession{done: make(chan struct{})}
	b.sessions = append(b.sessions, s)
	return s, nil
}
func (b *fakeBrowser) count() int    { b.mu.Lock(); defer b.mu.Unlock(); return len(b.urls) }
func (b *fakeBrowser) closeAt(i int) { b.mu.Lock(); defer b.mu.Unlock(); close(b.sessions[i].done) }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if ok() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func oauthFlow(provider string) Flow {
	return Flow{Key: CredentialKey(provider), Label: provider, Methods: []Method{{ID: "oauth", Label: "OAuth sign-in"}}}
}

func attachedController(h *fakeHost, b *fakeBrowser, providers ...ProviderSpec) *Controller {
	c := NewController(b)
	c.Attach(h)
	c.SetProviders(providers)
	c.Refresh(context.Background())
	return c
}

func startControl(t *testing.T, h *fakeHost) controlledStart {
	t.Helper()
	select {
	case start := <-h.starts:
		return start
	case <-time.After(2 * time.Second):
		t.Fatal("authorization did not start")
	}
	return controlledStart{}
}

func TestStartOpensOnlyNoticeURLAndSuccessRequiresAuthorized(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{oauthFlow("openai-codex")}
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", Label: "OpenAI Codex", NativeOAuth: true})
	authorized := make(chan Key, 1)
	c.SetOnAuthorized(func(key Key) { authorized <- key })

	c.Start("openai-codex")
	start := startControl(t, h)
	url := "https://auth.openai.com/authorize"
	start.emit(Event{Kind: EventNotice, Notice: &Notice{Message: "Open browser", URL: &url}})
	waitFor(t, "browser open", func() bool { return b.count() == 1 })
	if row, _ := c.Snapshot().Provider("openai-codex"); row.Record.Configured || row.Attempt.Phase() != PhaseAwaitingBrowser {
		t.Fatalf("browser open was treated as success or wrong phase: %+v", row)
	}
	// Repeating the same URL updates the notice but does not open a second browser.
	start.emit(Event{Kind: EventNotice, Notice: &Notice{Message: "Still waiting", URL: &url}})
	waitFor(t, "repeat notice", func() bool {
		row, _ := c.Snapshot().Provider("openai-codex")
		n, ok := row.Attempt.Notice()
		return ok && n.Message == "Still waiting"
	})
	if b.count() != 1 {
		t.Fatalf("duplicate URL opened %d browsers", b.count())
	}

	start.emit(Event{Kind: EventDone, Status: StatusAuthorized})
	close(start.finish)
	waitFor(t, "authorized write-back", func() bool {
		row, _ := c.Snapshot().Provider("openai-codex")
		return row.Record.Configured && row.Attempt.Phase() == PhaseIdle
	})
	select {
	case key := <-authorized:
		if key != CredentialKey("openai-codex") {
			t.Fatalf("authorized key %q", key)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("authorized settlement observer was not notified")
	}
}

func TestCancelStopsFlowCallsHostAndIgnoresStaleEvents(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{oauthFlow("openai-codex")}
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	c.Start("openai-codex")
	start := startControl(t, h)
	url := "https://auth.openai.com/a"
	start.emit(Event{Kind: EventNotice, Notice: &Notice{URL: &url}})
	waitFor(t, "browser open", func() bool { return b.count() == 1 })

	c.Cancel("openai-codex")
	select {
	case key := <-h.cancels:
		if key != CredentialKey("openai-codex") {
			t.Fatalf("cancel key %q", key)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Host cancel was not called")
	}
	row, _ := c.Snapshot().Provider("openai-codex")
	if row.Attempt.Phase() != PhaseCancelled {
		t.Fatalf("phase = %s", row.Attempt.Phase())
	}
	stale := "https://auth.openai.com/stale"
	start.emit(Event{Kind: EventNotice, Notice: &Notice{URL: &stale}})
	start.emit(Event{Kind: EventError, Code: "LATE", Message: "late failure"})
	time.Sleep(20 * time.Millisecond)
	if b.count() != 1 {
		t.Fatal("stale notice opened another browser")
	}
	row, _ = c.Snapshot().Provider("openai-codex")
	if row.Attempt.Phase() != PhaseCancelled {
		t.Fatalf("stale terminal changed phase to %s", row.Attempt.Phase())
	}

	// A real authorized settlement is not stale: the Host is authoritative even
	// when the user asked to stop waiting.
	start.emit(Event{Kind: EventDone, Status: StatusAuthorized})
	waitFor(t, "late authorized settlement", func() bool {
		row, _ := c.Snapshot().Provider("openai-codex")
		return row.Record.Configured
	})
}

func TestBrowserCloseCancelsFlowAndHost(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{oauthFlow("openai-codex")}
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	c.Start("openai-codex")
	start := startControl(t, h)
	url := "https://auth.openai.com/a"
	start.emit(Event{Kind: EventNotice, Notice: &Notice{URL: &url}})
	waitFor(t, "browser open", func() bool { return b.count() == 1 })
	b.closeAt(0)
	select {
	case <-h.cancels:
	case <-time.After(2 * time.Second):
		t.Fatal("browser close did not cancel at the Host")
	}
	row, _ := c.Snapshot().Provider("openai-codex")
	if row.Attempt.Phase() != PhaseCancelled {
		t.Fatalf("phase = %s", row.Attempt.Phase())
	}
}

func TestUnavailableHostIsExplicitAndNeverAuthorized(t *testing.T) {
	h := newFakeHost()
	h.listErr = unavailableError("authorization/list", errors.New("missing"))
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	row, ok := c.Snapshot().Provider("openai-codex")
	if !ok || row.Attempt.Phase() != PhaseUnavailable || !c.Snapshot().Unavailable {
		t.Fatalf("unavailable Host projection wrong: %+v %+v", row, c.Snapshot())
	}
	c.Start("openai-codex")
	select {
	case <-h.starts:
		t.Fatal("unavailable Host started an authorization")
	case <-time.After(20 * time.Millisecond):
	}
	if row, _ := c.Snapshot().Provider("openai-codex"); row.Record.Configured || b.count() != 0 {
		t.Fatal("unavailable Host produced success or browser state")
	}
}

func TestPromptResponseAndSignOutHonesty(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{oauthFlow("openai")}
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai", NativeOAuth: true})
	c.Start("openai")
	start := startControl(t, h)
	start.emit(Event{Kind: EventPrompt, Prompt: &Prompt{ID: "p1", Kind: "text", Message: "Paste redirect URL"}})
	waitFor(t, "prompt", func() bool {
		row, _ := c.Snapshot().Provider("openai")
		return row.Attempt.Phase() == PhaseAwaitingPrompt
	})
	answer := "http://localhost:1455/cb?code=1"
	c.Respond("openai", "p1", &answer)
	select {
	case got := <-h.responds:
		if got != "p1="+answer {
			t.Fatalf("response %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt response was not sent")
	}
	waitFor(t, "answered prompt clears", func() bool {
		row, _ := c.Snapshot().Provider("openai")
		_, stillPrompt := row.Attempt.Prompt()
		return !stillPrompt && row.Attempt.Active()
	})
	c.Cancel("openai")
	<-h.cancels

	h.records[CredentialKey("openai")] = Record{Configured: true, Writable: true}
	c.Refresh(context.Background())
	c.SignOut("openai")
	select {
	case key := <-h.deletes:
		if key != CredentialKey("openai") {
			t.Fatalf("delete key %q", key)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("delete record was not called")
	}
	waitFor(t, "sign-out write-back", func() bool {
		row, _ := c.Snapshot().Provider("openai")
		return !row.Record.Configured && !row.SignOutBusy
	})

	h.records[CredentialKey("openai")] = Record{Configured: true, Writable: true}
	h.deleteErr = unavailableError("credentials/deleteRecord", errors.New("missing"))
	c.Refresh(context.Background())
	c.SignOut("openai")
	<-h.deletes
	waitFor(t, "failed sign-out", func() bool {
		row, _ := c.Snapshot().Provider("openai")
		return !row.SignOutBusy && row.SignOutFailure != nil
	})
	row, _ := c.Snapshot().Provider("openai")
	if !row.Record.Configured || row.SignOutFailure.Kind != ErrorUnavailable {
		t.Fatalf("unavailable sign-out changed local state or lost type: %+v", row)
	}
}

func TestUnsafeAndFailedBrowserOpenDoNotAuthorize(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{oauthFlow("openai-codex")}
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	c.Start("openai-codex")
	start := startControl(t, h)
	bad := "javascript:alert(1)"
	start.emit(Event{Kind: EventNotice, Notice: &Notice{URL: &bad}})
	time.Sleep(20 * time.Millisecond)
	if b.count() != 0 {
		t.Fatal("unsafe URL reached browser")
	}
	row, _ := c.Snapshot().Provider("openai-codex")
	if problem, ok := row.Attempt.Problem(); !ok || problem.Kind != ErrorBrowserOpen {
		t.Fatalf("unsafe URL was not a typed browser problem: %+v", row.Attempt)
	}
}

func TestEmptyAuthorizationListMeansUnavailableForNativeOAuth(t *testing.T) {
	h := newFakeHost()
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	row, ok := c.Snapshot().Provider("openai-codex")
	if !ok || !row.Offered || row.Attempt.Phase() != PhaseUnavailable || !c.Snapshot().Unavailable {
		t.Fatalf("empty authorization list was not read as an absent service: %+v %+v", row, c.Snapshot())
	}
	c.Start("openai-codex")
	select {
	case <-h.starts:
		t.Fatal("an absent authorization service started a flow")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestProviderOfferProjectionRequiresNativeOAuthOrOAuthFlow(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{
		{Key: CredentialKey("azure"), Label: "Azure", Methods: []Method{{ID: "api-key", Label: "API key"}}},
		{Key: CredentialKey("openai"), Label: "OpenAI", Methods: []Method{{ID: "oauth", Label: "ChatGPT"}}},
	}
	c := attachedController(h, &fakeBrowser{},
		ProviderSpec{ID: "azure", Label: "Azure"},
		ProviderSpec{ID: "openai", Label: "OpenAI"},
		ProviderSpec{ID: "anthropic", Label: "Anthropic", NativeOAuth: true},
	)
	snap := c.Snapshot()
	if _, ok := snap.Provider("azure"); ok {
		t.Fatal("API-key-only azure projected an OAuth control")
	}
	openai, ok := snap.Provider("openai")
	if !ok || !openai.HostFlow || openai.Method.ID != "oauth" {
		t.Fatalf("Host oauth flow was not projected: %+v", openai)
	}
	anthropic, ok := snap.Provider("anthropic")
	if !ok || !anthropic.NativeOAuth || anthropic.Attempt.Phase() != PhaseIdle {
		t.Fatalf("native OAuth provider was not projected while service was present: %+v", anthropic)
	}
}

func TestHostReportedInFlightIsCancellableWithoutLocalAttempt(t *testing.T) {
	h := newFakeHost()
	flow := oauthFlow("openai-codex")
	flow.InFlight = true
	h.flows = []Flow{flow}
	c := attachedController(h, &fakeBrowser{}, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	row, _ := c.Snapshot().Provider("openai-codex")
	if !row.InFlight || row.Attempt.Phase() != PhaseStarting {
		t.Fatalf("Host in-flight attempt was not projected active: %+v", row)
	}
	c.Cancel("openai-codex")
	select {
	case key := <-h.cancels:
		if key != CredentialKey("openai-codex") {
			t.Fatalf("cancel key %q", key)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Host-reported in-flight attempt was not cancelled")
	}
}

func TestRespondNotifiesOnChangeWhenSettlingPromptLocally(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{oauthFlow("openai-codex")}
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	c.Start("openai-codex")
	start := startControl(t, h)
	defer close(start.finish)

	start.emit(Event{Kind: EventPrompt, Prompt: &Prompt{ID: "p1", Kind: "text", Message: "Paste code"}})
	waitFor(t, "awaiting prompt", func() bool {
		row, _ := c.Snapshot().Provider("openai-codex")
		return row.Attempt.Phase() == PhaseAwaitingPrompt
	})

	notified := make(chan struct{}, 8)
	c.SetOnChange(func() {
		select {
		case notified <- struct{}{}:
		default:
		}
	})
	answer := "code-123"
	c.Respond("openai-codex", "p1", &answer)
	select {
	case got := <-h.responds:
		if got != "p1=code-123" {
			t.Fatalf("prompt answer = %q, want p1=code-123", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt response did not reach Host")
	}
	select {
	case <-notified:
	case <-time.After(2 * time.Second):
		t.Fatal("Respond did not notify SetOnChange after settling prompt locally")
	}
	row, _ := c.Snapshot().Provider("openai-codex")
	if row.Attempt.Phase() == PhaseAwaitingPrompt {
		t.Fatalf("prompt stayed active after Host accepted answer: %+v", row.Attempt)
	}
}

func TestOpenBrowserPreservesActivePromptOnSuccessAndFailure(t *testing.T) {
	h := newFakeHost()
	h.flows = []Flow{oauthFlow("openai-codex")}
	b := &fakeBrowser{}
	c := attachedController(h, b, ProviderSpec{ID: "openai-codex", NativeOAuth: true})
	c.Start("openai-codex")
	start := startControl(t, h)
	defer close(start.finish)

	authURL := "https://auth.openai.com/authorize?state=prompt"
	start.emit(Event{Kind: EventNotice, Notice: &Notice{Message: "Complete sign-in", URL: &authURL}})
	waitFor(t, "initial browser open", func() bool { return b.count() == 1 })
	start.emit(Event{Kind: EventPrompt, Prompt: &Prompt{ID: "p-keep", Kind: "text", Message: "Paste callback URL"}})
	waitFor(t, "awaiting prompt", func() bool {
		row, _ := c.Snapshot().Provider("openai-codex")
		return row.Attempt.Phase() == PhaseAwaitingPrompt
	})

	b.mu.Lock()
	b.err = errors.New("browser blocked")
	b.mu.Unlock()
	c.OpenBrowser("openai-codex")
	row, _ := c.Snapshot().Provider("openai-codex")
	prompt, hasPrompt := row.Attempt.Prompt()
	if row.Attempt.Phase() != PhaseAwaitingPrompt || !hasPrompt || prompt.ID != "p-keep" {
		t.Fatalf("failed OpenBrowser wiped active prompt: phase=%s hasPrompt=%v prompt=%+v", row.Attempt.Phase(), hasPrompt, prompt)
	}
	problem, hasProblem := row.Attempt.Problem()
	if !hasProblem || problem.Kind != ErrorBrowserOpen {
		t.Fatalf("failed OpenBrowser lost typed browser problem: hasProblem=%v problem=%+v", hasProblem, problem)
	}

	b.mu.Lock()
	b.err = nil
	b.mu.Unlock()
	c.OpenBrowser("openai-codex")
	row, _ = c.Snapshot().Provider("openai-codex")
	prompt, hasPrompt = row.Attempt.Prompt()
	if row.Attempt.Phase() != PhaseAwaitingPrompt || !hasPrompt || prompt.ID != "p-keep" {
		t.Fatalf("successful OpenBrowser wiped active prompt: phase=%s hasPrompt=%v prompt=%+v", row.Attempt.Phase(), hasPrompt, prompt)
	}
	if _, hasProblem := row.Attempt.Problem(); hasProblem {
		t.Fatalf("successful OpenBrowser did not clear previous browser problem: %+v", row.Attempt)
	}
}
