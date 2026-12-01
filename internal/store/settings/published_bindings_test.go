package settings

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"whaleisle/internal/dsh"
)

func testSettingsStoreWithNamespaces(namespaces []Namespace) *Store {
	s := New()
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://127.0.0.1:42123"}}
	s.Attach(client, nil)
	s.mu.Lock()
	s.describedClient = client
	s.writable = true
	s.namespaces = namespaces
	if len(namespaces) > 0 {
		s.selectedNS = namespaces[0].NS
	}
	s.viewStale = true
	s.bindingsDirty = true
	s.unlockPublish()
	return s
}

func TestStorePublishedSharesVersionUntilMutation(t *testing.T) {
	s := testSettingsStoreWithNamespaces([]Namespace{
		{NS: "general", Revision: 1, Value: json.RawMessage(`{"mode":"a"}`), Fields: []Field{{Key: "mode", Kind: FieldString}}},
	})
	v1 := s.Published()
	v2 := s.Published()
	if v1 != v2 {
		t.Fatalf("steady-state Published() returned distinct versions: %p vs %p", v1, v2)
	}
	if s.Snapshot() != v1 {
		t.Fatalf("Snapshot() did not share the same published version")
	}
	s.SetDraft("mode", "b")
	v3 := s.Published()
	if v3 == v1 || v3.Value.Drafts["mode"] != "b" {
		t.Fatalf("mutation did not publish new version: v1=%p v3=%p drafts=%v", v1, v3, v3.Value.Drafts)
	}
}

func TestNamespaceBindingViewLockFreeAndIsolated(t *testing.T) {
	s := testSettingsStoreWithNamespaces([]Namespace{
		{NS: "selected-ns", Revision: 1, Value: json.RawMessage(`{"a":"1"}`), Base: json.RawMessage(`{"a":"0"}`), Fields: []Field{{Key: "a", Kind: FieldString}}},
		{NS: "agent-loop", Revision: 2, Value: json.RawMessage(`{"maxParallelToolCalls":4}`), Base: json.RawMessage(`{"maxParallelToolCalls":2}`), Fields: []Field{{Key: "maxParallelToolCalls", Kind: FieldNumber}}},
	})
	b := s.BindNamespace("agent-loop")
	if b == nil {
		t.Fatal("BindNamespace(agent-loop) returned nil")
	}
	v0 := b.View()
	if !v0.ClientReady || !v0.Writable || v0.SelectedNS != "agent-loop" || v0.Drafts["maxParallelToolCalls"] != "4" {
		t.Fatalf("unexpected initial binding view: %+v", v0)
	}

	// Mutating returned maps/slices must not leak back into published state.
	v0.Drafts["maxParallelToolCalls"] = "corrupted"
	v0.Namespaces[0].Fields[0].Key = "corrupted"
	vCheck := b.View()
	if vCheck.Drafts["maxParallelToolCalls"] != "4" || vCheck.Namespaces[0].Fields[0].Key != "maxParallelToolCalls" {
		t.Fatalf("caller mutation leaked into published binding view: %+v", vCheck)
	}

	b.SetForm("@tab", "advanced")
	if got := b.View().Drafts["@tab"]; got != "advanced" {
		t.Fatalf("SetForm not visible in View(): got %q", got)
	}
	b.SetDraft("maxParallelToolCalls", "8")
	v1 := b.View()
	if !v1.Dirty || v1.Drafts["maxParallelToolCalls"] != "8" {
		t.Fatalf("SetDraft on non-selected namespace not reflected in View(): %+v", v1)
	}
	b.Reset("maxParallelToolCalls")
	v2 := b.View()
	if !v2.Resets["maxParallelToolCalls"] || v2.Drafts["maxParallelToolCalls"] != "2" {
		t.Fatalf("Reset not reflected in View(): %+v", v2)
	}
	b.Discard()
	v3 := b.View()
	if v3.Dirty || v3.Resets["maxParallelToolCalls"] || v3.Drafts["maxParallelToolCalls"] != "4" {
		t.Fatalf("Discard not reflected in View(): %+v", v3)
	}

	b.SetDraft("maxParallelToolCalls", "9")
	s.LeaveServedForms()
	v4 := b.View()
	if v4.Dirty || v4.Drafts["maxParallelToolCalls"] != "" {
		// Re-bind seeds drafts; prior unbound draft was cleared by LeaveServedForms.
		if v4.Dirty {
			t.Fatalf("LeaveServedForms left binding dirty: %+v", v4)
		}
	}

	// Replacing Host retires old binding.
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://127.0.0.1:42124"}}, nil)
	vRetired := b.View()
	if vRetired.ClientReady || len(vRetired.Namespaces) != 0 {
		t.Fatalf("retired binding still exposed live state: %+v", vRetired)
	}
}

func TestProviderEditorBindingViewLockFree(t *testing.T) {
	s := testSettingsStoreWithNamespaces([]Namespace{
		{NS: "llm-pi-ai", Revision: 3, Value: json.RawMessage(`{"providers":{"openai":{"baseUrl":"https://api.openai.com"}}}`), Base: json.RawMessage(`{"providers":{}}`), Fields: []Field{{Key: "providers", Kind: FieldJSON}}},
	})
	b := s.BindProviderEditor("llm-pi-ai", "openai", []string{"providers", "openai"})
	if b == nil {
		t.Fatal("BindProviderEditor returned nil")
	}
	v0 := b.View()
	if !v0.ClientReady || !v0.Writable || len(v0.Namespaces) != 1 {
		t.Fatalf("unexpected initial provider view: %+v", v0)
	}
	b.SetForm("@custom", "yes")
	if b.View().Drafts["@custom"] != "yes" {
		t.Fatalf("provider SetForm not reflected in View()")
	}
	b.SetDraft("providers", `{"openai":{"baseUrl":"https://relay.example"}}`)
	v1 := b.View()
	if !v1.Dirty || v1.Drafts["providers"] != `{"openai":{"baseUrl":"https://relay.example"}}` {
		t.Fatalf("provider SetDraft not reflected in View(): %+v", v1)
	}

	// Store-level loading flips are visible live through provider View().
	s.mu.Lock()
	s.loading = true
	s.unlockPublish()
	if !b.View().Loading {
		t.Fatal("provider View() did not observe store Loading change")
	}
	s.mu.Lock()
	s.loading = false
	s.unlockPublish()

	b.Discard()
	if b.View().Dirty {
		t.Fatal("provider Discard did not clear Dirty in View()")
	}

	s.LeaveProviderForms()
	vGone := b.View()
	if vGone.ClientReady || len(vGone.Namespaces) != 0 {
		t.Fatalf("LeaveProviderForms did not retire provider binding: %+v", vGone)
	}
}

func TestThemeBindingAndWebSearchCredentialViewLockFree(t *testing.T) {
	s := testSettingsStoreWithNamespaces([]Namespace{
		{NS: "ui-theme", Revision: 1, Value: json.RawMessage(`{"preference":"dark"}`), Fields: []Field{{Key: "preference", Kind: FieldString}}},
		{NS: "web", Revision: 1, Value: json.RawMessage(`{"searchProvider":"deepseek"}`), Fields: []Field{{Key: "searchProvider", Kind: FieldString}}},
		{NS: "web-search-deepseek", Revision: 1, Value: json.RawMessage(`{"apiKeyEnv":"KEY_A"}`), Fields: []Field{{Key: "apiKeyEnv", Kind: FieldString}}},
		{NS: "web-deepseek-api", Revision: 1, Value: json.RawMessage(`{"apiKeyEnv":"KEY_B"}`), Fields: []Field{{Key: "apiKeyEnv", Kind: FieldString}}},
	})
	tb := s.BindTheme()
	if tb == nil {
		t.Fatal("BindTheme returned nil")
	}
	tv := tb.View()
	if !tv.ClientReady || len(tv.Namespaces) != 1 || tv.Drafts["preference"] != "dark" {
		t.Fatalf("unexpected theme View(): %+v", tv)
	}

	cred := s.BindWebSearchCredential()
	if cred == nil {
		t.Fatal("BindWebSearchCredential returned nil")
	}
	if got := cred.View().Ref; got != "KEY_A" {
		t.Fatalf("initial web-search Ref = %q, want KEY_A", got)
	}
	cred.Edit("draft-secret-placeholder")
	if got := cred.View().Draft; got != "draft-secret-placeholder" {
		t.Fatalf("Edit draft = %q, want draft-secret-placeholder", got)
	}
	web := s.BindNamespace("web")
	web.SetDraft("searchProvider", "deepseek-search-api")
	if got := cred.View().Ref; got != "KEY_B" {
		t.Fatalf("switched web-search Ref = %q, want KEY_B", got)
	}

	s.Detach()
	if tb.View().ClientReady || len(tb.View().Namespaces) != 0 {
		t.Fatalf("detached theme binding still exposed live state: %+v", tb.View())
	}
	if cred.View().Ref != "" {
		t.Fatalf("detached credential still exposed ref: %+v", cred.View())
	}
}

func TestDesktopOnboardingViewAndConcurrentBindings(t *testing.T) {
	s := testSettingsStoreWithNamespaces([]Namespace{
		{NS: DesktopOnboardingNamespace, Revision: 1, Value: json.RawMessage(`{"version":1,"step":"welcome","usage":"compact"}`), Fields: []Field{{Key: "step", Kind: FieldString}}},
		{NS: "ui-chat", Revision: 1, Value: json.RawMessage(`{}`)},
		{NS: "agent-loop", Revision: 1, Value: json.RawMessage(`{"maxParallelToolCalls":4}`), Fields: []Field{{Key: "maxParallelToolCalls", Kind: FieldNumber}}},
	})
	ob := NewDesktopOnboarding(s)
	ob.Sync(OnboardingAccount{Enabled: true, Status: "credential-stored"})
	v := ob.View()
	if !v.Visible || v.Progress.Step != "welcome" {
		t.Fatalf("unexpected onboarding View(): %+v", v)
	}

	b := s.BindNamespace("agent-loop")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = s.Published()
				_ = b.View()
				_ = ob.View()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			b.SetForm("@probe", "ok")
			b.SetDraft("maxParallelToolCalls", "6")
			b.Discard()
			ob.Sync(OnboardingAccount{Enabled: true, Status: "credential-stored"})
		}
	}()
	wg.Wait()
}

func TestWebSearchCredentialEmitInvalidatesViewWhenRefreshReturnsEarly(t *testing.T) {
	for _, event := range []string{"credentials/record-updated", "credentials/reference-updated"} {
		t.Run(event, func(t *testing.T) {
			s := testSettingsStoreWithNamespaces([]Namespace{
				{NS: "web-search-deepseek", Revision: 1, Value: json.RawMessage(`{"apiKeyEnv":"KEY_A"}`), Fields: []Field{{Key: "apiKeyEnv", Kind: FieldString}}},
			})
			cred := s.BindWebSearchCredential()
			if cred == nil {
				t.Fatal("BindWebSearchCredential returned nil")
			}
			// Simulate an in-flight refresh so key.Refresh(ctx) returns early,
			// while previous Known/Error fields are still set.
			s.mu.Lock()
			cred.state.Known = true
			cred.state.Configured = true
			cred.state.Loading = true
			cred.state.Error = "stale read error"
			s.bindingsDirty = true
			s.unlockPublish()

			before := cred.View()
			if !before.Known || before.Error != "stale read error" || !before.Loading {
				t.Fatalf("unexpected pre-emit View(): %+v", before)
			}

			s.OnEmitMaybeRefresh(context.Background(), dsh.EventsEmit{Event: event})

			after := cred.View()
			if after.Known || after.Error != "" {
				t.Fatalf("emit %s did not publish cleared Known/Error to View(): %+v", event, after)
			}
		})
	}
}

func TestThemeBindingViewNeverTearsUnderConcurrentPublish(t *testing.T) {
	s := testSettingsStoreWithNamespaces([]Namespace{
		{NS: "ui-theme", Revision: 1, Value: json.RawMessage(`{"preference":"dark"}`), Fields: []Field{{Key: "preference", Kind: FieldString}}},
	})
	tb := s.BindTheme()
	if tb == nil {
		t.Fatal("BindTheme returned nil")
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				v := tb.View()
				// Invariant maintained by the writer: whenever Saving is true,
				// Err is empty and draft is "light"; whenever Saving is false
				// with Err != "", draft is "dark".
				if v.Saving && (v.Err != "" || v.Drafts["preference"] != "light") {
					t.Errorf("torn ThemeBinding.View() while Saving: %+v", v)
					return
				}
				if !v.Saving && v.Err != "" && v.Drafts["preference"] != "dark" {
					t.Errorf("torn ThemeBinding.View() while Error: %+v", v)
					return
				}
			}
		}()
	}

	for i := 0; i < 200; i++ {
		s.mu.Lock()
		if i%2 == 0 {
			tb.inFlight = true
			tb.writeError = ""
			s.drafts["ui-theme"]["preference"] = "light"
		} else {
			tb.inFlight = false
			tb.writeError = "write refused"
			s.drafts["ui-theme"]["preference"] = "dark"
		}
		s.bindingsDirty = true
		s.unlockPublish()
	}
	close(stop)
	wg.Wait()
}
