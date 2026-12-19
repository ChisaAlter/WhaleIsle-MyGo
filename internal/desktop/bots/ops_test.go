package bots

import (
	"errors"
	"strings"
	"testing"
)

func openTest(t *testing.T) *Service {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func mustCreateBot(t *testing.T, s *Service, name string) Item {
	t.Helper()
	item, err := s.SaveProfile(ProfileInput{Name: name}, 0)
	if err != nil {
		t.Fatalf("SaveProfile(%s): %v", name, err)
	}
	return item
}

func TestSaveProfileCreateDefaults(t *testing.T) {
	s := openTest(t)
	item := mustCreateBot(t, s, "Alpha")
	if item.Kind != "bot" || item.Name != "Alpha" {
		t.Fatalf("item = %+v", item)
	}
	if item.SessionID == "" || !strings.HasPrefix(item.SessionID, "session-") {
		t.Fatalf("sessionId = %q", item.SessionID)
	}
	if item.Avatar.Kind != "blob" || item.Avatar.Shape == "" || item.Avatar.Color == "" {
		t.Fatalf("avatar = %+v", item.Avatar)
	}
	if item.ObjectiveMaxRounds != ObjectiveMaxRoundsDefault {
		t.Fatalf("objectiveMaxRounds = %d", item.ObjectiveMaxRounds)
	}
	if !item.MemoryReview || !item.Notify || !item.ReadInitialized {
		t.Fatalf("defaults = %+v", item)
	}
	if item.MaxRounds != DefaultMaxRounds || item.MaxSpeaks != DefaultMaxSpeaks {
		t.Fatalf("limits = %+v", item)
	}
	if item.Revision != 1 {
		t.Fatalf("revision = %d", item.Revision)
	}
	if item.Capabilities.Tools.Mode != "all" {
		t.Fatalf("capabilities = %+v", item.Capabilities)
	}
}

func TestSaveProfileNameUniqueness(t *testing.T) {
	s := openTest(t)
	mustCreateBot(t, s, "Alpha")
	if _, err := s.SaveProfile(ProfileInput{Name: "alpha"}, 0); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("dup case-insensitive err = %v", err)
	}
	if _, err := s.SaveProfile(ProfileInput{Name: "  Alpha  "}, 0); err == nil {
		t.Fatalf("dup trimmed err = %v", err)
	}
	// Rooms share no namespace with bots: a room named like a bot is fine.
	other := mustCreateBot(t, s, "Beta")
	if _, err := s.SaveProfile(ProfileInput{Kind: "room", Name: "Alpha", MemberBotIDs: []string{other.ID}, MaxRounds: 2, MaxSpeaks: 5}, 0); err == nil {
		t.Fatal("room with one member must fail the 2-member floor")
	}
}

func TestSaveProfileRoomMembershipRules(t *testing.T) {
	s := openTest(t)
	a := mustCreateBot(t, s, "A")
	b := mustCreateBot(t, s, "B")
	room, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "Gang", MemberBotIDs: []string{a.ID, b.ID, a.ID},
		MaxRounds: 2, MaxSpeaks: 5,
	}, 0)
	if err != nil {
		t.Fatalf("room create: %v", err)
	}
	if len(room.MemberBotIDs) != 2 {
		t.Fatalf("dedupe members = %v", room.MemberBotIDs)
	}
	if room.Title != "" || room.Objective != "" {
		t.Fatalf("room must not carry title/objective: %+v", room)
	}
	if _, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "Solo", MemberBotIDs: []string{a.ID}, MaxRounds: 2, MaxSpeaks: 5,
	}, 0); err == nil || !strings.Contains(err.Error(), "2-6") {
		t.Fatalf("one member err = %v", err)
	}
	seven := []string{a.ID, b.ID}
	for i := 0; i < 5; i++ {
		seven = append(seven, mustCreateBot(t, s, strings.Repeat("x", i+1)).ID)
	}
	if _, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "Crowd", MemberBotIDs: seven, MaxRounds: 2, MaxSpeaks: 5,
	}, 0); err == nil {
		t.Fatal("7 members must fail")
	}
	if _, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "Ghost", MemberBotIDs: []string{a.ID, "missing"}, MaxRounds: 2, MaxSpeaks: 5,
	}, 0); err == nil {
		t.Fatal("unknown member must fail")
	}
	if _, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "BadLimits", MemberBotIDs: []string{a.ID, b.ID}, MaxRounds: 4, MaxSpeaks: 5,
	}, 0); err == nil || !strings.Contains(err.Error(), "Group limits") && !strings.Contains(strings.ToLower(err.Error()), "group limits") {
		t.Fatalf("maxRounds 4 err = %v", err)
	}
}

func TestSaveProfileSenderPolicy(t *testing.T) {
	s := openTest(t)
	a := mustCreateBot(t, s, "A")
	b := mustCreateBot(t, s, "B")
	if _, err := s.SaveProfile(ProfileInput{Name: "C", AllowedSenderIDs: []string{a.ID, b.ID}}, 0); err != nil {
		t.Fatalf("valid senders: %v", err)
	}
	if _, err := s.SaveProfile(ProfileInput{Name: "D", AllowedSenderIDs: []string{"missing"}}, 0); err == nil {
		t.Fatal("unknown sender must fail")
	}
	// Self-reference must fail: create with own id is impossible, so test on update.
	items := s.Items()
	var cItem Item
	for _, it := range items {
		if it.Name == "C" {
			cItem = it
		}
	}
	if _, err := s.SaveProfile(ProfileInput{
		ID: cItem.ID, Name: "C", AllowedSenderIDs: []string{cItem.ID},
	}, cItem.Revision); err == nil {
		t.Fatal("self sender must fail")
	}
}

func TestSaveProfileModelPairing(t *testing.T) {
	s := openTest(t)
	if _, err := s.SaveProfile(ProfileInput{Name: "M1", Model: Model{Provider: "p"}}, 0); err == nil {
		t.Fatal("provider without model must fail")
	}
	if _, err := s.SaveProfile(ProfileInput{Name: "M2", Model: Model{ReasoningEffort: "high"}}, 0); err == nil {
		t.Fatal("effort without model must fail")
	}
	item, err := s.SaveProfile(ProfileInput{Name: "M3", Model: Model{Provider: "p", Model: "m", ReasoningEffort: "low"}}, 0)
	if err != nil {
		t.Fatalf("valid model: %v", err)
	}
	if item.Model.ReasoningEffort != "low" {
		t.Fatalf("model = %+v", item.Model)
	}
}

func TestSaveProfileFieldLimits(t *testing.T) {
	s := openTest(t)
	if _, err := s.SaveProfile(ProfileInput{Name: strings.Repeat("n", MaxName+1)}, 0); err == nil {
		t.Fatal("name over limit must fail")
	}
	long := strings.Repeat("t", MaxBotTitle+1)
	if _, err := s.SaveProfile(ProfileInput{Name: "T", Title: &long}, 0); err == nil {
		t.Fatal("title over limit must fail")
	}
	if _, err := s.SaveProfile(ProfileInput{Name: "D", Description: strings.Repeat("d", MaxDescription+1)}, 0); err == nil {
		t.Fatal("description over limit must fail")
	}
	obj := strings.Repeat("o", MaxObjective+1)
	if _, err := s.SaveProfile(ProfileInput{Name: "O", Objective: &obj}, 0); err == nil {
		t.Fatal("objective over limit must fail")
	}
	if _, err := s.SaveProfile(ProfileInput{Name: "OR", ObjectiveMaxRounds: 201}, 0); err == nil {
		t.Fatal("objectiveMaxRounds 201 must fail")
	}
	if _, err := s.SaveProfile(ProfileInput{Name: "OR2", ObjectiveMaxRounds: 200}, 0); err != nil {
		t.Fatalf("objectiveMaxRounds 200: %v", err)
	}
}

func TestSaveProfileUpdateAndRevisionConflict(t *testing.T) {
	s := openTest(t)
	item := mustCreateBot(t, s, "Up")
	title := "New Title"
	updated, err := s.SaveProfile(ProfileInput{ID: item.ID, Name: "Up", Title: &title}, item.Revision)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Title != "New Title" || updated.Revision != item.Revision+1 {
		t.Fatalf("updated = %+v", updated)
	}
	if updated.CreatedAt != item.CreatedAt || updated.SessionID != item.SessionID {
		t.Fatalf("identity must be stable: %+v vs %+v", updated, item)
	}
	// Stale revision must conflict.
	if _, err := s.SaveProfile(ProfileInput{ID: item.ID, Name: "Up", Title: &title}, item.Revision); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale err = %v", err)
	}
	// Nil title keeps current.
	kept, err := s.SaveProfile(ProfileInput{ID: item.ID, Name: "Up"}, updated.Revision)
	if err != nil {
		t.Fatalf("keep update: %v", err)
	}
	if kept.Title != "New Title" {
		t.Fatalf("title lost: %+v", kept)
	}
}

func TestDuplicateBotNaming(t *testing.T) {
	s := openTest(t)
	src := mustCreateBot(t, s, "Base")
	dup, err := s.DuplicateBot(src.ID, "Base")
	if err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if dup.Name != "Base-2" {
		t.Fatalf("dup name = %q", dup.Name)
	}
	if dup.ID == src.ID || dup.SessionID == src.SessionID {
		t.Fatal("duplicate must get fresh identity")
	}
	dup3, err := s.DuplicateBot(src.ID, "Base")
	if err != nil {
		t.Fatalf("duplicate 2: %v", err)
	}
	if dup3.Name != "Base-3" {
		t.Fatalf("dup3 name = %q", dup3.Name)
	}
}

func TestDeletePreviewAndCascade(t *testing.T) {
	s := openTest(t)
	victim := mustCreateBot(t, s, "Victim")
	peer := mustCreateBot(t, s, "Peer")
	third := mustCreateBot(t, s, "Third")
	room, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "Room", MemberBotIDs: []string{victim.ID, peer.ID, third.ID},
		MaxRounds: 2, MaxSpeaks: 5,
	}, 0)
	if err != nil {
		t.Fatalf("room: %v", err)
	}
	// A 2-member room must be removed entirely when one member dies.
	room2, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "Pair", MemberBotIDs: []string{victim.ID, peer.ID},
		MaxRounds: 2, MaxSpeaks: 5,
	}, 0)
	if err != nil {
		t.Fatalf("room2: %v", err)
	}
	if err := s.PutRoutine(Routine{ID: "r1", BotID: victim.ID, Name: "poller"}); err != nil {
		t.Fatalf("routine: %v", err)
	}
	if err := s.PutTask(Task{ID: "t1", FromID: victim.ID, ToID: peer.ID, Task: "work", Status: "queued"}); err != nil {
		t.Fatalf("task: %v", err)
	}
	if err := s.PutTask(Task{ID: "t2", FromID: victim.ID, ToID: peer.ID, Task: "done", Status: "completed"}); err != nil {
		t.Fatalf("task2: %v", err)
	}
	// Sender reference: Peer allows Victim.
	peerItem, _ := s.Item(peer.ID)
	if _, err := s.SaveProfile(ProfileInput{ID: peer.ID, Name: "Peer", AllowedSenderIDs: []string{victim.ID}}, peerItem.Revision); err != nil {
		t.Fatalf("senders: %v", err)
	}

	preview, err := s.PreviewDelete(victim.ID)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Groups) != 2 || len(preview.Routines) != 1 || len(preview.Tasks) != 1 || len(preview.Sources) != 1 {
		t.Fatalf("preview = %+v", preview)
	}

	if err := s.DeleteBot(victim.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := s.Item(victim.ID); ok {
		t.Fatal("victim must be gone")
	}
	// room2 (2-member) must be removed; room (3-member) survives without victim.
	if _, ok := s.Item(room2.ID); ok {
		t.Fatal("pair room must be cascade-removed")
	}
	survivor, ok := s.Item(room.ID)
	if !ok {
		t.Fatal("3-member room must survive")
	}
	if len(survivor.MemberBotIDs) != 2 {
		t.Fatalf("members after scrub = %v", survivor.MemberBotIDs)
	}
	// Sender reference scrubbed.
	peerAfter, _ := s.Item(peer.ID)
	if len(peerAfter.AllowedSenderIDs) != 0 {
		t.Fatalf("senders = %v", peerAfter.AllowedSenderIDs)
	}
	// Routine gone, non-terminal task cancelled, completed untouched.
	for _, r := range s.Routines() {
		if r.BotID == victim.ID {
			t.Fatal("routine must be removed")
		}
	}
	tasks := s.Tasks()
	var t1, t2 *Task
	for i := range tasks {
		if tasks[i].ID == "t1" {
			t1 = &tasks[i]
		}
		if tasks[i].ID == "t2" {
			t2 = &tasks[i]
		}
	}
	if t1.Status != "cancelled" || t1.Error == "" {
		t.Fatalf("t1 = %+v", t1)
	}
	if len(t1.Events) == 0 || t1.Events[len(t1.Events)-1].Type != "cancelled" {
		t.Fatalf("t1 events = %+v", t1.Events)
	}
	if t2.Status != "completed" {
		t.Fatalf("t2 = %+v", t2)
	}
	// Audit ring gained the deletion row.
	audit := s.Audit()
	if len(audit) != 1 || audit[0].Type != "bot.deleted" || audit[0].ToID != victim.ID {
		t.Fatalf("audit = %+v", audit)
	}
}

func TestSectionLifecycle(t *testing.T) {
	s := openTest(t)
	sec, err := s.CreateSection("Work")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.CreateSection("work"); err == nil {
		t.Fatal("case-insensitive duplicate must fail")
	}
	sec2, err := s.CreateSection("Play")
	if err != nil {
		t.Fatalf("create2: %v", err)
	}
	if err := s.RenameSection(sec2.ID, "Games"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := s.RenameSection(sec2.ID, "WORK"); err == nil {
		t.Fatal("rename collision must fail")
	}
	// Assign + delete + restore.
	bot := mustCreateBot(t, s, "InSection")
	if err := s.AssignSection(sec.ID, []string{bot.ID}); err != nil {
		t.Fatalf("assign: %v", err)
	}
	got, _ := s.Item(bot.ID)
	if got.SectionID != sec.ID {
		t.Fatalf("sectionId = %q", got.SectionID)
	}
	snap, err := s.DeleteSection(sec.ID)
	if err != nil {
		t.Fatalf("delete section: %v", err)
	}
	if len(snap.MemberIDs) != 1 || snap.MemberIDs[0] != bot.ID {
		t.Fatalf("snapshot = %+v", snap)
	}
	got, _ = s.Item(bot.ID)
	if got.SectionID != "" {
		t.Fatal("member must be unassigned on delete")
	}
	if err := s.RestoreSection(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	got, _ = s.Item(bot.ID)
	if got.SectionID != sec.ID {
		t.Fatal("member must be reassigned on restore")
	}
	// Move reorders.
	sections := s.Sections()
	if len(sections) != 2 {
		t.Fatalf("sections = %+v", sections)
	}
	if err := s.MoveSection(sec.ID, 0); err != nil {
		t.Fatalf("move: %v", err)
	}
	after := s.Sections()
	if after[0].ID != sec.ID {
		t.Fatalf("order after move = %+v", after)
	}
}

func TestSetVisibilityAndMarkRead(t *testing.T) {
	s := openTest(t)
	a := mustCreateBot(t, s, "VA")
	b := mustCreateBot(t, s, "VB")
	if err := s.SetVisibility([]VisibilityPatch{
		{ID: a.ID, Hidden: true, Pinned: false},
		{ID: b.ID, Pinned: true, PinOrder: 3},
	}); err != nil {
		t.Fatalf("visibility: %v", err)
	}
	ga, _ := s.Item(a.ID)
	gb, _ := s.Item(b.ID)
	if !ga.Hidden || !gb.Pinned || gb.PinOrder != 3 {
		t.Fatalf("visibility state = %+v %+v", ga, gb)
	}
	if err := s.MarkRead([]ReadMark{{ID: a.ID, ThroughSeq: 5}}); err != nil {
		t.Fatalf("markread: %v", err)
	}
	ga, _ = s.Item(a.ID)
	if ga.LastSeenSeq != 5 || !ga.ReadInitialized {
		t.Fatalf("lastSeen = %+v", ga)
	}
	// Monotonic: a lower mark must not regress.
	if err := s.MarkRead([]ReadMark{{ID: a.ID, ThroughSeq: 3}}); err != nil {
		t.Fatalf("markread2: %v", err)
	}
	ga, _ = s.Item(a.ID)
	if ga.LastSeenSeq != 5 {
		t.Fatalf("regressed: %+v", ga)
	}
	if err := s.MarkRead(nil); err == nil {
		t.Fatal("empty marks must fail")
	}
}

func TestObtainTriggerToken(t *testing.T) {
	s := openTest(t)
	token, err := s.ObtainTriggerToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if token == "" {
		t.Fatal("empty token")
	}
	again, err := s.ObtainTriggerToken()
	if err != nil {
		t.Fatalf("token2: %v", err)
	}
	if again != token {
		t.Fatal("token must be stable")
	}
}

func TestPutRoutineLimits(t *testing.T) {
	s := openTest(t)
	bot := mustCreateBot(t, s, "R")
	if err := s.PutRoutine(Routine{BotID: bot.ID, Name: "ok"}); err != nil {
		t.Fatalf("routine: %v", err)
	}
	if err := s.PutRoutine(Routine{BotID: "missing", Name: "bad"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown bot err = %v", err)
	}
	if err := s.PutRoutine(Routine{BotID: bot.ID, Name: "ctx", ContextFrom: []string{"a", "b", "c", "d"}}); err == nil {
		t.Fatal("context over 3 must fail")
	}
	routines := s.Routines()
	if len(routines) != 1 || routines[0].ID == "" || routines[0].CreatedAt == 0 {
		t.Fatalf("routines = %+v", routines)
	}
	if _, err := s.DeleteRoutine(routines[0].ID); err != nil {
		t.Fatalf("delete routine: %v", err)
	}
	if len(s.Routines()) != 0 {
		t.Fatal("routine must be gone")
	}
}
