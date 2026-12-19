package assistantctl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"time"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/bots"
	dshbotstore "whaleisle/internal/store/dshbot"

	"whaleisle/internal/harness"
)

func openNativeBackend(t *testing.T) *bots.Backend {
	t.Helper()
	service, err := bots.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SaveProfile(bots.ProfileInput{
		ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a",
	}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SaveProfile(bots.ProfileInput{
		ID: "room-1", Kind: "room", Name: "Room", SessionID: "session-room-1",
		MemberBotIDs: []string{"bot-a"}, MaxRounds: 2, MaxSpeaks: 2,
	}, 0); err != nil {
		// Rooms need two members; add a second bot first if the rule bites.
		if _, err2 := service.SaveProfile(bots.ProfileInput{
			ID: "bot-b", Kind: "bot", Name: "Beta", SessionID: "session-bot-b",
		}, 0); err2 != nil {
			t.Fatal(err2)
		}
		if _, err3 := service.SaveProfile(bots.ProfileInput{
			ID: "room-1", Kind: "room", Name: "Room", SessionID: "session-room-1",
			MemberBotIDs: []string{"bot-a", "bot-b"}, MaxRounds: 2, MaxSpeaks: 2,
		}, 0); err3 != nil {
			t.Fatal(err3)
		}
	}
	backend := bots.NewBackend(service)
	backend.MemoryHome = func() string { return t.TempDir() }
	return backend
}

func attachNative(t *testing.T, svc *Service) *bots.Backend {
	t.Helper()
	backend := openNativeBackend(t)
	svc.AttachNativeBots(backend.Service(), backend, nil)
	return backend
}

func TestDispatchBotsFromHostDerivesPrincipal(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	attachNative(t, svc)

	// catalog is the sessionless cache feed; drain/pending is the sessionless
	// drain-poll listing.
	catalog, err := svc.DispatchBotsFromHost(t.Context(), "catalog", "", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DispatchBotsFromHost(t.Context(), "drain/pending", "", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("drain/pending must be sessionless: %v", err)
	}
	raw, _ := json.Marshal(catalog)
	if !strings.Contains(string(raw), "bot-a") {
		t.Fatalf("catalog = %s", raw)
	}

	// persona requires a bot session and resolves it.
	persona, err := svc.DispatchBotsFromHost(t.Context(), "persona", "session-bot-a", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(persona)
	if !strings.Contains(string(raw), "bot-a") {
		t.Fatalf("persona = %s", raw)
	}

	// Unknown sessions, room sessions and empty sessions are refused for
	// bot-scoped actions.
	for _, sessionID := range []string{"session-user", "session-room-1", ""} {
		if _, err := svc.DispatchBotsFromHost(t.Context(), "persona", sessionID, json.RawMessage(`{}`)); err == nil {
			t.Fatalf("session %q must be refused", sessionID)
		}
	}
}

func TestDispatchBotsFromHostWithoutBackend(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	if _, err := svc.DispatchBotsFromHost(t.Context(), "catalog", "", json.RawMessage(`{}`)); err == nil {
		t.Fatal("dispatch without the native backend must fail")
	}
	svc.AttachNativeBots(nil, nil, errTestCaptain)
	if got := svc.NativeBotsError(); got == "" {
		t.Fatal("activation failure must surface")
	}
	if _, err := svc.DispatchBotsFromHost(t.Context(), "catalog", "", json.RawMessage(`{}`)); err == nil {
		t.Fatal("failed activation disables the dispatch")
	}
}

func TestBotBackendFallsBackToHTTPWithoutNative(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	// No native backend attached: the seam must be the plugin HTTP client
	// type, preserving flag-off behavior.
	backend := svc.botBackend(harness.Endpoint{})
	if backend == nil {
		t.Fatal("botBackend must never be nil: the HTTP client is the fallback")
	}
	if _, native := backend.(*bots.Backend); native {
		t.Fatal("flag-off seam must not be the native backend")
	}
}

func TestCaptainDerivesBotFromNativeCatalog(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(t.TempDir())
	attachNative(t, svc)
	// No roster attached: native derivation alone must carry the mapping.
	payload := json.RawMessage(`{"command":{"ownerBotId":"bot-a","title":"native"}}`)
	if _, err := svc.DispatchCaptainFromHost(t.Context(), "items/add", "session-bot-a", payload); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DispatchCaptainFromHost(t.Context(), "items/add", "session-user", payload); err == nil {
		t.Fatal("non-bot sessions stay refused under native derivation")
	}
}

func TestOpenNativeBotsLifecycle(t *testing.T) {
	cfgStore, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	svc := NewService(HostDeps{
		Config:  func() *config.Store { return cfgStore },
		DshHome: func() string { return home },
	})
	t.Cleanup(svc.SuspendAll)

	// Flag off: opening is a no-op, no backend attaches.
	svc.OpenNativeBots(t.TempDir())
	if svc.NativeBotsBackend() != nil {
		t.Fatal("flag-off open must not attach the native backend")
	}

	// Flag on: backend attaches, import of a missing legacy catalog is not an
	// error, memory writes are active.
	cfgStore.Update(func(c *config.Config) { c.NativeBotsEnabled = true })
	userData := t.TempDir()
	svc.OpenNativeBots(userData)
	if svc.NativeBotsBackend() == nil {
		t.Fatalf("flag-on open must attach; err = %q", svc.NativeBotsError())
	}
	if svc.NativeBotsError() != "" {
		t.Fatalf("missing legacy catalog must not be an error: %q", svc.NativeBotsError())
	}
}

func TestOpenNativeBotsImportFailureDisables(t *testing.T) {
	cfgStore, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	// A corrupt legacy catalog fails the import; the run must stay disabled.
	if err := os.WriteFile(filepath.Join(home, "dshbot-catalog.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgStore.Update(func(c *config.Config) { c.NativeBotsEnabled = true })
	svc := NewService(HostDeps{
		Config:  func() *config.Store { return cfgStore },
		DshHome: func() string { return home },
	})
	t.Cleanup(svc.SuspendAll)
	svc.OpenNativeBots(t.TempDir())
	if svc.NativeBotsBackend() != nil {
		t.Fatal("import failure must keep the native backend detached")
	}
	if svc.NativeBotsError() == "" {
		t.Fatal("import failure must surface")
	}
}

func TestSyncNativeRosterPopulatesFromNativeCatalog(t *testing.T) {
	svc := NewService(HostDeps{
		RunOnMain: func(fn func()) { fn() },
		BootEndpoint: func() (harness.Endpoint, harness.State, int) {
			return harness.Endpoint{Origin: "native.test"}, harness.Ready, 1
		},
	})
	t.Cleanup(svc.SuspendAll)
	attachNative(t, svc)

	roster, err := dshbotstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc.AttachDshbotRoster(roster)

	// AttachDshbotRoster already kicks the fill; wait for the async write.
	deadline := time.Now().Add(5 * time.Second)
	for {
		snap := roster.Published()
		if snap != nil && len(snap.Value.Rows) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("roster never filled from the native catalog: %+v", snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
	rows := roster.Published().Value.Rows
	ids := map[string]bool{}
	for _, row := range rows {
		ids[row.ID] = true
	}
	for _, want := range []string{"bot-a", "bot-b"} {
		if !ids[want] {
			t.Fatalf("roster rows missing %q: %+v", want, rows)
		}
	}
	if got := roster.Published().Value.Origin; got != "native.test" {
		t.Fatalf("origin = %q, want native.test", got)
	}

	// Without the native backend the fill is a clean no-op (plugin mode).
	svc2 := NewService(HostDeps{
		RunOnMain: func(fn func()) { fn() },
		BootEndpoint: func() (harness.Endpoint, harness.State, int) {
			return harness.Endpoint{Origin: "native.test"}, harness.Ready, 1
		},
	})
	t.Cleanup(svc2.SuspendAll)
	roster2, err := dshbotstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc2.AttachDshbotRoster(roster2)
	svc2.SyncNativeRoster()
	time.Sleep(50 * time.Millisecond)
	if rows := roster2.Published().Value.Rows; len(rows) != 0 {
		t.Fatalf("plugin-mode roster must stay untouched, got %+v", rows)
	}
}

func TestDshbotSurfaceEnabledNativeBackendSupersedesDeadFlag(t *testing.T) {
	cfgStore, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := cfgStore.Update(func(cfg *config.Config) { cfg.DshbotEnabled = false }); err != nil {
		t.Fatal(err)
	}
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	// Plugin-mode semantics preserved: no backend, flag off means disabled.
	if svc.dshbotSurfaceEnabled(cfgStore) {
		t.Fatal("expected disabled without backend and flag off")
	}
	if err := cfgStore.Update(func(cfg *config.Config) { cfg.DshbotEnabled = true }); err != nil {
		t.Fatal(err)
	}
	if !svc.dshbotSurfaceEnabled(cfgStore) {
		t.Fatal("expected enabled with flag on in plugin mode")
	}
	// Native backend presence supersedes the dead flag either way.
	attachNative(t, svc)
	if err := cfgStore.Update(func(cfg *config.Config) { cfg.DshbotEnabled = false }); err != nil {
		t.Fatal(err)
	}
	if !svc.dshbotSurfaceEnabled(cfgStore) {
		t.Fatal("expected enabled with native backend even when the dead flag is off")
	}
}
