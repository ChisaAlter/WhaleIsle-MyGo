package dshbot

import (
	"errors"
	"testing"
	"whaleisle/internal/desktop/pluginrpc"
)

func memoryFixture() pluginrpc.DshbotMemoryResult {
	return pluginrpc.DshbotMemoryResult{BotID: "b", Bot: pluginrpc.DshbotMemoryTrack{Entries: []string{"old"}, Text: "- old", Revision: "bot-v1"}, User: pluginrpc.DshbotMemoryTrack{Entries: []string{"user"}, Text: "- user", Revision: "user-v1"}, Limits: pluginrpc.DshbotMemoryLimits{Bot: 8000, User: 4000}}
}
func memoryLoaded(t *testing.T) (*MemoryControls, RoutineScope) {
	t.Helper()
	c := &MemoryControls{}
	k := RoutineScope{HostKey: "fixture-auth", BotID: "b"}
	c.Bind(k)
	ticket, _ := c.BeginLoad(k)
	if !c.FinishLoad(ticket, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s", Name: "Bot"}, memoryFixture(), true, nil) {
		t.Fatal("load")
	}
	return c, k
}
func memoryPrepared(t *testing.T, c *MemoryControls, k RoutineScope) *MemoryReview {
	t.Helper()
	c.StartEdit(k, 0)
	c.Change(k, "edited")
	c.Prepare(k)
	r := c.Snapshot(k).Value.Review
	if r == nil {
		t.Fatal("review missing", c.Snapshot(k).Value.Error)
	}
	return r
}
func TestBotMemoryCASDraftAndUnknownResult(t *testing.T) {
	c, k := memoryLoaded(t)
	oldView := c.Snapshot(k).Value.Generation
	r := memoryPrepared(t, c, k)
	if c.ViewCurrent(k, oldView) {
		t.Fatal("old rendered memory callbacks survived new draft")
	}
	ticket, cmd, ok := c.BeginSave(k, r)
	if !ok || cmd.MemoryRevision != "bot-v1" || cmd.Text != "- edited" || cmd.Track != "bot" {
		t.Fatal(cmd)
	}
	if _, _, ok := c.BeginSave(k, r); ok {
		t.Fatal("duplicate save")
	}
	c.FinishSave(ticket, pluginrpc.DshbotMemoryReceipt{}, errors.New("synthetic uncertainty"))
	s := c.Snapshot(k).Value
	if s.Loaded || s.Draft == nil || s.Draft.Input != "edited" {
		t.Fatal("unknown result lost draft or enabled retry")
	}
	load, _ := c.BeginLoad(k)
	fresh := memoryFixture()
	fresh.Bot.Text = "- edited"
	fresh.Bot.Entries = []string{"edited"}
	fresh.Bot.Revision = "bot-v2"
	c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s"}, fresh, true, nil)
	if c.Snapshot(k).Value.Draft != nil || !c.Snapshot(k).Value.Loaded || c.Snapshot(k).Value.Server.User.Revision != "user-v1" {
		t.Fatal("readback did not reconcile exact content")
	}
	if _, _, ok := c.BeginSave(k, r); ok {
		t.Fatal("old confirm replayed")
	}
}
func TestBotMemoryConflictScopeAndReadonly(t *testing.T) {
	c, k := memoryLoaded(t)
	r := memoryPrepared(t, c, k)
	load, _ := c.BeginLoad(k)
	fresh := memoryFixture()
	fresh.Bot.Revision = "external-v2"
	fresh.Bot.Text = "- other"
	fresh.Bot.Entries = []string{"other"}
	c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s"}, fresh, true, nil)
	c.Prepare(k)
	if c.Snapshot(k).Value.Review != nil || c.Snapshot(k).Value.Draft.Input != "edited" {
		t.Fatal("silently rebased conflicting draft")
	}
	c.Discard(k)
	c.SetTrack(k, "user")
	c.StartEdit(k, 0)
	if c.Snapshot(k).Value.Draft.BaseRevision != "user-v1" {
		t.Fatal("track CAS mixed")
	}
	snap := c.Snapshot(k).Value
	snap.Server.User.Entries[0] = "mutated"
	snap.Draft.Entries[0] = "mutated"
	if c.state.Server.User.Entries[0] != "user" || c.state.Draft.Entries[0] != "user" {
		t.Fatal("snapshot aliases")
	}
	c.Discard(k)
	load, _ = c.BeginLoad(k)
	c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s"}, memoryFixture(), false, nil)
	c.StartEdit(k, 0)
	if c.Snapshot(k).Value.Draft != nil {
		t.Fatal("readonly edited")
	}
	c.Bind(RoutineScope{})
	c.Bind(k)
	if c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s"}, memoryFixture(), true, nil) {
		t.Fatal("closed/reopened late read applied")
	}
	if _, _, ok := c.BeginSave(k, r); ok {
		t.Fatal("foreign review")
	}
}
func TestBotMemoryDeleteAndLifecycleFence(t *testing.T) {
	var owner RoutineControls
	k := RoutineScope{HostKey: "a", BotID: "b"}
	owner.Bind(k)
	c := &owner.Memory
	load, _ := c.BeginLoad(k)
	c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s"}, memoryFixture(), true, nil)
	c.PrepareDelete(k, 0)
	r := c.Snapshot(k).Value.Review
	if r == nil || r.Command.Text != "" || r.Before != "- old" {
		t.Fatal("delete must review whole-track empty replacement")
	}
	ticket, _, ok := c.BeginSave(k, r)
	if !ok || !c.Current(ticket) {
		t.Fatal("confirmed delete")
	}
	owner.Bind(RoutineScope{})
	owner.Bind(k)
	if c.Current(ticket) || c.Snapshot(k).Value.Draft != nil {
		t.Fatal("parent lifecycle retained memory")
	}
}

func TestBotMemorySuccessfulReceiptAndStaleReview(t *testing.T) {
	c, k := memoryLoaded(t)
	old := memoryPrepared(t, c, k)
	c.Change(k, "final")
	c.Prepare(k)
	fresh := c.Snapshot(k).Value.Review
	if _, _, ok := c.BeginSave(k, old); ok {
		t.Fatal("old confirm consumed replacement draft")
	}
	ticket, cmd, ok := c.BeginSave(k, fresh)
	if !ok {
		t.Fatal("fresh review rejected")
	}
	out := pluginrpc.DshbotMemoryReceipt{BotID: "b", Track: "bot", MemoryRevision: "bot-v2", DshbotMemoryTrack: pluginrpc.DshbotMemoryTrack{Text: cmd.Text, Entries: []string{"final"}, Revision: "bot-v2"}, View: pluginrpc.DshbotSettingsView{NS: "dsh-bot", Value: pluginrpc.DshbotCatalogValue{Items: []pluginrpc.DshbotCatalogItem{{ID: "b", SessionID: "s"}}}}}
	if !c.FinishSave(ticket, out, nil) {
		t.Fatal("success missing")
	}
	s := c.Snapshot(k).Value
	if !s.Loaded || s.Draft != nil || s.Server.Bot.Text != "- final" || s.Server.User.Text != "- user" || c.Current(ticket) {
		t.Fatal("receipt changed wrong track or stayed pending")
	}
	if c.FinishSave(ticket, out, nil) {
		t.Fatal("duplicate completion applied")
	}
}

func TestBotMemorySearchLocalReloadScopeAndHostResult(t *testing.T) {
	c := &MemoryControls{}
	k := RoutineScope{HostKey: "fixture-auth", BotID: "b"}
	c.Bind(k)
	load, _ := c.BeginLoad(k)
	v := memoryFixture()
	v.Bot.Entries = []string{"记得每天喝美式咖啡", "另一项 bot 事实"}
	v.Bot.Text = "- 记得每天喝美式咖啡\n- 另一项 bot 事实"
	v.User.Entries = []string{"用户喜欢喝茶"}
	v.User.Text = "- 用户喜欢喝茶"
	c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s", Name: "Bot"}, v, true, nil)

	ticket, ok := c.SetMemoryQuery(k, "咖啡")
	if !ok {
		t.Fatal("loaded memory did not offer a Host search attempt")
	}
	s := c.Snapshot(k).Value
	if s.Query != "咖啡" || s.SearchSource != pluginrpc.MemorySearchSourceLocal || len(s.Results) != 1 || s.Results[0].Text != "记得每天喝美式咖啡" {
		t.Fatalf("local search snapshot = %#v", s)
	}
	if !c.FinishMemorySearch(ticket, nil, pluginrpc.ErrMemorySearchUnavailable) {
		t.Fatal("unavailable Host result rejected")
	}
	s = c.Snapshot(k).Value
	if s.SearchSource != pluginrpc.MemorySearchSourceLocal || len(s.Results) != 1 || s.Results[0].Text != "记得每天喝美式咖啡" {
		t.Fatalf("unavailable Host replaced honest local hits: %#v", s)
	}

	ticket, ok = c.SetMemoryQuery(k, "咖啡")
	if !ok {
		t.Fatal("second Host search attempt missing")
	}
	hostHits := []pluginrpc.MemorySearchHit{{Track: "bot", Text: "Host 索引中的咖啡记忆"}}
	if !c.FinishMemorySearch(ticket, hostHits, nil) {
		t.Fatal("Host search success rejected")
	}
	s = c.Snapshot(k).Value
	if s.SearchSource != pluginrpc.MemorySearchSourceHost || len(s.Results) != 1 || s.Results[0].Text != hostHits[0].Text {
		t.Fatalf("Host success not published: %#v", s)
	}
	s.Results[0].Text = "mutated"
	if c.state.Results[0].Text != hostHits[0].Text {
		t.Fatal("search snapshot aliases store results")
	}

	stale := ticket
	load, _ = c.BeginLoad(k)
	fresh := memoryFixture()
	fresh.Bot.Entries = []string{"牛奶加燕麦"}
	fresh.Bot.Text = "- 牛奶加燕麦"
	c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s", Name: "Bot"}, fresh, true, nil)
	s = c.Snapshot(k).Value
	if s.SearchSource != pluginrpc.MemorySearchSourceLocal || len(s.Results) != 0 {
		t.Fatalf("reload kept stale Host hits: %#v", s)
	}
	if c.FinishMemorySearch(stale, hostHits, nil) {
		t.Fatal("stale Host search applied after reload")
	}

	other := RoutineScope{HostKey: "fixture-auth", BotID: "other"}
	c.Bind(other)
	s = c.Snapshot(other).Value
	if s.Query != "" || len(s.Results) != 0 || s.SearchSource != "" {
		t.Fatalf("scope switch leaked search state: %#v", s)
	}
}

func TestBotMemorySearchDoesNotInvalidateInFlightLoadOrViewGeneration(t *testing.T) {
	c := &MemoryControls{}
	k := RoutineScope{HostKey: "fixture-auth", BotID: "b"}
	c.Bind(k)
	load, ok := c.BeginLoad(k)
	if !ok {
		t.Fatal("initial load rejected")
	}
	if _, searchHost := c.SetMemoryQuery(k, "咖啡"); searchHost {
		t.Fatal("unloaded memory started a Host search")
	}
	if !c.Current(load) {
		t.Fatal("search query invalidated in-flight load ticket")
	}
	v := memoryFixture()
	v.Bot.Entries = []string{"记得每天喝美式咖啡"}
	v.Bot.Text = "- 记得每天喝美式咖啡"
	if !c.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", SessionID: "s", Name: "Bot"}, v, true, nil) {
		t.Fatal("in-flight load rejected after concurrent search query")
	}
	if s := c.Snapshot(k).Value; s.Busy || !s.Loaded || len(s.Results) != 1 || s.Results[0].Text != "记得每天喝美式咖啡" {
		t.Fatalf("post-load search state unexpected: %#v", s)
	}

	genBefore := c.Snapshot(k).Value.Generation
	searchTicket, searchHost := c.SetMemoryQuery(k, "咖啡")
	if !searchHost {
		t.Fatal("loaded memory did not issue Host search ticket")
	}
	if !c.ViewCurrent(k, genBefore) {
		t.Fatal("SetMemoryQuery invalidated ViewCurrent generation")
	}
	hostHits := []pluginrpc.MemorySearchHit{{Track: "bot", Text: "Host 索引命中"}}
	if !c.FinishMemorySearch(searchTicket, hostHits, nil) {
		t.Fatal("FinishMemorySearch rejected valid ticket")
	}
	if !c.ViewCurrent(k, genBefore) {
		t.Fatal("FinishMemorySearch invalidated ViewCurrent generation")
	}
	if c.FinishMemorySearch(searchTicket, hostHits, nil) {
		t.Fatal("duplicate FinishMemorySearch was accepted")
	}
}
