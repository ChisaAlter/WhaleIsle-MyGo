package assistant

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"testing"
	"whaleisle/internal/desktop/pluginrpc"
	dshbotstore "whaleisle/internal/store/dshbot"
	"whaleisle/internal/ui/i18n"
)

func TestBotMemoryUIReviewDeleteOnlyOnConfirm(t *testing.T) {
	var controls dshbotstore.MemoryControls
	k := dshbotstore.RoutineScope{HostKey: "fixture-account", BotID: "b"}
	controls.Bind(k)
	load, _ := controls.BeginLoad(k)
	v := pluginrpc.DshbotMemoryResult{BotID: "b", Bot: pluginrpc.DshbotMemoryTrack{Entries: []string{"fixture entry"}, Text: "- fixture entry", Revision: "bot-cas"}, User: pluginrpc.DshbotMemoryTrack{Revision: "user-cas"}, Limits: pluginrpc.DshbotMemoryLimits{Bot: 8000, User: 4000}}
	controls.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", Name: "Fixture Bot", SessionID: "session"}, v, true, nil)
	saves, reads := 0, 0
	tt := ui.NewTester(func(c *ui.Context) {
		s := controls.Snapshot(k).Value
		m := BotMemoryModel{State: s, HostLabel: "https://fixture.invalid", OnRefresh: func() { reads++ }, OnTrack: func(track string) { controls.SetTrack(k, track) }, OnEdit: func(index int) { controls.StartEdit(k, index) }, OnDelete: func(index int) { controls.PrepareDelete(k, index) }, OnChange: func(text string) { controls.Change(k, text) }, OnReview: func() { controls.Prepare(k) }, OnDismiss: func() { controls.Dismiss(k, s.Review) }, OnDiscard: func() { controls.Discard(k) }, OnConfirm: func() {
			if _, cmd, ok := controls.BeginSave(k, s.Review); ok {
				if cmd.Track != "bot" || cmd.Text != "" {
					t.Fatal(cmd)
				}
				saves++
			}
		}}
		botMemoryBlock(c, m, false, ui.RGB(255, 255, 255), ui.RGB(150, 150, 150), ui.RGB(70, 130, 210))
	}, 1100, 3400)
	if reads != 0 || saves != 0 {
		t.Fatal("render performed RPC")
	}
	if err := tt.Click(strings.Replace(i18n.T(i18n.KeyMiscAssistantDeleteEntry), "%d", "1", 1)); err != nil {
		t.Fatal(err)
	}
	if saves != 0 {
		t.Fatal("delete skipped explicit review")
	}
	texts := strings.Join(tt.Texts(), "\n")
	for _, word := range []string{"https://fixture.invalid", "session", "bot-cas", "- fixture entry", "整轨文件", "另一轨", "空内容"} {
		if !strings.Contains(texts, word) {
			t.Fatal("review omitted impact", word)
		}
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantBackToMemoryEdit)); err != nil {
		t.Fatal(err)
	}
	if saves != 0 {
		t.Fatal("cancel wrote")
	}
	controls.Prepare(k)
	tt.Frame()
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantConfirmTrackReplacement)); err != nil {
		t.Fatal(err)
	}
	if saves != 1 {
		t.Fatal("explicit replacement missing")
	}
}

func TestBotMemorySearchUIFiltersLoadedEntriesAndStatesSource(t *testing.T) {
	var controls dshbotstore.MemoryControls
	k := dshbotstore.RoutineScope{HostKey: "fixture-account", BotID: "b"}
	controls.Bind(k)
	load, _ := controls.BeginLoad(k)
	v := pluginrpc.DshbotMemoryResult{BotID: "b", Bot: pluginrpc.DshbotMemoryTrack{Entries: []string{"记得每天喝美式咖啡", "不需要搜索到的另一项事实"}, Text: "- 记得每天喝美式咖啡\n- 不需要搜索到的另一项事实", Revision: "bot-cas"}, User: pluginrpc.DshbotMemoryTrack{Entries: []string{"用户喜欢喝茶"}, Text: "- 用户喜欢喝茶", Revision: "user-cas"}, Limits: pluginrpc.DshbotMemoryLimits{Bot: 8000, User: 4000}}
	controls.FinishLoad(load, pluginrpc.DshbotCatalogItem{ID: "b", Name: "Fixture Bot", SessionID: "session"}, v, true, nil)
	tt := ui.NewTester(func(c *ui.Context) {
		s := controls.Snapshot(k).Value
		m := BotMemoryModel{State: s, HostLabel: "https://fixture.invalid", OnRefresh: func() {}, OnSearch: func(query string) {
			controls.SetMemoryQuery(k, query)
		}}
		botMemoryBlock(c, m, false, ui.RGB(255, 255, 255), ui.RGB(150, 150, 150), ui.RGB(70, 130, 210))
	}, 1000, 1600)
	if !tt.HasText("不需要搜索到的另一项事实") {
		t.Fatal("unfiltered memory list missing")
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantSearchMemory)); err != nil {
		t.Fatal(err)
	}
	tt.Type("咖啡")
	if !tt.HasText("记得每天喝美式咖啡") {
		t.Fatalf("matching memory missing: %q", tt.Texts())
	}
	if tt.HasText("不需要搜索到的另一项事实") {
		t.Fatalf("non-matching memory still visible: %q", tt.Texts())
	}
	if !tt.HasText(fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantMemorySearchLoadedStatus), 1)) {
		t.Fatalf("honest local unavailable copy missing: %q", tt.Texts())
	}

	ticket, ok := controls.SetMemoryQuery(k, "咖啡")
	if !ok || !controls.FinishMemorySearch(ticket, []pluginrpc.MemorySearchHit{{Track: "bot", Text: "Host 索引中的咖啡记忆"}}, nil) {
		t.Fatal("Host result not accepted")
	}
	tt.Frame()
	if !tt.HasText("Host 索引中的咖啡记忆") || !tt.HasText(fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantMemorySearchHostStatus), 1)) {
		t.Fatalf("Host result or copy missing: %q", tt.Texts())
	}

	controls.SetMemoryQuery(k, "不存在")
	tt.Frame()
	if !tt.HasText(i18n.T(i18n.KeyMiscAssistantNoMatchingMemories)) {
		t.Fatalf("no-match copy missing: %q", tt.Texts())
	}
}
