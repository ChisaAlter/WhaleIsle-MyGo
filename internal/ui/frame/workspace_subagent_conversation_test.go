package frame

import (
	"github.com/egoist/mygo/ui"
	"strings"
	"testing"
	"whaleisle/internal/store/session"
)

func TestMainChildConversationLifetime(t *testing.T) {
	owner := session.New()
	w := &WorkspacePanes{}
	n := &WorkspacePane{ID: "main-child", Kind: "subagentchat", SubagentChat: &SubagentChatPaneState{Root: "root"}}
	n.Agents = &WorkspaceAgentState{Owner: owner, Navigation: owner.AgentNavigationPane(n.ID)}
	w.conversation = &mainChildConversation{Pane: n, Owner: owner, Binding: "old-host"}
	m := Model{Store: owner, Sizes: &LayoutSizes{Workspace: w}}
	if MainConversationChildActive(m) {
		t.Fatal("root/Host mismatch retained main child")
	}
	if w.conversation != nil || owner.AgentNavigationPaneByID(n.ID) != nil {
		t.Fatal("stale child capability retained")
	}
	subagentConversationOpener(m)(0, session.AgentSessionAddress{Kind: "subagent", ParentSessionID: "root", ChildSessionID: "forged", Mode: "continuable"})
	if w.conversation != nil {
		t.Fatal("uncatalogued address opened main conversation")
	}
}

func TestMainChildConversationReturnAndPause(t *testing.T) {
	owner := session.New()
	w := &WorkspacePanes{}
	owner.Select("root")
	n := &WorkspacePane{ID: "main-child", Kind: "subagentchat", SubagentChat: &SubagentChatPaneState{Root: "root", Address: session.AgentSessionAddress{Kind: "subagent", ParentSessionID: "root", ChildSessionID: "child", Mode: "continuable"}}}
	w.conversation = &mainChildConversation{Pane: n, Owner: owner}
	m := Model{Store: owner, Sizes: &LayoutSizes{Workspace: w}}
	if !MainConversationChildActive(m) {
		t.Fatal("active child did not replace parent route")
	}
	actions := map[string]func(){"session.archive": func() {}, "session.rename": func() {}, "session.fork": func() {}, "session.search": func() {}}
	guardMainChildCommands(m, actions)
	if len(actions) != 1 || actions["session.search"] == nil {
		t.Fatal("hidden parent commands were not scoped")
	}
	w.MainChildCheckpoint = &mainChildCheckpoint{Scope: "fixture-authority",
		Child: SubagentChatPaneState{Root: "root", Address: n.SubagentChat.Address, Lineage: []session.AgentSessionAddress{n.SubagentChat.Address}}}
	n.Agents = &WorkspaceAgentState{Owner: owner, Navigation: owner.AgentNavigationPane(n.ID), Prompt: "unpersistable-draft"}
	raw := w.Export()
	if strings.Contains(string(raw), "main-child") || strings.Contains(string(raw), "unpersistable-draft") {
		t.Fatal("live main child capability or draft was persisted")
	}
	restored, err := RestoreWorkspacePanes(raw)
	if err != nil || restored == nil || restored.MainChildCheckpoint == nil || restored.MainChildCheckpoint.Child.Address != n.SubagentChat.Address {
		t.Fatalf("read-only position did not survive saved layout: %v", err)
	}
	if restored.currentMainChild(m) != nil || restored.conversation != nil {
		t.Fatal("a different or unready Host was granted a child reader")
	}
	tt := ui.NewTester(func(c *ui.Context) { ui.Column(c).Fill().Children(func() { mainSubagentConversation(c, m) }) }, 600, 400)
	if n.Agents == nil || n.Agents.Navigation == nil {
		t.Fatal("route did not acquire independent navigation")
	}
	w.BeginContentFrame("file-binding", "/workspace")
	if w.conversation == nil {
		t.Fatal("filesystem binding incorrectly revoked session route")
	}
	w.EndContentFrame()
	if n.Agents != nil && n.Agents.Navigation != nil {
		t.Fatal("hidden route retained reader")
	}
	// Render again: it remains paused until an explicit reopen, never auto-follow.
	tt.Move(590, 390)
	r, ok := tt.Find("返回父会话")
	if !ok {
		r, ok = tt.Find("Back to parent conversation")
	}
	if !ok {
		t.Fatal("missing parent return")
	}
	tt.Press(r.X+5, r.Y+5)
	tt.Release(r.X+5, r.Y+5)
	if w.conversation != nil || n.Agents != nil && n.Agents.Navigation != nil || w.MainChildCheckpoint != nil {
		t.Fatal("return did not release child and clear its saved position")
	}
	if MainConversationChildActive(m) {
		t.Fatal("return retained child visual route")
	}
	if owner.Snapshot().SelectedID != "root" {
		t.Fatal("child changed the parent top-level session")
	}

	// The restored status is a native, user-operated seat; drawing it neither
	// checks permission nor opens the editor.
	status := session.RestoredAgentContinuation{HistoryReady: true, CanVerify: true}
	mode, checked, reconnected := "continuable", 0, 0
	tt = ui.NewTester(func(c *ui.Context) {
		paintRestoredChildControls(c, mode, false, status,
			func() bool { reconnected++; return true },
			func() bool { checked++; status.Checking = true; return true })
	}, 400, 160)
	verify := paneLabel("验证续聊权限", "Verify follow-up access")
	if checked != 0 {
		t.Fatal("opening restored history started an authorization check")
	}
	if err := tt.Click(verify); err != nil || checked != 1 {
		t.Fatalf("explicit check did not reach the native status control: %v / %d", err, checked)
	}
	if _, ok := tt.Find(verify); ok {
		t.Fatal("pending check remained callable")
	}
	mode, status = "one-shot", session.RestoredAgentContinuation{HistoryReady: true, CanVerify: true}
	tt.Frame()
	if _, ok := tt.Find(verify); ok {
		t.Fatal("one-shot history exposed a continuation control")
	}
	mode, status = "continuable", session.RestoredAgentContinuation{}
	tt.Frame()
	if err := tt.Click(paneLabel("重新读取历史", "Reconnect history")); err != nil || reconnected != 1 || checked != 1 {
		t.Fatalf("read reconnect implicitly asked for a write grant: %v / %d / %d", err, reconnected, checked)
	}
}
