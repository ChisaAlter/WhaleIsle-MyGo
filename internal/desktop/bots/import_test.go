package bots

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// catalogFixture builds a plugin-schema catalog covering every entity kind.
func catalogFixture() map[string]any {
	now := int64(1_700_000_000_000)
	return map[string]any{
		"sections": []map[string]any{
			{"id": "sec-1", "name": "Work", "createdAt": now, "updatedAt": now},
		},
		"items": []map[string]any{
			{
				"id": "bot-1", "kind": "bot", "sessionId": "sess-1", "name": "Alpha",
				"title": "Helper", "sectionId": "sec-1", "description": "first",
				"avatar":      map[string]any{"kind": "blob", "shape": "circle", "color": "blue"},
				"model":       map[string]any{"provider": "deepseek", "model": "chat", "reasoningEffort": ""},
				"workspaceId": "ws-1",
				"capabilities": map[string]any{
					"tools":  map[string]any{"mode": "selected", "names": []string{"exec"}},
					"skills": map[string]any{"mode": "all", "names": []string{}},
					"mcp":    map[string]any{"mode": "all", "names": []string{}},
				},
				"maxRounds": 3, "maxSpeaks": 10,
				"pinned": true, "hidden": false, "pinOrder": 1,
				"allowedSenderIds": []string{"bot-2"},
				"objective":        "watch things", "objectiveMaxRounds": 8,
				"memoryReview": true, "notify": true,
				"inbox": []map[string]any{
					{"fromId": "bot-2", "fromName": "Beta", "text": "hello", "timestampMs": now, "kind": "message"},
				},
				"readInitialized": true, "lastSeenSeq": 3,
				"createdAt": now, "updatedAt": now,
			},
			{
				"id": "bot-2", "kind": "bot", "sessionId": "sess-2", "name": "Beta",
				"avatar": map[string]any{"kind": "image", "dataUrl": "data:image/png;base64,aGVsbG8=", "crop": "circle"},
				"model":  map[string]any{"provider": "", "model": "", "reasoningEffort": ""},
				"capabilities": map[string]any{
					"tools":  map[string]any{"mode": "all", "names": []string{}},
					"skills": map[string]any{"mode": "all", "names": []string{}},
					"mcp":    map[string]any{"mode": "all", "names": []string{}},
				},
				"maxRounds": 3, "maxSpeaks": 10,
				"memoryReview": false, "notify": false,
				"objectiveMaxRounds": 16,
				"readInitialized":    true, "lastSeenSeq": 0,
				"createdAt": now, "updatedAt": now,
			},
			{
				"id": "room-1", "kind": "room", "sessionId": "sess-room", "name": "Gang",
				"memberBotIds": []string{"bot-1", "bot-2"},
				"avatar":       map[string]any{"kind": "blob", "shape": "soft", "color": "red"},
				"model":        map[string]any{"provider": "", "model": "", "reasoningEffort": ""},
				"capabilities": map[string]any{
					"tools":  map[string]any{"mode": "all", "names": []string{}},
					"skills": map[string]any{"mode": "all", "names": []string{}},
					"mcp":    map[string]any{"mode": "all", "names": []string{}},
				},
				"maxRounds": 2, "maxSpeaks": 4,
				"holds":          map[string]any{},
				"holdCheckpoint": map[string]any{"version": 1, "holds": map[string]any{}, "processedEventIds": []string{}, "processedThroughSeq": -1},
				"memoryReview":   true, "notify": true,
				"readInitialized": true, "lastSeenSeq": 0,
				"createdAt": now, "updatedAt": now,
			},
		},
		"routines": []map[string]any{
			{
				"id": "rt-1", "name": "morning", "botId": "bot-1", "prompt": "check mail",
				"schedule": "0 9 * * *", "timezone": "UTC", "maxRuns": 0, "intervalMinutes": 0,
				"enabled": true, "nextRunAt": now + 3600_000, "createdAt": now, "updatedAt": now,
				"contextFrom": []string{"bot-2"}, "silentAllowed": true,
				"watch":      map[string]any{"kind": "url", "value": "https://example.com", "timeoutMs": 15000},
				"runHistory": []map[string]any{},
			},
		},
		"tasks": []map[string]any{
			{
				"id": "task-1", "fromId": "bot-1", "fromName": "Alpha", "toId": "bot-2", "toName": "Beta",
				"task": "summarize", "status": "queued",
				"createdAt": now, "updatedAt": now,
				"events": []map[string]any{{"type": "created", "actorId": "bot-1", "at": now}},
			},
		},
		"audit": []map[string]any{
			{"id": "audit-1", "type": "task.created", "taskId": "task-1", "fromId": "bot-1", "toId": "bot-2", "at": now},
		},
		"avatarShapeMigration": 1,
		"triggerToken":         "tok-123",
	}
}

func writeCatalogFixture(t *testing.T, home string, fixture map[string]any) string {
	t.Helper()
	body, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "dshbot-catalog.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportFixtureCoverage(t *testing.T) {
	s := openTest(t)
	home := t.TempDir()
	source := writeCatalogFixture(t, home, catalogFixture())
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}

	report, err := s.ImportFromDshbot(home)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if report.Items != 2 || report.Rooms != 1 || report.Sections != 1 ||
		report.Routines != 1 || report.Tasks != 1 || report.Audit != 1 {
		t.Fatalf("counts = %+v", report)
	}
	if report.InboxEntries != 1 || report.Avatars != 1 || !report.TriggerToken {
		t.Fatalf("extras = %+v", report)
	}
	if len(report.Skipped) != 0 {
		t.Fatalf("skipped = %v", report.Skipped)
	}
	sum := sha256.Sum256(before)
	if report.SourceHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash = %s", report.SourceHash)
	}

	// Source untouched.
	after, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("source file must not be modified")
	}

	// Entities landed with fidelity.
	item, ok := s.Item("bot-1")
	if !ok {
		t.Fatal("bot-1 missing")
	}
	if item.Name != "Alpha" || item.Title != "Helper" || item.SectionID != "sec-1" ||
		len(item.Inbox) != 1 || item.Inbox[0].Text != "hello" ||
		item.Capabilities.Tools.Mode != "selected" || len(item.Capabilities.Tools.Names) != 1 ||
		item.Model.Provider != "deepseek" || item.ObjectiveMaxRounds != 8 ||
		!item.Pinned || item.LastSeenSeq != 3 {
		t.Fatalf("bot-1 = %+v", item)
	}
	room, ok := s.Item("room-1")
	if !ok || len(room.MemberBotIDs) != 2 || room.MaxRounds != 2 {
		t.Fatalf("room = %+v", room)
	}
	img, _ := s.Item("bot-2")
	if img.Avatar.Kind != "image" || img.Avatar.Crop != "circle" {
		t.Fatalf("image avatar = %+v", img.Avatar)
	}
	routines := s.Routines()
	if len(routines) != 1 || routines[0].Watch == nil || routines[0].Watch.Kind != "url" || routines[0].Schedule != "0 9 * * *" {
		t.Fatalf("routines = %+v", routines)
	}
	tasks := s.Tasks()
	if len(tasks) != 1 || len(tasks[0].Events) != 1 {
		t.Fatalf("tasks = %+v", tasks)
	}
	if s.CatalogMeta().TriggerToken != "tok-123" {
		t.Fatal("trigger token must import")
	}
	audit := s.Audit()
	if len(audit) != 1 || audit[0].Type != "task.created" {
		t.Fatalf("audit = %+v", audit)
	}
}

func TestImportIdempotent(t *testing.T) {
	s := openTest(t)
	home := t.TempDir()
	writeCatalogFixture(t, home, catalogFixture())
	first, err := s.ImportFromDshbot(home)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	if first.AlreadyImported {
		t.Fatal("first import must not be flagged")
	}
	versionAfterFirst := s.Version()
	second, err := s.ImportFromDshbot(home)
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if !second.AlreadyImported {
		t.Fatal("repeat import of unchanged source must be a no-op")
	}
	if s.Version() != versionAfterFirst {
		t.Fatal("no-op import must not mutate")
	}
}

func TestImportSkipsExistingAndBadRecords(t *testing.T) {
	s := openTest(t)
	home := t.TempDir()
	fixture := catalogFixture()
	writeCatalogFixture(t, home, fixture)
	if _, err := s.ImportFromDshbot(home); err != nil {
		t.Fatalf("first: %v", err)
	}
	// Mutate the source: add one new bot and one broken record.
	items := fixture["items"].([]map[string]any)
	items = append(items,
		map[string]any{
			"id": "bot-3", "kind": "bot", "sessionId": "sess-3", "name": "Gamma",
			"avatar": map[string]any{"kind": "blob", "shape": "circle", "color": "ink"},
			"model":  map[string]any{"provider": "", "model": "", "reasoningEffort": ""},
			"capabilities": map[string]any{
				"tools":  map[string]any{"mode": "all", "names": []string{}},
				"skills": map[string]any{"mode": "all", "names": []string{}},
				"mcp":    map[string]any{"mode": "all", "names": []string{}},
			},
			"objectiveMaxRounds": 16, "readInitialized": true,
		},
		map[string]any{"kind": "bot", "sessionId": "sess-x"}, // no id, no name
	)
	fixture["items"] = items
	writeCatalogFixture(t, home, fixture)
	report, err := s.ImportFromDshbot(home)
	if err != nil {
		t.Fatalf("reimport: %v", err)
	}
	if report.AlreadyImported {
		t.Fatal("changed source must re-import")
	}
	// New bot imported; existing ids skipped.
	if _, ok := s.Item("bot-3"); !ok {
		t.Fatal("bot-3 must import")
	}
	var skipExisting, skipBroken bool
	for _, reason := range report.Skipped {
		if strings.Contains(reason, "already exists") {
			skipExisting = true
		}
		if strings.Contains(reason, "missing id or name") {
			skipBroken = true
		}
	}
	if !skipExisting || !skipBroken {
		t.Fatalf("skipped = %v", report.Skipped)
	}
}

func TestImportCorruptSourceUntouched(t *testing.T) {
	s := openTest(t)
	home := t.TempDir()
	path := filepath.Join(home, "dshbot-catalog.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportFromDshbot(home); err == nil || !strings.Contains(err.Error(), "untouched") {
		t.Fatalf("corrupt err = %v", err)
	}
	body, _ := os.ReadFile(path)
	if string(body) != "{broken" {
		t.Fatal("corrupt source must remain exactly as found")
	}
	// No quarantine artifacts next to it.
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if strings.Contains(e.Name(), "rejected") {
			t.Fatal("import must never quarantine in place")
		}
	}
}

func TestImportMissingSource(t *testing.T) {
	s := openTest(t)
	if _, err := s.ImportFromDshbot(t.TempDir()); err == nil {
		t.Fatal("missing source must fail")
	}
}
