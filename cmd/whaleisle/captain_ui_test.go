package main

import (
	"testing"

	assistantctl "whaleisle/internal/app/assistant"
	"whaleisle/internal/config"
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
