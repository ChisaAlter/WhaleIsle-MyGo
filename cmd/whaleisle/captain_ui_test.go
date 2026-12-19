package main

import (
	"testing"

	assistantctl "whaleisle/internal/app/assistant"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/bots"
	"whaleisle/internal/desktop/captain"
	"whaleisle/internal/desktop/pluginrpc"
	dshbotstore "whaleisle/internal/store/dshbot"
)

// captainUITestState wires a mainState with dshbot enabled, a roster of two
// bots and a captain service holding one needs_you item owned by bot-a.
func captainUITestState(t *testing.T) (*mainState, *assistantctl.Service) {
	t.Helper()
	dir := t.TempDir()
	cfgStore, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfgStore.Update(func(cfg *config.Config) { cfg.DshbotEnabled = true })

	svc := assistantctl.NewService(assistantctl.HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	roster, err := dshbotstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc.AttachDshbotRoster(roster)
	roster.SetFromDescribeForHost(pluginrpc.DshbotDescribeResult{View: pluginrpc.DshbotSettingsView{Revision: 1, Value: pluginrpc.DshbotCatalogValue{Items: []pluginrpc.DshbotCatalogItem{
		{ID: "bot-a", Kind: "bot", Name: "审查鱼", SessionID: "sess-a"},
		{ID: "bot-b", Kind: "bot", Name: "文档鱼", SessionID: "sess-b"},
		{ID: "room-1", Kind: "room", Name: "大厅", SessionID: "sess-room"},
	}}}}, true, "origin-test")

	service := svc.CaptainService()
	if service == nil {
		t.Fatal("captain service not attached")
	}
	title := "需要你拍板"
	ask := &captain.Ask{Questions: []captain.AskQuestion{{Prompt: "继续吗", Options: []captain.AskOption{{Label: "继续"}, {Label: "停下"}}}}}
	cmd := captain.Command{
		Type: captain.CmdCreate, Title: &title, OwnerBotID: "bot-a", RequestID: "seed-needs-you",
		Status: ptrString(captain.StatusNeedsYou), Ask: ask,
	}
	if _, err := service.Apply(cmd, captain.BotPrincipal("bot-a")); err != nil {
		t.Fatalf("seed needs_you item: %v", err)
	}

	state := &mainState{}
	state.mu.Lock()
	state.cfgStore = cfgStore
	state.mu.Unlock()
	return state, svc
}

func ptrString(v string) *string { return &v }

func TestBuildCaptainModelSnapshot(t *testing.T) {
	state, svc := captainUITestState(t)
	m := state.buildCaptainModel(nil, svc, "", false)
	if m == nil {
		t.Fatal("expected a captain model with dshbot enabled")
	}
	if !m.Snapshot.Loaded {
		t.Fatal("snapshot not marked loaded")
	}
	if len(m.Snapshot.Bots) != 2 {
		t.Fatalf("bots = %d, want 2 (rooms excluded)", len(m.Snapshot.Bots))
	}
	if m.Snapshot.Bot == nil || m.Snapshot.Bot.ID != "bot-a" {
		t.Fatalf("selected bot = %+v", m.Snapshot.Bot)
	}
	if m.Snapshot.Bot.NeedsYou != 1 {
		t.Fatalf("needs_you count = %d, want 1", m.Snapshot.Bot.NeedsYou)
	}
	if len(m.Snapshot.Items) != 1 || m.Snapshot.Items[0].Status != captain.StatusNeedsYou {
		t.Fatalf("items = %+v", m.Snapshot.Items)
	}
	if m.Snapshot.Items[0].Ask == nil || m.Snapshot.Items[0].Ask.Prompt != "继续吗" {
		t.Fatalf("ask missing: %+v", m.Snapshot.Items[0].Ask)
	}
}

func TestBuildCaptainModelHiddenWhenDisabled(t *testing.T) {
	dir := t.TempDir()
	cfgStore, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	state := &mainState{}
	state.mu.Lock()
	state.cfgStore = cfgStore
	state.mu.Unlock()
	svc := assistantctl.NewService(assistantctl.HostDeps{})
	t.Cleanup(svc.SuspendAll)
	if m := state.buildCaptainModel(nil, svc, "", false); m != nil {
		t.Fatal("expected nil model with dshbot disabled")
	}
}

func TestBuildCaptainTeammates(t *testing.T) {
	state, svc := captainUITestState(t)
	rows := state.buildCaptainTeammates(svc)
	if len(rows) != 2 {
		t.Fatalf("teammates = %d, want 2", len(rows))
	}
	var review, docs int
	for _, row := range rows {
		if row.SessionID == "" {
			t.Fatalf("row missing session id: %+v", row)
		}
		switch row.BotID {
		case "bot-a":
			review = row.NeedsYou
		case "bot-b":
			docs = row.NeedsYou
		}
	}
	if review != 1 || docs != 0 {
		t.Fatalf("needs_you badges = %d/%d, want 1/0", review, docs)
	}
}

func TestCaptainDerivedCacheSkipsUnchangedRebuild(t *testing.T) {
	state, svc := captainUITestState(t)
	state.mu.Lock()
	state.captainBotID = "bot-a"
	state.mu.Unlock()

	first := state.buildCaptainModel(nil, svc, "", false)
	if first == nil {
		t.Fatal("expected a captain model")
	}
	state.mu.Lock()
	builds := state.captainCacheBuilds
	state.mu.Unlock()
	if builds == 0 {
		t.Fatal("expected at least one derivation build")
	}

	// A second frame with unchanged keys must reuse the cached derivation:
	// no further service.List roster walk happens.
	second := state.buildCaptainModel(nil, svc, "", false)
	if second == nil {
		t.Fatal("expected a captain model on the second frame")
	}
	state.mu.Lock()
	after := state.captainCacheBuilds
	state.mu.Unlock()
	if after != builds {
		t.Fatalf("unchanged frame rebuilt the derivation: builds %d -> %d", builds, after)
	}
	if len(second.Snapshot.Items) != 1 {
		t.Fatalf("cached items = %+v", second.Snapshot.Items)
	}

	// Teammates read the same cache without rebuilding either.
	if rows := state.buildCaptainTeammates(svc); len(rows) != 2 {
		t.Fatalf("teammates = %d, want 2", len(rows))
	}
	state.mu.Lock()
	final := state.captainCacheBuilds
	state.mu.Unlock()
	if final != builds {
		t.Fatalf("teammates read rebuilt the derivation: builds %d -> %d", builds, final)
	}

	// A service write moves the version key and forces one rebuild of each
	// half (roster counts and the bot's items).
	title := "new work"
	cmd := captain.Command{Type: captain.CmdCreate, Title: &title, OwnerBotID: "bot-a", RequestID: "cache-bump"}
	if _, err := svc.CaptainService().Apply(cmd, captain.BotPrincipal("bot-a")); err != nil {
		t.Fatal(err)
	}
	third := state.buildCaptainModel(nil, svc, "", false)
	state.mu.Lock()
	bumped := state.captainCacheBuilds
	state.mu.Unlock()
	if bumped != builds+2 {
		t.Fatalf("expected roster+items rebuild after a write, builds %d -> %d", builds, bumped)
	}
	if len(third.Snapshot.Items) != 2 {
		t.Fatalf("rebuilt items = %+v", third.Snapshot.Items)
	}
}

func TestCaptainSurfaceVisibleInNativeModeWithDeadFlagOff(t *testing.T) {
	// Real-machine regression: a migrating user has dshbotEnabled off (the
	// flag is dead and defaults false) — with native bots on, the backend owns
	// the catalog in-process and the surface must still appear.
	state, svc := captainUITestState(t)
	state.cfgStore.Update(func(cfg *config.Config) { cfg.DshbotEnabled = false })
	if rows := state.buildCaptainTeammates(svc); len(rows) != 0 {
		t.Fatalf("plugin mode with the flag off must hide teammates, got %d", len(rows))
	}

	backend := openNativeBackendForCaptainTest(t)
	svc.AttachNativeBots(backend.Service(), backend, nil)
	if rows := state.buildCaptainTeammates(svc); len(rows) != 2 {
		t.Fatalf("native backend must surface teammates regardless of the dead flag, got %d", len(rows))
	}
	if m := state.buildCaptainModel(nil, svc, "", false); m == nil {
		t.Fatal("native backend must build the captain model regardless of the dead flag")
	}
}

func openNativeBackendForCaptainTest(t *testing.T) *bots.Backend {
	t.Helper()
	service, err := bots.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return bots.NewBackend(service)
}
