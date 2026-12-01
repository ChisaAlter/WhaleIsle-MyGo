package session

import (
	"context"
	"testing"
	"time"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

func TestComposerSkillReferencePathsSurviveBothCatalogs(t *testing.T) {
	path := "/skills/review/SKILL.md"
	list := flattenSkillList(api.SkillListValue{Skills: []api.SkillListValueSkillsItem{{Name: "review", Path: &path}}})
	inventory := flattenSkillInventory(api.SkillInventorySnapshot{Skills: []api.SkillInventorySnapshotSkillsItem{{Name: "review", Path: &path, UserInvocable: true}}})
	for _, rows := range [][]SkillOption{list, inventory} {
		if len(rows) != 1 || rows[0].Path != path {
			t.Fatalf("preview path lost: %+v", rows)
		}
	}
}

func TestStartOpenHistorySkillReferenceCapturesAndResolvesAsync(t *testing.T) {
	var nilStore *Store
	if nilStore.StartOpenHistorySkillReference(context.Background(), TurnFileScope{}, "review", nil) {
		t.Fatal("nil store should reject open request")
	}

	s := New()
	s.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://127.0.0.1:1"}}
	s.selectedID = "sess-1"
	s.followGeneration = 1
	s.mu.Lock()
	s.turnFilesHistoryBinding = turnFileHistoryBinding(s.client, s.selectedID)
	scope := s.turnFilesScopeLocked()
	owner := s.captureSkillOptionsScopeLocked()
	s.skillOptionsOwner = owner
	s.skillOptions = []SkillOption{{Name: "review", Path: "/skills/review/SKILL.md"}}
	s.mu.Unlock()

	if s.StartOpenHistorySkillReference(context.Background(), TurnFileScope{Binding: "wrong"}, "review", nil) {
		t.Fatal("mismatched scope should reject open request")
	}

	resolvedCh := make(chan HistorySkillReference, 1)
	if !s.StartOpenHistorySkillReference(context.Background(), scope, "review", func(ref HistorySkillReference) {
		resolvedCh <- ref
	}) {
		t.Fatal("expected valid scope to start async resolve")
	}
	select {
	case ref := <-resolvedCh:
		gotPath, ok := s.HistorySkillReferencePath(ref)
		if !ok || gotPath != "/skills/review/SKILL.md" {
			t.Fatalf("resolved path = (%q, %v), want (/skills/review/SKILL.md, true)", gotPath, ok)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StartOpenHistorySkillReference did not invoke callback")
	}
}
