package assistant

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/pluginrpc"
	assiststore "whaleisle/internal/store/assistant"
	"whaleisle/internal/ui/i18n"
)

func TestWhaleSettingsNativeFormRequiresExplicitClear(t *testing.T) {
	var editor assiststore.WhaleSettingsEditor
	editor.Bind("synthetic")
	q, _ := editor.BeginLoad("synthetic")
	editor.FinishLoad(q, pluginrpc.WhaleSettings{HomeDir: "/fixture", SessionID: "whale-fixture", Name: "Whale", Memory: "saved memory", PersonaText: "kind"}, nil)
	editor.Edit("synthetic", "memory", "unsaved draft")
	confirmed := 0
	saves := []string{}
	tt := ui.NewTester(func(c *ui.Context) {
		m := Model{Mode: assiststore.ModeWhale, HarnessReady: true, WhaleEnabled: true, WhaleSettings: WhaleSettingsModel{State: editor.Snapshot().Value, OnRefresh: func() {}, OnEdit: func(f, v string) { editor.Edit("synthetic", f, v) }, OnRestore: func(f string) { editor.Restore("synthetic", f) }, OnSave: func(a string) { saves = append(saves, a) }, OnReviewClear: func() { editor.ReviewClear("synthetic") }, OnCancelClear: func() { editor.CancelClear("synthetic") }, OnConfirmClear: func() {
			if _, _, ok := editor.BeginWrite("synthetic", "clear"); ok {
				confirmed++
			}
		}}}
		whaleSettingsBlock(c, m, ui.RGB(255, 255, 255), ui.RGB(150, 150, 150), ui.RGB(20, 20, 20), ui.RGB(90, 90, 90), ui.RGB(60, 130, 240))
	}, 1100, 2200)
	for _, text := range []string{i18n.T(i18n.KeyMiscAssistantSaveMemory), i18n.T(i18n.KeyMiscAssistantSavePersona)} {
		if !tt.HasText(text) {
			t.Fatalf("missing native control %q", text)
		}
	}
	if tt.HasText(i18n.T(i18n.KeyMiscAssistantConfirmClearMemory)) || confirmed != 0 {
		t.Fatal("clear confirmation initially open")
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantClearMemory)); err != nil {
		t.Fatal(err)
	}
	if confirmed != 0 {
		t.Fatal("first click sent clear")
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantCancelClear)); err != nil {
		t.Fatal(err)
	}
	if editor.Snapshot().Value.Memory != "unsaved draft" {
		t.Fatal("cancel lost draft")
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantSavePersona)); err != nil {
		t.Fatal(err)
	}
	if len(saves) != 1 || saves[0] != "persona" {
		t.Fatal(saves)
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantClearMemory)); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantConfirmClearMemory)); err != nil {
		t.Fatal(err)
	}
	if confirmed != 1 {
		t.Fatal("confirmation did not submit exactly once")
	}
}

func TestWhaleMemorySearchUIFiltersCurrentDraftAndStatesSource(t *testing.T) {
	var editor assiststore.WhaleSettingsEditor
	editor.Bind("synthetic")
	q, _ := editor.BeginLoad("synthetic")
	editor.FinishLoad(q, pluginrpc.WhaleSettings{HomeDir: "/fixture", SessionID: "whale-fixture", Name: "Whale", Memory: "# 记忆\n- 记得每天喝美式咖啡\n- 睡前拉伸\n", PersonaText: "kind"}, nil)
	tt := ui.NewTester(func(c *ui.Context) {
		m := Model{Mode: assiststore.ModeWhale, HarnessReady: true, WhaleEnabled: true, WhaleSettings: WhaleSettingsModel{State: editor.Snapshot().Value, OnRefresh: func() {}, OnEdit: func(f, v string) { editor.Edit("synthetic", f, v) }, OnMemorySearch: func(query string) {
			editor.SetMemoryQuery("synthetic", query)
		}}}
		whaleSettingsBlock(c, m, ui.RGB(255, 255, 255), ui.RGB(150, 150, 150), ui.RGB(20, 20, 20), ui.RGB(90, 90, 90), ui.RGB(60, 130, 240))
	}, 1100, 2200)
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantSearchMemory)); err != nil {
		t.Fatal(err)
	}
	tt.Type("咖啡")
	if !tt.HasText("记得每天喝美式咖啡") {
		t.Fatalf("matching MEMORY.md line missing: %q", tt.Texts())
	}
	if tt.HasText("睡前拉伸") {
		t.Fatalf("non-matching MEMORY.md line still visible: %q", tt.Texts())
	}
	if !tt.HasText(fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantMemorySearchLoadedStatus), 1)) {
		t.Fatalf("honest local unavailable copy missing: %q", tt.Texts())
	}

	editor.Edit("synthetic", "memory", "# 记忆\n- 睡前拉伸\n")
	tt.Frame()
	if tt.HasText("记得每天喝美式咖啡") {
		t.Fatalf("draft edit kept stale search hit: %q", tt.Texts())
	}
	if !tt.HasText(i18n.T(i18n.KeyMiscAssistantNoMatchingMemories)) {
		t.Fatalf("no-match copy missing after draft edit: %q", tt.Texts())
	}
}
