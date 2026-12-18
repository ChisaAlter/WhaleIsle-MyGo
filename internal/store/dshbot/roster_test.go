package dshbot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"whaleisle/internal/desktop/pluginrpc"
)

func TestSetFromDescribePersists(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	res := pluginrpc.DshbotDescribeResult{
		View: pluginrpc.DshbotSettingsView{
			Revision: 3,
			Value: pluginrpc.DshbotCatalogValue{
				Items: []pluginrpc.DshbotCatalogItem{
					{ID: "b1", Kind: "bot", Name: "Alpha", SessionID: "s1", Title: "Helper"},
					{ID: "r1", Kind: "room", Name: "War Room", SessionID: "s2", MemberBotIDs: []string{"b1", "b2"}},
				},
			},
		},
	}
	s.SetFromDescribe(res, false)
	snap := s.Snapshot().Value
	if len(snap.Rows) != 2 || snap.Revision != 3 {
		t.Fatalf("snap = %+v", snap)
	}
	if snap.Rows[0].Kind != "bot" || snap.Rows[0].SessionID != "s1" {
		t.Fatalf("first row = %+v", snap.Rows[0])
	}

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap2 := s2.Snapshot().Value
	if len(snap2.Rows) != 2 {
		t.Fatalf("reload rows = %d", len(snap2.Rows))
	}
	if _, err := os.ReadFile(filepath.Join(Dir(dir), rosterFile)); err != nil {
		t.Fatal(err)
	}
}

func TestMergeActivityAndGroupRuntime(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.SetFromDescribe(pluginrpc.DshbotDescribeResult{
		View: pluginrpc.DshbotSettingsView{
			Value: pluginrpc.DshbotCatalogValue{
				Items: []pluginrpc.DshbotCatalogItem{
					{ID: "b1", Kind: "bot", Name: "Alpha", SessionID: "s1"},
					{ID: "r1", Kind: "room", Name: "Room", SessionID: "s2"},
				},
			},
		},
	}, false)
	s.MergeActivity(pluginrpc.DshbotActivityResult{
		Entries: []pluginrpc.DshbotActivityEntry{
			{BotID: "b1", Preview: "hello from bot"},
		},
	})
	s.ApplyGroupRuntime(pluginrpc.DshbotGroupRuntimeResult{
		RoomID:    "r1",
		SessionID: "s2-live",
		Members: []pluginrpc.DshbotGroupRuntimeMember{
			{BotID: "b1", Status: "idle"},
			{BotID: "b2", Status: "busy"},
		},
	})
	snap := s.Snapshot().Value
	var bot, room Row
	for _, r := range snap.Rows {
		switch r.ID {
		case "b1":
			bot = r
		case "r1":
			room = r
		}
	}
	if bot.Detail != "hello from bot" {
		t.Fatalf("bot detail = %q", bot.Detail)
	}
	if room.MemberCount != 2 || room.SessionID != "s2-live" {
		t.Fatalf("room = %+v", room)
	}
	if room.Detail != "runtime: idle,busy" {
		t.Fatalf("room detail = %q", room.Detail)
	}
}

func TestOpenPreservesCorruptRosterAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	root := Dir(dir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, rosterFile)
	const broken = "{corrupt-roster"
	if err := os.WriteFile(target, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("Open succeeded on corrupt roster.json, want error")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != broken {
		t.Fatalf("roster.json overwritten: %q", got)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	backups := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), rosterFile+".corrupt-") {
			backups++
		}
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("unexpected temp file: %s", e.Name())
		}
	}
	if backups != 1 {
		t.Fatalf("backups = %d, want 1", backups)
	}
}

func TestBotIDForSession(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.SetFromDescribe(pluginrpc.DshbotDescribeResult{View: pluginrpc.DshbotSettingsView{Revision: 1, Value: pluginrpc.DshbotCatalogValue{Items: []pluginrpc.DshbotCatalogItem{
		{ID: "bot-a", Kind: "bot", Name: "Alpha", SessionID: "session-bot-a"},
		{ID: "room-1", Kind: "room", Name: "Room", SessionID: "session-room-1", MemberBotIDs: []string{"bot-a"}},
	}}}}, false)
	if got := s.BotIDForSession("session-bot-a"); got != "bot-a" {
		t.Fatalf("bot lookup = %q", got)
	}
	if got := s.BotIDForSession("session-room-1"); got != "" {
		t.Fatalf("room sessions are not bot principals: %q", got)
	}
	for _, sid := range []string{"", "session-user", "session-bot-missing"} {
		if got := s.BotIDForSession(sid); got != "" {
			t.Fatalf("session %q resolved to %q", sid, got)
		}
	}
}
