package projectctl

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"whaleisle/internal/desktop/captain"
	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/projectlegacy"
	"whaleisle/internal/ui/i18n"
)

// fakeMemoryBackend implements only the two memory endpoints the migration
// store uses; the rest of the interface is embedded nil and never called.
type fakeMemoryBackend struct {
	pluginrpc.DshbotBackend
	text     string
	revision string
	readErr  error
	replaced []pluginrpc.DshbotMemoryCommand
}

func (f *fakeMemoryBackend) DshbotMemory(ctx context.Context, botID string) (pluginrpc.DshbotMemoryResult, error) {
	if f.readErr != nil {
		return pluginrpc.DshbotMemoryResult{}, f.readErr
	}
	return pluginrpc.DshbotMemoryResult{
		Bot:    pluginrpc.DshbotMemoryTrack{Text: f.text, Revision: f.revision},
		Limits: pluginrpc.DshbotMemoryLimits{Bot: 8000},
	}, nil
}

func (f *fakeMemoryBackend) DshbotReplaceMemory(ctx context.Context, cmd pluginrpc.DshbotMemoryCommand) (pluginrpc.DshbotMemoryReceipt, error) {
	f.replaced = append(f.replaced, cmd)
	f.text = cmd.Text
	return pluginrpc.DshbotMemoryReceipt{}, nil
}

func writeLegacyCatalog(t *testing.T, home string) string {
	t.Helper()
	storages := filepath.Join(home, "storages")
	if err := os.MkdirAll(storages, 0o700); err != nil {
		t.Fatal(err)
	}
	storageRoot := filepath.Join(home, "projects", "p1")
	if err := os.MkdirAll(storageRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageRoot, "notes.md"), []byte("偏好中文回复\n用 Go 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := map[string]any{
		"version": 2, "revision": 3,
		"projects": []any{
			map[string]any{"id": "p1", "title": "网站重构", "canonicalWorkingDirectory": "C:/repo",
				"directoryIdentity": "C:/repo", "coordinatorSessionId": "sess-1", "storageRoot": storageRoot,
				"lifecycle": "ready", "createdAt": 1000, "updatedAt": 2000},
		},
		"workstreams": []any{}, "workers": []any{}, "deliveries": []any{},
		"requests": []any{
			map[string]any{"id": "r1", "projectId": "p1", "title": "重做首页", "revision": 1,
				"versions": []any{map[string]any{"revision": 1, "goal": "新首页上线", "conditions": []any{"首页渲染"}, "scope": "worker", "at": 1000}},
				"queue":    map[string]any{"state": "active"}, "createdAt": 1000, "updatedAt": 1500},
		},
	}
	envelope := map[string]any{
		"unit":   map[string]any{"name": "whale_project_local", "version": 1},
		"global": nil,
		"tables": map[string]any{"state": map[string]any{"catalog": catalog}},
	}
	raw, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storages, "whale_project_local.json"), append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return storageRoot
}

func newTestLegacyController(t *testing.T) (*LegacyController, *captain.Service, *fakeMemoryBackend, string) {
	t.Helper()
	home := t.TempDir()
	writeLegacyCatalog(t, home)
	service, err := captain.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend := &fakeMemoryBackend{revision: "rev0"}
	ctl := NewLegacyController(
		func() string { return home },
		func() *captain.Service { return service },
		func() pluginrpc.DshbotBackend { return backend },
		func() []LegacyBotTarget {
			return []LegacyBotTarget{{ID: "bot-1", Name: "小鱼", SessionID: "sess-bot-1"}}
		},
	)
	ctl.Load()
	return ctl, service, backend, home
}

func TestLegacyControllerLoadAndImport(t *testing.T) {
	ctl, service, _, _ := newTestLegacyController(t)
	if ctl.loadErr != "" {
		t.Fatalf("load error: %s", ctl.loadErr)
	}
	if len(ctl.snapshot.Catalog.Projects) != 1 || len(ctl.snapshot.Catalog.Requests) != 1 {
		t.Fatalf("snapshot = %+v", ctl.snapshot.Catalog)
	}

	ctl.ImportRequest("p1", "r1", "bot-1")
	if ctl.err != "" {
		t.Fatalf("import error: %s", ctl.err)
	}
	page := service.List(captain.ListFilter{Limit: 100})
	if len(page.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(page.Items))
	}
	item := page.Items[0]
	if item.OwnerBotID != "bot-1" {
		t.Fatalf("owner = %q", item.OwnerBotID)
	}
	if item.Status != captain.StatusWorking {
		t.Fatalf("status = %q, want working (legacy active)", item.Status)
	}
	foundLink := false
	for _, link := range item.Links {
		if link.Kind == captain.LinkLegacyProject && strings.Contains(link.Ref, "p1/r1@1") {
			foundLink = true
		}
	}
	if !foundLink {
		t.Fatalf("legacy link missing: %+v", item.Links)
	}

	// Re-import is idempotent: same revision returns the existing item.
	ctl.ImportRequest("p1", "r1", "bot-1")
	page = service.List(captain.ListFilter{Limit: 100})
	if len(page.Items) != 1 {
		t.Fatalf("re-import created a duplicate: %d items", len(page.Items))
	}

	// ResolveItem round-trips the number.
	botID, uid := ctl.ResolveItem(item.Number)
	if botID != "bot-1" || uid != item.UID {
		t.Fatalf("ResolveItem = %q %q", botID, uid)
	}

	// The plain-data view reflects the import.
	data := ctl.Data()
	if len(data.Projects) != 1 || len(data.Requests) != 1 {
		t.Fatalf("data projects/requests = %d/%d", len(data.Projects), len(data.Requests))
	}
	if got := data.Imported["p1/r1@1"]; got != item.Number {
		t.Fatalf("data imported = %d, want %d", got, item.Number)
	}
	if len(projectlegacy.ListMaterials(data.Projects[0].StorageRoot)) == 0 {
		t.Fatalf("materials missing")
	}
}

func TestLegacyControllerImportAllSkipsCancelled(t *testing.T) {
	ctl, service, _, _ := newTestLegacyController(t)
	ctl.ImportAll("p1", "bot-1")
	page := service.List(captain.ListFilter{Limit: 100})
	if len(page.Items) != 1 {
		t.Fatalf("ImportAll items = %d, want 1 (only the active request)", len(page.Items))
	}
}

func TestLegacyControllerMemoryMigration(t *testing.T) {
	ctl, _, backend, _ := newTestLegacyController(t)
	ctl.ImportMemory("p1", "bot-1")
	if ctl.err != "" {
		t.Fatalf("memory error: %s", ctl.err)
	}
	if len(backend.replaced) == 0 {
		t.Fatalf("no memory replace call")
	}
	text := backend.replaced[len(backend.replaced)-1].Text
	if !strings.Contains(text, "## 项目：网站重构") {
		t.Fatalf("project block missing in:\n%s", text)
	}
	if !strings.Contains(text, "偏好中文回复") {
		t.Fatalf("notes content missing in:\n%s", text)
	}

	// Second run reports already-present, no duplicate lines.
	ctl.ImportMemory("p1", "bot-1")
	count := strings.Count(backend.text, "偏好中文回复")
	if count != 1 {
		t.Fatalf("memory duplicated %d times", count)
	}
}

func TestLegacyAsyncActionsFireOnChange(t *testing.T) {
	waitChange := func(t *testing.T, ch chan struct{}, action func()) {
		t.Helper()
		action()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("OnChange did not fire within 5s of async completion")
		}
	}

	t.Run("request", func(t *testing.T) {
		ctl, _, _, _ := newTestLegacyController(t)
		ch := make(chan struct{}, 1)
		ctl.OnChange = func() { ch <- struct{}{} }
		waitChange(t, ch, func() { ctl.ImportRequestAsync("p1", "r1", "bot-1") })
	})
	t.Run("all", func(t *testing.T) {
		ctl, _, _, _ := newTestLegacyController(t)
		ch := make(chan struct{}, 1)
		ctl.OnChange = func() { ch <- struct{}{} }
		waitChange(t, ch, func() { ctl.ImportAllAsync("p1", "bot-1") })
	})
	t.Run("memory", func(t *testing.T) {
		ctl, _, _, _ := newTestLegacyController(t)
		ch := make(chan struct{}, 1)
		ctl.OnChange = func() { ch <- struct{}{} }
		waitChange(t, ch, func() { ctl.ImportMemoryAsync("p1", "bot-1") })
	})
}

func TestLegacyControllerErrorsAndNoticesAreLocalized(t *testing.T) {
	oldLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	// 1. Corrupt catalog Load() must surface localized errcopy copy, never raw JSON syntax error.
	i18n.SetLocale(i18n.LocaleZH)
	corruptHome := t.TempDir()
	storages := filepath.Join(corruptHome, "storages")
	if err := os.MkdirAll(storages, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storages, "whale_project_local.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptCtl := NewLegacyController(func() string { return corruptHome }, nil, nil, nil)
	corruptCtl.Load()
	loadErr := corruptCtl.Data().Error
	if loadErr == "" {
		t.Fatal("expected localized load error for corrupt catalog")
	}
	if strings.Contains(loadErr, "invalid character") {
		t.Fatalf("corrupt catalog load leaked raw JSON error: %q", loadErr)
	}

	// 2. Missing material read must surface localized errcopy copy, never raw OS path/error.
	ctl, _, backend, _ := newTestLegacyController(t)
	missingBody := ctl.ReadMaterial("p1", "does-not-exist.md")
	if missingBody == "" {
		t.Fatal("expected localized error text for missing material")
	}
	if strings.Contains(missingBody, "no such file") || strings.Contains(missingBody, "does-not-exist.md") {
		t.Fatalf("ReadMaterial leaked raw OS error: %q", missingBody)
	}

	// 3. Memory backend failure must surface errcopy.Sentence(err), not raw transport text.
	rawErr := errors.New("rpc dial tcp 127.0.0.1:9999: connection refused")
	backend.readErr = rawErr
	ctl.ImportMemory("p1", "bot-1")
	memErr := ctl.Data().Error
	if memErr != errcopy.Sentence(rawErr) {
		t.Fatalf("ImportMemory error = %q, want %q", memErr, errcopy.Sentence(rawErr))
	}
	if strings.Contains(memErr, "127.0.0.1:9999") || strings.Contains(memErr, "connection refused") {
		t.Fatalf("ImportMemory leaked raw error: %q", memErr)
	}
	backend.readErr = nil

	// 4. Status notices and unavailable errors follow the active i18n locale.
	i18n.SetLocale(i18n.LocaleEN)
	ctl.ImportRequest("p1", "missing-req", "bot-1")
	if got, want := ctl.Data().Error, i18n.T(i18n.KeyProjectLegacyImportUnavailable); got != want {
		t.Fatalf("EN unavailable error = %q, want %q", got, want)
	}
	ctl.ImportRequest("p1", "r1", "bot-1")
	if got := ctl.Data().Notice; !strings.HasPrefix(got, "Converted to work item #") {
		t.Fatalf("EN import notice = %q, want prefix %q", got, "Converted to work item #")
	}
	ctl.ImportAll("p1", "bot-1")
	if got := ctl.Data().Notice; !strings.HasPrefix(got, "Imported ") {
		t.Fatalf("EN import-all notice = %q, want prefix %q", got, "Imported ")
	}
	ctl.ImportMemory("p1", "bot-1")
	if got := ctl.Data().Notice; !strings.HasPrefix(got, "Migrated ") {
		t.Fatalf("EN memory notice = %q, want prefix %q", got, "Migrated ")
	}
	ctl.ImportMemory("p1", "bot-1")
	if got, want := ctl.Data().Notice, i18n.T(i18n.KeyProjectLegacyMemoryAlreadyMigrated); got != want {
		t.Fatalf("EN repeat memory notice = %q, want %q", got, want)
	}
}
