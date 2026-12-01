package settings

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/provideroauth"
	"whaleisle/internal/dsh"
)

func configureFixtureProviders(h *capabilitiesUIFixture, routes ...string) {
	providers := h.namespace["value"].(map[string]any)["providers"].(map[string]any)
	for _, route := range routes {
		providers[route] = map[string]any{}
	}
}

func oauthAccessRow(provider, label string, configured bool) provideroauth.ProviderSnapshot {
	return provideroauth.ProviderSnapshot{
		Provider:         provider,
		Key:              provideroauth.CredentialKey(provider),
		Label:            label,
		Method:           provideroauth.Method{ID: "oauth", Label: "OAuth sign-in"},
		Offered:          true,
		HostFlow:         true,
		NativeOAuth:      true,
		Record:           provideroauth.Record{Configured: configured, Writable: true},
		RecordKnown:      true,
		RecordsAvailable: true,
	}
}

func TestProviderOAuthControlsVisibilityOnModelsRows(t *testing.T) {
	capabilitiesUILocale(t)
	h := newCapabilitiesUIFixture()
	configureFixtureProviders(h, "openai", "azure", "openai-codex")
	s := h.settings(t)
	access := &ProviderOAuthAccess{Snapshot: provideroauth.Snapshot{Connected: true, Ready: true, Providers: map[string]provideroauth.ProviderSnapshot{
		"openai":       oauthAccessRow("openai", "OpenAI", false),
		"openai-codex": oauthAccessRow("openai-codex", "OpenAI Codex", false),
	}}}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() {
			modelsPane(c, Model{Store: s, Models: &ModelsAccess{ProviderOAuth: access}}, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 1000, 1000)
	if got := len(tt.FindAll("Sign in with ChatGPT")); got != 2 {
		t.Fatalf("ChatGPT row controls = %d, texts=%v", got, tt.Texts())
	}
	for _, text := range tt.Texts() {
		if text == "Sign in with azure" || text == "使用 azure 登录" {
			t.Fatalf("API-key-only azure offered OAuth: %v", tt.Texts())
		}
	}
	if tt.HasText("Connected with ChatGPT") {
		t.Fatal("unconfigured records rendered as connected")
	}
}

func TestProviderOAuthConnectedRowAndEditorActions(t *testing.T) {
	capabilitiesUILocale(t)
	h := newCapabilitiesUIFixture()
	configureFixtureProviders(h, "openai-codex")
	s := h.settings(t)
	started, signOut, manage := false, false, false
	access := &ProviderOAuthAccess{Snapshot: provideroauth.Snapshot{Connected: true, Ready: true, Providers: map[string]provideroauth.ProviderSnapshot{
		"openai-codex": oauthAccessRow("openai-codex", "OpenAI Codex", true),
	}}, OnStart: func(string) { started = true }, OnSignOut: func(string) { signOut = true }, OnManageUsage: func(string) { manage = true }}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() {
			modelsPane(c, Model{Store: s, Models: &ModelsAccess{ProviderOAuth: access}}, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 1000, 1000)
	if !tt.HasText("Connected with ChatGPT") || tt.HasText("Sign in with ChatGPT") {
		t.Fatalf("connected state wrong: %v", tt.Texts())
	}
	if err := tt.Click("Edit openai-codex"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Manage usage") || !tt.HasText("Sign out") {
		t.Fatalf("connected editor actions missing: %v", tt.Texts())
	}
	if err := tt.Click("Manage usage"); err != nil || !manage {
		t.Fatalf("manage usage click failed: %v", err)
	}
	if err := tt.Click("Sign out"); err != nil || !signOut {
		t.Fatalf("sign out click failed: %v", err)
	}
	if started {
		t.Fatal("connected provider offered a redundant start")
	}
}

type uiOAuthStart struct {
	emit    func(provideroauth.Event)
	started chan struct{}
}

type uiOAuthHost struct {
	mu       sync.Mutex
	start    chan uiOAuthStart
	cancels  chan provideroauth.Key
	responds chan string
}

func newUIOAuthHost() *uiOAuthHost {
	return &uiOAuthHost{start: make(chan uiOAuthStart, 4), cancels: make(chan provideroauth.Key, 4), responds: make(chan string, 4)}
}
func (h *uiOAuthHost) List(context.Context) ([]provideroauth.Flow, error) {
	return []provideroauth.Flow{{Key: provideroauth.CredentialKey("openai-codex"), Label: "OpenAI Codex", Methods: []provideroauth.Method{{ID: "oauth", Label: "OAuth sign-in"}}}}, nil
}
func (h *uiOAuthHost) Start(ctx context.Context, key provideroauth.Key, method string, emit func(provideroauth.Event)) error {
	start := uiOAuthStart{emit: emit, started: make(chan struct{})}
	close(start.started)
	h.start <- start
	<-ctx.Done()
	return ctx.Err()
}
func (h *uiOAuthHost) Cancel(ctx context.Context, key provideroauth.Key) error {
	h.cancels <- key
	return nil
}
func (h *uiOAuthHost) RespondPrompt(ctx context.Context, promptID string, answer *string) error {
	if answer == nil {
		h.responds <- promptID + ":nil"
	} else {
		h.responds <- promptID + ":" + *answer
	}
	return nil
}
func (h *uiOAuthHost) DescribeRecords(ctx context.Context, keys []provideroauth.Key) (map[provideroauth.Key]provideroauth.Record, error) {
	out := map[provideroauth.Key]provideroauth.Record{}
	for _, key := range keys {
		out[key] = provideroauth.Record{Writable: true}
	}
	return out, nil
}
func (h *uiOAuthHost) DeleteRecord(ctx context.Context, key provideroauth.Key) error { return nil }

func TestProviderOAuthEditorStartsCancelsAndAnswersPrompt(t *testing.T) {
	capabilitiesUILocale(t)
	h := newCapabilitiesUIFixture()
	configureFixtureProviders(h, "openai-codex")
	s := h.settings(t)
	host := newUIOAuthHost()
	controller := provideroauth.NewController(nil)
	controller.Attach(host)
	controller.SetProviders([]provideroauth.ProviderSpec{{ID: "openai-codex", Label: "OpenAI Codex", NativeOAuth: true}})
	controller.Refresh(context.Background())
	access := &ProviderOAuthAccess{
		OnStart:       controller.Start,
		OnCancel:      controller.Cancel,
		OnOpenBrowser: controller.OpenBrowser,
		OnRespond:     controller.Respond,
	}
	access.Snapshot = controller.Snapshot()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Scroll(c).Fill().Padding(20).Children(func() {
			modelsPane(c, Model{Store: s, Models: &ModelsAccess{ProviderOAuth: access}}, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 1000, 1100)
	refresh := func() {
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
			access.Snapshot = controller.Snapshot()
			tt.Frame()
			return
		}
	}
	if err := tt.Click("Sign in with ChatGPT"); err != nil {
		t.Fatal(err)
	}
	var start uiOAuthStart
	select {
	case start = <-host.start:
	case <-time.After(2 * time.Second):
		t.Fatal("row control did not start Host authorization")
	}
	refresh()
	if err := tt.Click("Edit openai-codex"); err != nil {
		t.Fatal(err)
	}
	url := "https://auth.openai.com/authorize"
	start.emit(provideroauth.Event{Kind: provideroauth.EventNotice, Notice: &provideroauth.Notice{Message: "Finish sign-in", URL: &url}})
	start.emit(provideroauth.Event{Kind: provideroauth.EventPrompt, Prompt: &provideroauth.Prompt{ID: "p1", Kind: "text", Message: "Paste redirect URL", Placeholder: "http://localhost"}})
	refresh()
	if !tt.HasText("Complete authorization in the browser page that opened") || !tt.HasText("Open in browser") || !tt.HasText("Cancel sign-in") {
		t.Fatalf("in-progress copy missing: %v", tt.Texts())
	}
	if err := tt.SetValue("Paste redirect URL", "http://localhost/callback?code=1"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Submit"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-host.responds:
		if got != "p1:http://localhost/callback?code=1" {
			t.Fatalf("prompt answer %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt answer not sent")
	}
	if err := tt.Click("Cancel sign-in"); err != nil {
		t.Fatal(err)
	}
	select {
	case key := <-host.cancels:
		if key != provideroauth.CredentialKey("openai-codex") {
			t.Fatalf("cancel key %q", key)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel intent did not reach Host")
	}
	refresh()
	if !tt.HasText("Sign-in was cancelled; no new authorization was written.") {
		t.Fatalf("cancelled copy missing: %v", tt.Texts())
	}
}

type providerOAuthUnavailableCaller struct{}

func (providerOAuthUnavailableCaller) Call(ctx context.Context, method string, args, out any) error {
	return &dsh.Error{Code: "gateway/method-unavailable", Message: "No active Remote method"}
}

func TestProviderOAuthUnavailableCopy(t *testing.T) {
	capabilitiesUILocale(t)
	host := provideroauth.NewRPCHostWithInterfaces(providerOAuthUnavailableCaller{}, nil)
	controller := provideroauth.NewController(nil)
	controller.Attach(host)
	controller.SetProviders([]provideroauth.ProviderSpec{{ID: "openai-codex", Label: "OpenAI Codex", NativeOAuth: true}})
	controller.Refresh(context.Background())
	access := &ProviderOAuthAccess{Snapshot: controller.Snapshot(), OnStart: controller.Start}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(20).Children(func() {
			providerOAuthPane(c, access, "openai-codex", false, c.Theme().TextMuted)
		})
	}, 700, 500)
	if !tt.HasText("This Host does not expose the authorization sign-in interface, so ChatGPT sign-in cannot be completed here.") {
		t.Fatalf("unavailable copy missing: %v", tt.Texts())
	}
	_ = tt.Click("Sign in with ChatGPT")
	if row, _ := controller.Snapshot().Provider("openai-codex"); row.Attempt.Phase() != provideroauth.PhaseUnavailable {
		t.Fatalf("unavailable sign-in changed phase to %s", row.Attempt.Phase())
	}
}

type failingUIOAuthHost struct {
	*uiOAuthHost
	startErr error
}

func (h *failingUIOAuthHost) Start(ctx context.Context, key provideroauth.Key, method string, emit func(provideroauth.Event)) error {
	return h.startErr
}

func TestProviderOAuthFailedStateHidesRawErrorBehindDetails(t *testing.T) {
	capabilitiesUILocale(t)
	for _, tc := range []struct {
		name string
		raw  string
		deny string
	}{
		{name: "network raw error", raw: "dial tcp 127.0.0.1:443: connection refused", deny: "dial tcp"},
		{name: "wire settlement error", raw: "authorization stream ended before the Host reported a settlement", deny: "authorization stream ended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &failingUIOAuthHost{uiOAuthHost: newUIOAuthHost(), startErr: errors.New(tc.raw)}
			controller := provideroauth.NewController(nil)
			controller.Attach(host)
			controller.SetProviders([]provideroauth.ProviderSpec{{ID: "openai-codex", Label: "OpenAI Codex", NativeOAuth: true}})
			controller.Refresh(context.Background())
			controller.Start("openai-codex")
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if row, ok := controller.Snapshot().Provider("openai-codex"); ok && row.Attempt.Phase() == provideroauth.PhaseFailed {
					break
				}
				time.Sleep(time.Millisecond)
			}
			access := &ProviderOAuthAccess{Snapshot: controller.Snapshot(), OnStart: controller.Start}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Padding(20).Children(func() {
					providerOAuthPane(c, access, "openai-codex", false, c.Theme().TextMuted)
				})
			}, 700, 500)
			for _, text := range tt.Texts() {
				if strings.Contains(text, tc.deny) {
					t.Fatalf("raw OAuth failure leaked into primary sentence: %q (all=%v)", text, tt.Texts())
				}
			}
			if err := tt.Click("Details"); err != nil {
				t.Fatalf("Details toggle missing on failed OAuth state: %v (texts=%v)", err, tt.Texts())
			}
			foundDetail := false
			for _, text := range tt.Texts() {
				if strings.Contains(text, tc.raw) {
					foundDetail = true
					break
				}
			}
			if !foundDetail {
				t.Fatalf("raw OAuth failure missing after expanding Details: %v", tt.Texts())
			}
		})
	}
}
