package projectlegacy

import (
	"fmt"
	"strings"
	"testing"
)

type fakeMemoryStore struct {
	text     string
	revision string
	writes   []string
	failCAS  bool
}

func (f *fakeMemoryStore) ReadBotTrack(botID string) (string, string, error) {
	return f.text, f.revision, nil
}

func (f *fakeMemoryStore) ReplaceBotTrack(botID, text, expectedRevision string) error {
	if f.failCAS && expectedRevision != f.revision {
		return fmt.Errorf("memory changed")
	}
	f.writes = append(f.writes, text)
	f.text = text
	f.revision = f.revision + "+"
	return nil
}

func TestImportProjectMemoryAppendsBlock(t *testing.T) {
	store := &fakeMemoryStore{text: "- 已有记忆\n", revision: "r1"}
	project := Project{ID: "p1", Title: "网站重构"}
	materials := map[string]string{
		"notes.md":     "# 笔记\n- 用 Postgres\n部署在 Linux\n",
		"decisions.md": "2024-01 决定用 Go\n",
		"charter.md":   "规则一：先测试\n",
	}
	report, err := ImportProjectMemory(store, "bot-1", project, materials, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if report.AlreadyPresent || report.LinesAdded == 0 {
		t.Fatalf("report = %+v", report)
	}
	if len(store.writes) != 1 {
		t.Fatalf("writes = %d", len(store.writes))
	}
	merged := store.writes[0]
	if !strings.HasPrefix(merged, "- 已有记忆") {
		t.Fatalf("existing memory must survive:\n%s", merged)
	}
	if !strings.Contains(merged, "## 项目：网站重构") {
		t.Fatalf("missing header:\n%s", merged)
	}
	for _, want := range []string{"【notes】用 Postgres", "【decisions】2024-01 决定用 Go", "【charter】规则一：先测试"} {
		if !strings.Contains(merged, "- "+want) {
			t.Fatalf("missing %q:\n%s", want, merged)
		}
	}
}

func TestImportProjectMemoryIdempotent(t *testing.T) {
	store := &fakeMemoryStore{text: "- x\n\n## 项目：网站重构\n- 【notes】用 Postgres\n", revision: "r1"}
	report, err := ImportProjectMemory(store, "bot-1", Project{Title: "网站重构"}, map[string]string{"notes.md": "- 用 Postgres\n"}, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if !report.AlreadyPresent {
		t.Fatalf("report = %+v", report)
	}
	if len(store.writes) != 0 {
		t.Fatal("no write should happen")
	}
}

func TestImportProjectMemoryDropsThreats(t *testing.T) {
	store := &fakeMemoryStore{revision: "r1"}
	// The scanner flags invisible unicode; a zero-width space inside a line
	// must drop exactly that line.
	materials := map[string]string{"notes.md": "干净的一行\n带​零宽字符\n"}
	report, err := ImportProjectMemory(store, "bot-1", Project{Title: "P"}, materials, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if report.LinesDropped != 1 {
		t.Fatalf("report = %+v", report)
	}
	if len(store.writes) == 0 {
		t.Fatal("clean lines should still be written")
	}
	if strings.Contains(store.writes[0], "零宽字符") {
		t.Fatal("threat line survived")
	}
	if !strings.Contains(store.writes[0], "干净的一行") {
		t.Fatal("clean line lost")
	}
}

func TestImportProjectMemoryCapTruncatesOldestImported(t *testing.T) {
	existing := strings.Repeat("x", 100)
	store := &fakeMemoryStore{text: existing, revision: "r1"}
	materials := map[string]string{"notes.md": "第一行\n第二行\n第三行\n"}
	// Cap leaves room for only some of the block.
	cap := len(existing) + 60
	report, err := ImportProjectMemory(store, "bot-1", Project{Title: "P"}, materials, cap)
	if err != nil {
		t.Fatal(err)
	}
	if report.LinesTruncated == 0 {
		t.Fatalf("report = %+v", report)
	}
	merged := store.writes[0]
	if len(merged) > cap {
		t.Fatalf("merged length %d exceeds cap %d", len(merged), cap)
	}
	// Oldest imported lines go first: 第一行 dropped before 第三行.
	if strings.Contains(merged, "第一行") && !strings.Contains(merged, "第三行") {
		t.Fatal("truncation order wrong")
	}
	if !strings.HasPrefix(merged, existing) {
		t.Fatal("existing memory was touched")
	}
}

func TestEnforceCapAlreadyFull(t *testing.T) {
	existing := strings.Repeat("x", 9000)
	if _, truncated := enforceCap(existing, "## 项目：P\n- a\n", 8000); truncated != -1 {
		t.Fatalf("truncated = %d", truncated)
	}
}
