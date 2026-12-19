package projectlegacy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fixtureCatalog builds a storage-json single-layout envelope exactly the way
// the backend serializes it (storage-json/lib/index.js serialize).
func fixtureCatalog(t *testing.T, home string, catalog map[string]any) string {
	t.Helper()
	storages := filepath.Join(home, "storages")
	if err := os.MkdirAll(storages, 0o755); err != nil {
		t.Fatal(err)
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
	path := filepath.Join(storages, "whale_project_local.json")
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func v2Catalog() map[string]any {
	return map[string]any{
		"version": 2, "revision": 7,
		"projects": []any{
			map[string]any{"id": "p1", "title": "网站重构", "canonicalWorkingDirectory": "C:/repo",
				"directoryIdentity": "C:/repo", "coordinatorSessionId": "sess-1", "storageRoot": "root-p1",
				"lifecycle": "ready", "paused": false, "holdSourceMessageId": "", "diagnostics": []any{},
				"creationRequestId": "cr-1", "createdAt": 1000, "updatedAt": 2000},
		},
		"workstreams": []any{},
		"workers":     []any{},
		"requests": []any{
			map[string]any{"id": "r1", "projectId": "p1", "title": "重做首页", "revision": 2,
				"versions": []any{
					map[string]any{"revision": 1, "goal": "旧目标", "conditions": []any{"能打开"}, "scope": "worker", "at": 1000},
					map[string]any{"revision": 2, "goal": "新首页上线", "constraints": []any{"不改后端"}, "conditions": []any{"首页渲染", "测试通过"}, "scope": "worker", "at": 1500},
				},
				"queue": map[string]any{"state": "active"}, "createdAt": 1000, "updatedAt": 1500},
			map[string]any{"id": "r2", "projectId": "p1", "title": "页脚配色", "revision": 1,
				"versions":  []any{map[string]any{"revision": 1, "goal": "配色讨论", "conditions": []any{"定方案"}, "scope": "docs", "at": 1100}},
				"queue":     map[string]any{"state": "discussing"},
				"ask":       map[string]any{"id": "a1", "requestRevision": 1, "question": "用深色还是浅色？", "options": []any{"深色", "浅色"}, "by": "coordinator", "at": 1200},
				"createdAt": 1100, "updatedAt": 1200},
			map[string]any{"id": "r3", "projectId": "p1", "title": "已取消需求", "revision": 1,
				"versions": []any{map[string]any{"revision": 1, "goal": "不需要了", "conditions": []any{"无"}, "scope": "worker", "at": 900}},
				"queue":    map[string]any{"state": "cancelled"}, "createdAt": 900, "updatedAt": 1300},
		},
		"deliveries": []any{},
	}
}

func TestReadCatalogV2(t *testing.T) {
	home := t.TempDir()
	fixtureCatalog(t, home, v2Catalog())
	snap, err := ReadCatalog(home, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Catalog.Projects) != 1 || len(snap.Catalog.Requests) != 3 {
		t.Fatalf("got %d projects %d requests", len(snap.Catalog.Projects), len(snap.Catalog.Requests))
	}
	r1 := snap.Catalog.Requests[0]
	if r1.Revision != 2 || len(r1.Versions) != 2 || r1.Versions[1].Goal != "新首页上线" {
		t.Fatalf("r1 = %+v", r1)
	}
	r2 := snap.Catalog.Requests[1]
	if r2.Ask == nil || r2.Ask.Question != "用深色还是浅色？" || len(r2.Ask.Options) != 2 {
		t.Fatalf("r2 ask = %+v", r2.Ask)
	}
	if snap.LockHeld || snap.LockStale {
		t.Fatal("no lock should be detected")
	}
	if len(snap.Catalog.Skipped) != 0 {
		t.Fatalf("skipped = %+v", snap.Catalog.Skipped)
	}
}

func TestReadCatalogSkipsCorruptRows(t *testing.T) {
	home := t.TempDir()
	catalog := v2Catalog()
	// A request row that is valid JSON but structurally corrupt for the row
	// type, plus one row that is not even an object.
	requests := catalog["requests"].([]any)
	requests = append(requests, "not-an-object")
	catalog["requests"] = requests
	catalog["projects"] = append(catalog["projects"].([]any), 42)
	fixtureCatalog(t, home, catalog)
	snap, err := ReadCatalog(home, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Catalog.Requests) != 3 {
		t.Fatalf("corrupt row should skip, got %d requests", len(snap.Catalog.Requests))
	}
	if len(snap.Catalog.Projects) != 1 {
		t.Fatalf("got %d projects", len(snap.Catalog.Projects))
	}
	if len(snap.Catalog.Skipped) != 2 {
		t.Fatalf("skipped = %+v", snap.Catalog.Skipped)
	}
}

func TestReadCatalogRejectsForeignUnit(t *testing.T) {
	home := t.TempDir()
	storages := filepath.Join(home, "storages")
	if err := os.MkdirAll(storages, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storages, "whale_project_local.json"), []byte(`{"unit":{"name":"other","version":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCatalog(home, time.Now().UnixMilli()); err == nil {
		t.Fatal("foreign unit must fail")
	}
}

func TestLockState(t *testing.T) {
	home := t.TempDir()
	now := time.Now().UnixMilli()
	if held, stale := LockState(home, now); held || stale {
		t.Fatal("no lock file means no state")
	}
	lock := LockPath(home)
	if err := os.WriteFile(lock, []byte(`{"pid":1234,"generation":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if held, _ := LockState(home, now); !held {
		t.Fatal("fresh lock should read as held")
	}
	staleTime := time.UnixMilli(now - writerStaleMs - 1000)
	if err := os.Chtimes(lock, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}
	if held, stale := LockState(home, now); held || !stale {
		t.Fatalf("held=%v stale=%v", held, stale)
	}
}

// TestReaderNeverMutates hashes the whole legacy tree before and after every
// read operation.
func TestReaderNeverMutates(t *testing.T) {
	home := t.TempDir()
	path := fixtureCatalog(t, home, v2Catalog())
	root := filepath.Join(home, "projects", "p1")
	if err := os.MkdirAll(filepath.Join(root, "docs", "ws1"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"notes.md": "# 笔记\n- 用 Postgres\n", "decisions.md": " decided\n", "docs/ws1/report.md": "report",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hashTree := func() string {
		h := sha256.New()
		filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
			if err == nil && info.Mode().IsRegular() {
				raw, _ := os.ReadFile(p)
				fmt.Fprintf(h, "%s:%x:%d;", p, sha256.Sum256(raw), info.ModTime().UnixNano())
			}
			return nil
		})
		return fmt.Sprintf("%x", h.Sum(nil))
	}
	before := hashTree()
	if _, err := ReadCatalog(home, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	mats := ListMaterials(root)
	if len(mats) != 3 {
		t.Fatalf("materials = %+v", mats)
	}
	if _, err := ReadMaterial(root, "notes.md"); err != nil {
		t.Fatal(err)
	}
	MemoryMaterials(root)
	if after := hashTree(); after != before {
		t.Fatal("legacy tree was modified")
	}
	_ = path
}

func TestReadMaterialRejectsEscape(t *testing.T) {
	root := t.TempDir()
	if _, err := ReadMaterial(root, "../outside"); err == nil {
		t.Fatal("path escape must fail")
	}
	if _, err := ReadMaterial(root, "/absolute"); err == nil {
		t.Fatal("absolute path must fail")
	}
}
