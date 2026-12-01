package assistant

import (
	"errors"
	"strings"
	"testing"
	"whaleisle/internal/desktop/pluginrpc"
)

func whaleFixture() pluginrpc.WhaleSettings {
	return pluginrpc.WhaleSettings{Name: "Whale", UserTitle: "you", PersonaText: "kind", Memory: "old memory", HomeDir: "/synthetic/whale", SessionID: "whale-a"}
}
func loadWhale(t *testing.T, s *WhaleSettingsEditor, host string) {
	t.Helper()
	s.Bind(host)
	q, ok := s.BeginLoad(host)
	if !ok {
		t.Fatal("load denied")
	}
	if !s.FinishLoad(q, whaleFixture(), nil) {
		t.Fatal("load ignored")
	}
}
func TestWhaleEditorClearConfirmationAndFailure(t *testing.T) {
	var s WhaleSettingsEditor
	loadWhale(t, &s, "host-a")
	s.Edit("host-a", "memory", "unsaved")
	if _, _, ok := s.BeginWrite("host-a", "clear"); ok {
		t.Fatal("clear bypassed explicit confirmation")
	}
	s.ReviewClear("host-a")
	s.CancelClear("host-a")
	if v := s.Snapshot().Value; v.Memory != "unsaved" || v.ConfirmClear {
		t.Fatalf("cancel lost draft: %+v", v)
	}
	s.ReviewClear("host-a")
	q, cmd, ok := s.BeginWrite("host-a", "clear")
	if !ok || cmd.Action != "clear" {
		t.Fatal("confirmed clear unavailable")
	}
	if _, _, ok := s.BeginWrite("host-a", "clear"); ok {
		t.Fatal("duplicate clear allowed")
	}
	s.FinishWrite(q, cmd, nil, false, errors.New("synthetic timeout"))
	v := s.Snapshot().Value
	if v.Memory != "unsaved" || v.ConfirmClear || v.Loaded || v.Error == nil {
		t.Fatalf("uncertain clear handling: %+v", v)
	}
	if _, _, ok := s.BeginWrite("host-a", "clear"); ok {
		t.Fatal("uncertain clear blindly retried")
	}
	q, _ = s.BeginLoad("host-a")
	actual := whaleFixture()
	actual.Memory = "default template"
	s.FinishLoad(q, actual, nil)
	if s.Snapshot().Value.Memory != "unsaved" {
		t.Fatal("refresh overwrote draft")
	}
	s.ReviewClear("host-a")
	q, cmd, ok = s.BeginWrite("host-a", "clear")
	if !ok {
		t.Fatal("explicit reconfirmation failed")
	}
	s.FinishWrite(q, cmd, &actual, true, nil)
	if v = s.Snapshot().Value; v.Memory != "default template" || v.Notice == "" || v.Error != nil {
		t.Fatalf("clear did not use actual Host text: %+v", v)
	}
}
func TestWhaleEditorOwnerRevisionsAndDirtyRefresh(t *testing.T) {
	var s WhaleSettingsEditor
	loadWhale(t, &s, "host-a")
	s.Edit("host-a", "memory", "draft-a")
	q, _ := s.BeginLoad("host-a")
	server := whaleFixture()
	server.Memory = "new server"
	s.FinishLoad(q, server, nil)
	if s.Snapshot().Value.Memory != "draft-a" {
		t.Fatal("dirty reload discarded draft")
	}
	q, cmd, ok := s.BeginWrite("host-a", "memory")
	if !ok {
		t.Fatal("save denied")
	}
	s.Edit("host-a", "memory", "newer edit")
	server.Memory = "draft-a"
	s.FinishWrite(q, cmd, &server, true, nil)
	if s.Snapshot().Value.Memory != "newer edit" {
		t.Fatal("late success discarded newer edit")
	}
	q, _ = s.BeginLoad("host-a")
	s.Bind("host-b")
	if s.FinishLoad(q, server, nil) || s.Snapshot().Value.Loaded || s.Snapshot().Value.Memory != "" {
		t.Fatal("old Host result crossed identity")
	}
	loadWhale(t, &s, "host-b")
	s.Edit("host-b", "memory", "identity-a draft")
	q, _ = s.BeginLoad("host-b")
	server.SessionID = "whale-b"
	server.Memory = "identity-b memory"
	s.FinishLoad(q, server, nil)
	if s.Snapshot().Value.Memory != "identity-b memory" {
		t.Fatal("Whale identity mixed drafts")
	}
	q, cmd, ok = s.BeginWrite("host-b", "memory")
	if !ok {
		t.Fatal("save unavailable")
	}
	s.Suspend()
	if s.FinishWrite(q, cmd, &server, true, nil) {
		t.Fatal("closed view accepted stale write")
	}
}
func TestWhaleEditorAcceptedButUnreadAndFieldIsolation(t *testing.T) {
	var s WhaleSettingsEditor
	loadWhale(t, &s, "host")
	s.Edit("host", "memory", "draft memory")
	s.Edit("host", "persona", "draft persona")
	s.Edit("host", "name", "New Whale")
	q, cmd, _ := s.BeginWrite("host", "persona")
	s.FinishWrite(q, cmd, nil, true, errors.New("read unavailable"))
	v := s.Snapshot().Value
	if v.PersonaText != "draft persona" || v.Memory != "draft memory" || v.Name != "New Whale" || v.Loaded || v.Notice == "" || v.Error == nil {
		t.Fatalf("accepted/read failure corrupt state: %+v", v)
	}
	q, _ = s.BeginLoad("host")
	server := whaleFixture()
	server.PersonaText = "draft persona"
	s.FinishLoad(q, server, nil)
	if s.Snapshot().Value.Memory != "draft memory" {
		t.Fatal("persona refresh touched memory draft")
	}
	s.ReviewClear("host")
	s.Edit("host", "memory", "later")
	if s.Snapshot().Value.ConfirmClear {
		t.Fatal("editing must invalidate clear review")
	}
}

func TestWhaleEditorReadBackPreservesRevertedAndConflictingDraft(t *testing.T) {
	var s WhaleSettingsEditor
	loadWhale(t, &s, "host")
	s.Edit("host", "memory", "submitted")
	q, cmd, _ := s.BeginWrite("host", "memory")
	current := whaleFixture()
	current.Memory = "changed elsewhere"
	if cmd.Check(current) == nil {
		t.Fatal("preflight missed concurrent edit")
	}
	current = whaleFixture()
	if cmd.Check(current) != nil {
		t.Fatal("unchanged preflight refused")
	}
	s.Edit("host", "memory", "old memory")
	current.Memory = "submitted"
	s.FinishWrite(q, cmd, &current, true, nil)
	if s.Snapshot().Value.Memory != "old memory" {
		t.Fatal("newer deliberate revert consumed by readback")
	}
	q, cmd, _ = s.BeginWrite("host", "memory")
	current.Memory = "changed again"
	s.FinishWrite(q, cmd, &current, true, nil)
	v := s.Snapshot().Value
	if v.Memory != "old memory" || v.Server.Memory != "changed again" || v.Error == nil {
		t.Fatalf("conflicting receipt lost draft: %+v", v)
	}
}

func TestWhaleMemorySearchFiltersDraftReloadAndHostScope(t *testing.T) {
	var s WhaleSettingsEditor
	loadWhale(t, &s, "host-a")
	memory := whaleFixture()
	memory.Memory = "# 记忆\n- 记得每天喝美式咖啡\n- 睡前拉伸\n"
	q, _ := s.BeginLoad("host-a")
	s.FinishLoad(q, memory, nil)

	ticket, ok := s.SetMemoryQuery("host-a", "咖啡")
	if !ok {
		t.Fatal("loaded Whale memory did not offer a Host search attempt")
	}
	v := s.Snapshot().Value
	if v.MemoryQuery != "咖啡" || v.MemorySearchSource != pluginrpc.MemorySearchSourceLocal || len(v.MemoryResults) != 1 || v.MemoryResults[0].Text != "- 记得每天喝美式咖啡" {
		t.Fatalf("local Whale search snapshot = %+v", v)
	}
	for _, hit := range v.MemoryResults {
		if hit.Text == "- 睡前拉伸" {
			t.Fatalf("non-matching line included: %#v", v.MemoryResults)
		}
	}
	if !s.FinishMemorySearch(ticket, nil, pluginrpc.ErrMemorySearchUnavailable) {
		t.Fatal("unavailable Whale Host search rejected")
	}
	v = s.Snapshot().Value
	if v.MemorySearchSource != pluginrpc.MemorySearchSourceLocal || len(v.MemoryResults) != 1 {
		t.Fatalf("unavailable Host replaced local draft hits: %+v", v)
	}

	ticket, ok = s.SetMemoryQuery("host-a", "咖啡")
	if !ok {
		t.Fatal("second Whale Host search attempt missing")
	}
	hostHits := []pluginrpc.MemorySearchHit{{Text: "Host 索引中的咖啡记忆"}}
	if !s.FinishMemorySearch(ticket, hostHits, nil) {
		t.Fatal("Whale Host search success rejected")
	}
	v = s.Snapshot().Value
	if v.MemorySearchSource != pluginrpc.MemorySearchSourceHost || len(v.MemoryResults) != 1 || v.MemoryResults[0].Text != hostHits[0].Text {
		t.Fatalf("Whale Host result not published: %+v", v)
	}

	stale := ticket
	q, _ = s.BeginLoad("host-a")
	fresh := whaleFixture()
	fresh.Memory = "# 记忆\n- 新的咖啡记忆\n"
	if !s.FinishLoad(q, fresh, nil) {
		t.Fatal("reload ignored")
	}
	v = s.Snapshot().Value
	if v.MemorySearchSource != pluginrpc.MemorySearchSourceLocal || len(v.MemoryResults) != 1 || v.MemoryResults[0].Text != "- 新的咖啡记忆" {
		t.Fatalf("reload did not refilter the current draft: %+v", v)
	}
	if s.FinishMemorySearch(stale, hostHits, nil) {
		t.Fatal("stale Whale Host search applied after reload")
	}

	s.Edit("host-a", "memory", "# 记忆\n- 睡前拉伸\n")
	v = s.Snapshot().Value
	if v.MemorySearchSource != pluginrpc.MemorySearchSourceLocal || len(v.MemoryResults) != 0 {
		t.Fatalf("draft edit kept stale hits: %+v", v)
	}

	s.Bind("host-b")
	v = s.Snapshot().Value
	if v.MemoryQuery != "" || len(v.MemoryResults) != 0 || v.MemorySearchSource != "" {
		t.Fatalf("Host rebind leaked Whale memory search: %+v", v)
	}
}

func TestWhaleMemorySearchInvalidatedByWriteAndRefilteredOnPreservedDraft(t *testing.T) {
	s := &WhaleSettingsEditor{}
	s.Bind("host-a")
	q, _ := s.BeginLoad("host-a")
	base := whaleFixture()
	base.Memory = "# 记忆\n- 咖啡\n"
	if !s.FinishLoad(q, base, nil) {
		t.Fatal("initial load rejected")
	}

	searchTicket, ok := s.SetMemoryQuery("host-a", "咖啡")
	if !ok {
		t.Fatal("clean loaded memory did not start Host search")
	}
	s.ReviewClear("host-a")
	writeTicket, cmd, ok := s.BeginWrite("host-a", "clear")
	if !ok {
		t.Fatal("BeginWrite(clear) rejected")
	}
	if s.FinishMemorySearch(searchTicket, []pluginrpc.MemorySearchHit{{Text: "stale host hit"}}, nil) {
		t.Fatal("in-flight memory write did not invalidate pending Host search")
	}

	// Edit memory while the clear write is in flight so mergeWriteRead preserves the newer draft.
	s.Edit("host-a", "memory", "# 记忆\n- 咖啡新草稿\n")
	actual := base
	actual.Memory = ""
	if !s.FinishWrite(writeTicket, cmd, &actual, true, nil) {
		t.Fatal("FinishWrite rejected")
	}
	v := s.Snapshot().Value
	if v.Memory != "# 记忆\n- 咖啡新草稿\n" {
		t.Fatalf("newer memory draft was not preserved: %q", v.Memory)
	}
	if v.MemorySearchSource != pluginrpc.MemorySearchSourceLocal || len(v.MemoryResults) != 1 || v.MemoryResults[0].Text != "- 咖啡新草稿" {
		t.Fatalf("preserved memory draft was not refiltered after write: %+v", v)
	}

	// Duplicate completion on the same search ticket must be rejected.
	s.Restore("host-a", "memory")
	dupTicket, ok := s.SetMemoryQuery("host-a", "咖啡")
	if !ok {
		t.Fatal("restored clean memory did not start Host search")
	}
	if !s.FinishMemorySearch(dupTicket, []pluginrpc.MemorySearchHit{{Text: "Host 命中"}}, nil) {
		t.Fatal("first FinishMemorySearch rejected")
	}
	if s.FinishMemorySearch(dupTicket, []pluginrpc.MemorySearchHit{{Text: "Host 命中"}}, nil) {
		t.Fatal("duplicate FinishMemorySearch accepted")
	}
}

func TestWhaleEditorValidationPublishesLocalizedFaultWithoutRawKeys(t *testing.T) {
	cases := []struct {
		name   string
		field  string
		action string
		value  string
	}{
		{"memory", "memory", "memory", strings.Repeat("a", 40001)},
		{"name", "name", "name", strings.Repeat("a", 65)},
		{"title", "title", "title", strings.Repeat("a", 65)},
		{"identity-title", "title", "identity", strings.Repeat("a", 65)},
		{"persona", "persona", "persona", strings.Repeat("a", 4001)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var s WhaleSettingsEditor
			loadWhale(t, &s, "host-a")
			s.Edit("host-a", tc.field, tc.value)
			if _, _, ok := s.BeginWrite("host-a", tc.action); ok {
				t.Fatalf("oversized %s write was admitted", tc.name)
			}
			v := s.Snapshot().Value
			if v.Error == nil {
				t.Fatalf("expected validation fault for %s", tc.name)
			}
			msg := v.Error.SentenceText()
			if msg == "" {
				t.Fatalf("empty validation sentence for %s", tc.name)
			}
			for _, raw := range []string{"userTitle", "personaText", "exceeds 64 UTF-16", "exceeds 4000 UTF-16"} {
				if strings.Contains(msg, raw) {
					t.Fatalf("validation sentence leaked raw field/error %q: %q", raw, msg)
				}
			}
		})
	}
}
