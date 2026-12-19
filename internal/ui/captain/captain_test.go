package captain

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/i18n"
)

const testNow = 1760000000000 // fixed frame clock for deterministic relative times

func fixtureItems() []Item {
	return []Item{
		{
			UID: "wi-001", Number: 12, Title: "限流重试策略调整方案拍板", Status: StatusNeedsYou,
			AssigneeKind: "owner", Revision: 3, UpdatedAt: testNow - 26*60*1000,
			DoneMeans:   "选定重试策略并写入限流模块。",
			Description: "巡检发现限流模块在 429 响应下退避策略过于激进。",
			Links:       []Link{{Kind: "pr", Ref: "wisle-api#112 限流模块现状"}},
			Ask: &Ask{
				Prompt: "wisle-api 限流模块在 429 下的重试策略，采用哪种方案？",
				Options: []AskOption{
					{Label: "指数退避 + 熔断", Detail: "Retry-After 优先；连续 3 次 429 熔断 30s。"},
					{Label: "固定间隔 + 抖动", Detail: "实现最简单，但高峰期可能雪崩。"},
				},
			},
		},
		{
			UID: "wi-002", Number: 11, Title: "SSH 终端面板验收", Status: StatusWorking,
			AssigneeKind: "bot", Revision: 1, UpdatedAt: testNow - 50*60*1000,
		},
		{
			UID: "wi-004", Number: 9, Title: "等待 CI 绿色后合并 DX-02", Status: StatusWaiting,
			AssigneeKind: "bot", Revision: 2, UpdatedAt: testNow - 3*60*60*1000,
			WaitNote: "DX-02 命令块 PR 的 Linux CI", WaitUntil: testNow + 5*60*60*1000,
		},
		{
			UID: "wi-005", Number: 8, Title: "发布 v0.3.18 版本", Status: StatusPlanned,
			AssigneeKind: "bot", Revision: 1, UpdatedAt: testNow - 2*24*60*60*1000,
			Prerequisites:     []string{"wi-002"},
			OpenPrerequisites: []string{"#11 SSH 终端面板验收"},
			DoneMeans:         "全端版本号同步、tag 与 GitHub Release 完成。",
		},
		{
			UID: "wi-006", Number: 7, Title: "令牌桶限流与重试头审查", Status: StatusDone,
			AssigneeKind: "bot", Revision: 4, UpdatedAt: testNow - 2*60*60*1000, ClosedAt: testNow - 2*60*60*1000,
		},
	}
}

func fixtureModel() (Model, *State) {
	st := &State{}
	bot := Bot{ID: "bot-jingyu", Name: "鲸鱼娘", SessionID: "sess-1", Detail: "空闲"}
	items := fixtureItems()
	m := Model{
		Snapshot: Snapshot{
			Loaded: true,
			Bots:   []Bot{bot, {ID: "bot-review", Name: "代码审计员", SessionID: "sess-2"}},
			Bot:    &bot,
			Items:  items,
		},
		State: st,
		Now:   testNow,
	}
	return m, st
}

func render(tt *ui.Tester, m Model) {
	// The tester's closure captures m; frames re-render it.
}

func newTester(m *Model, w, h int) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		th := *c.Theme()
		th.Dark = m.SystemDark
		c.SetTheme(&th)
		ui.Box(c).Fill().Children(func() {
			View(c, *m)
		})
	}, w, h)
}

func TestOverviewRendersGroupsAndCounters(t *testing.T) {
	m, _ := fixtureModel()
	tt := newTester(&m, 380, 900)
	tt.Frame()
	for _, label := range []string{"有 1 项需要你拍板", "推进中", "自动搞定", "唯独这些需拍板", "限流重试策略调整方案拍板", "SSH 终端面板验收", "发布 v0.3.18 版本"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %q in overview", label)
		}
	}
	// done/canceled collapse by default: rows hidden, headers visible.
	if _, ok := tt.Find("令牌桶限流与重试头审查"); ok {
		t.Fatal("done item should be collapsed by default")
	}
}

func TestAllFineStatusCard(t *testing.T) {
	m, _ := fixtureModel()
	var open []Item
	for _, it := range m.Snapshot.Items {
		if it.Status != StatusNeedsYou {
			open = append(open, it)
		}
	}
	m.Snapshot.Items = open
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if _, ok := tt.Find("当前一切顺利"); !ok {
		t.Fatal("missing all-fine status card")
	}
}

func TestCounterFilterNarrowsGroups(t *testing.T) {
	m, _ := fixtureModel()
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("唯独这些需拍板"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("限流重试策略调整方案拍板"); !ok {
		t.Fatal("needs item should stay visible under the needs filter")
	}
	if _, ok := tt.Find("SSH 终端面板验收"); ok {
		t.Fatal("working item should hide under the needs filter")
	}
}

func TestOpenDetailAndBack(t *testing.T) {
	m, st := fixtureModel()
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("SSH 终端面板验收"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.OpenUID != "wi-002" {
		t.Fatalf("OpenUID = %q", st.OpenUID)
	}
	// The shell supplies the detail for the open uid; simulate it.
	for _, it := range m.Snapshot.Items {
		if it.UID == st.OpenUID {
			m.Snapshot.Detail = &Detail{Item: it, Events: []Event{{Kind: "made", Actor: "bot", Text: "创建了工作项", At: testNow - 24*60*60*1000}}}
		}
	}
	tt.Frame()
	if _, ok := tt.Find("返回列表"); !ok {
		t.Fatal("missing back button in detail")
	}
	if err := tt.Click("返回列表"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.OpenUID != "" {
		t.Fatal("back did not close the detail")
	}
}

func detailModel(t *testing.T, uid string) (Model, *State) {
	m, st := fixtureModel()
	st.OpenUID = uid
	for _, it := range m.Snapshot.Items {
		if it.UID == uid {
			m.Snapshot.Detail = &Detail{Item: it, Events: []Event{
				{Kind: "made", Actor: "bot", Text: "创建了工作项", At: testNow - 24*60*60*1000},
				{Kind: "status", Actor: "bot", Text: "状态变更为 等待跟进", At: testNow - 3*60*60*1000},
			}}
		}
	}
	if m.Snapshot.Detail == nil {
		t.Fatalf("no fixture item %s", uid)
	}
	return m, st
}

func TestDetailAcceptDisabledByWait(t *testing.T) {
	m, _ := detailModel(t, "wi-004")
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if _, ok := tt.Find("暂无法验收：等待期未结束（" + clockTime(m.Snapshot.Detail.Item.WaitUntil) + " 前需跟进）"); !ok {
		t.Fatal("missing wait-blocked accept reason")
	}
	accepted := false
	m.OnAccept = func(string, int) { accepted = true }
	// The disabled accept button must not invoke the callback.
	if err := tt.Click("验收通过"); err == nil {
		tt.Frame()
		if accepted {
			t.Fatal("disabled accept fired the callback")
		}
	}
}

func TestDetailAcceptDisabledByPrerequisite(t *testing.T) {
	m, _ := detailModel(t, "wi-005")
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if _, ok := tt.Find("暂无法验收：前置工作项 #11 SSH 终端面板验收 仍未完成"); !ok {
		t.Fatal("missing prerequisite-blocked accept reason")
	}
	if _, ok := tt.Find("前置工作项 1"); !ok {
		t.Fatal("missing prerequisites section")
	}
}

func TestDetailAcceptEnabled(t *testing.T) {
	m, _ := detailModel(t, "wi-002")
	accepted := false
	m.OnAccept = func(uid string, rev int) { accepted = true }
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("验收通过"); err != nil {
		t.Fatal(err)
	}
	if !accepted {
		t.Fatal("enabled accept did not fire")
	}
}

func TestAnswerQuestionPostsComment(t *testing.T) {
	m, _ := detailModel(t, "wi-001")
	var gotUID, gotText string
	m.OnComment = func(uid string, rev int, text string) { gotUID, gotText = uid, text }
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("指数退避 + 熔断"); err != nil {
		t.Fatal(err)
	}
	if gotUID != "wi-001" || gotText != "指数退避 + 熔断" {
		t.Fatalf("answer = %q %q", gotUID, gotText)
	}
}

func TestCancelDialogRequiresReason(t *testing.T) {
	m, st := detailModel(t, "wi-002")
	canceled := false
	m.OnCancel = func(uid string, rev int, reason string) { canceled = true }
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("取消工作项"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !st.CancelOpen {
		t.Fatal("cancel dialog did not open")
	}
	if _, ok := tt.Find("取消原因（必填）"); !ok {
		t.Fatal("missing reason field")
	}
	// Confirm stays disabled while the reason is empty.
	if err := tt.Click("确认取消"); err == nil {
		tt.Frame()
		if canceled {
			t.Fatal("cancel fired without a reason")
		}
	}
}

func TestSnoozeMenuPresets(t *testing.T) {
	m, st := detailModel(t, "wi-002")
	var until int64
	m.OnSnooze = func(uid string, rev int, u int64) { until = u }
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("延后"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !st.SnoozeMenu {
		t.Fatal("snooze menu did not open")
	}
	if _, ok := tt.Find("明天 09:00"); !ok {
		t.Fatal("missing tomorrow preset")
	}
	if err := tt.Click("明天 09:00"); err != nil {
		t.Fatal(err)
	}
	if until <= testNow {
		t.Fatalf("snooze until %d is not in the future", until)
	}
}

func TestReassignMenuListsOtherBots(t *testing.T) {
	m, _ := detailModel(t, "wi-002")
	var toBot string
	m.OnReassign = func(uid string, rev int, bot string) { toBot = bot }
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("改派"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("代码审计员"); !ok {
		t.Fatal("missing other bot in reassign menu")
	}
	if err := tt.Click("代码审计员"); err != nil {
		t.Fatal(err)
	}
	if toBot != "bot-review" {
		t.Fatalf("reassign target = %q", toBot)
	}
}

func TestEscapeClosesDetail(t *testing.T) {
	m, st := fixtureModel()
	tt := newTester(&m, 380, 900)
	tt.Frame()
	// The real path: clicking a row opens the detail with focus inside the
	// pane; the scoped Escape shortcut applies while focus stays inside.
	if err := tt.Click("SSH 终端面板验收"); err != nil {
		t.Fatal(err)
	}
	for _, it := range m.Snapshot.Items {
		if it.UID == st.OpenUID {
			m.Snapshot.Detail = &Detail{Item: it}
		}
	}
	tt.Frame()
	if st.OpenUID == "" {
		t.Fatal("row click did not open the detail")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.OpenUID != "" {
		t.Fatal("Escape did not close the detail")
	}
}

func TestItemsTabFilterChips(t *testing.T) {
	m, st := fixtureModel()
	st.Tab = "items"
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("等待跟进"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("等待 CI 绿色后合并 DX-02"); !ok {
		t.Fatal("waiting item missing under its filter")
	}
	if _, ok := tt.Find("SSH 终端面板验收"); ok {
		t.Fatal("working item visible under the waiting filter")
	}
}

func TestServiceUnavailable(t *testing.T) {
	m, _ := fixtureModel()
	m.Snapshot.Loaded = false
	m.Snapshot.LoadError = "工作条目存储不可用。"
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if _, ok := tt.Find("工作条目服务尚未就绪。"); !ok {
		t.Fatal("missing not-loaded state")
	}
}

func TestNarrowAndRegularWidths(t *testing.T) {
	for _, w := range []int{340, 380, 768} {
		m, _ := fixtureModel()
		tt := newTester(&m, w, 900)
		tt.Frame()
		if _, ok := tt.Find("有 1 项需要你拍板"); !ok {
			t.Fatalf("width %d: overview did not render", w)
		}
		// The items tab must size to its label: the full text is present and
		// its box is at least the measured 4-glyph width, never ellipsized.
		r, ok := tt.Find("工作条目")
		if !ok {
			t.Fatalf("width %d: full items tab label missing", w)
		}
		if r.W < 50 {
			t.Fatalf("width %d: items tab label box %.1f too narrow for 工作条目 (ellipsized)", w, r.W)
		}
	}
}

func TestEnglishLocale(t *testing.T) {
	// The catalog falls back per key; switching the process locale is a
	// global, so this test only verifies the keys exist in both catalogs.
	for _, key := range []string{"captain.tab.overview", "captain.action.accept", "captain.blocked.wait"} {
		if !registeredBoth(key) {
			t.Fatalf("key %s not registered in both locales", key)
		}
	}
}

func registeredBoth(key string) bool { return i18n.Registered(key) }

func TestOverviewDecisionsSection(t *testing.T) {
	m, _ := fixtureModel()
	m.Snapshot.Decisions = []Decision{
		{Actor: "owner", Decision: "answered", Notes: "go with alpha", ItemNumber: 1, At: testNow - 5*60*1000},
		{Actor: "worker:wd-1", Decision: "verified", Evidence: "cmd=go test ./... exit=0 ok", ItemNumber: 2, At: testNow - 60*60*1000},
	}
	tt := newTester(&m, 380, 900)
	tt.Frame()
	for _, label := range []string{"决策记录 2", "你 · 已答复 #1", "go with alpha", "worker:wd-1 · 已验证 #2"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %q in decisions section", label)
		}
	}
	// Empty ledger hides the section entirely.
	m2, _ := fixtureModel()
	tt2 := newTester(&m2, 380, 900)
	tt2.Frame()
	if _, ok := tt2.Find("决策记录"); ok {
		t.Fatal("empty ledger must not render the section")
	}
}

func planApprovalModel(t *testing.T) (Model, *State) {
	t.Helper()
	m, st := fixtureModel()
	item := Item{
		UID: "wi-plan", Number: 21, Title: "批准计划：发布前检查", Status: StatusNeedsYou,
		AssigneeKind: "owner", Revision: 1, UpdatedAt: testNow - 5*60*1000,
		Description: "房间「crew」的机器人提交了执行计划（第 1 版）。",
		Links:       []Link{{Kind: "plan", Ref: "plan:rp-1"}},
	}
	m.Snapshot.Items = append(m.Snapshot.Items, item)
	st.OpenUID = item.UID
	m.Snapshot.Detail = &Detail{Item: item, Events: []Event{}}
	return m, st
}

func TestPlanApprovalItemShowsPlanActions(t *testing.T) {
	m, _ := planApprovalModel(t)
	approved := ""
	m.OnPlanApprove = func(uid string) { approved = uid }
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if _, ok := tt.Find("批准计划"); !ok {
		t.Fatal("missing 批准计划")
	}
	if _, ok := tt.Find("驳回"); !ok {
		t.Fatal("missing 驳回")
	}
	// The generic accept flow is replaced on approval items: accepting the
	// item directly would close the question without starting execution.
	if _, ok := tt.Find("验收通过"); ok {
		t.Fatal("generic accept visible on a plan approval item")
	}
	if err := tt.Click("批准计划"); err != nil {
		t.Fatal(err)
	}
	if approved != "wi-plan" {
		t.Fatalf("approve = %q", approved)
	}
}

func TestPlanRejectDialogRequiresReason(t *testing.T) {
	m, st := planApprovalModel(t)
	rejected := false
	m.OnPlanReject = func(uid, reason string) { rejected = true }
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if err := tt.Click("驳回"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !st.RejectOpen {
		t.Fatal("reject dialog did not open")
	}
	if _, ok := tt.Find("驳回原因（必填）"); !ok {
		t.Fatal("missing reason field")
	}
	if err := tt.Click("确认驳回"); err == nil {
		tt.Frame()
		if rejected {
			t.Fatal("reject fired without a reason")
		}
	}
}

func TestPlanStepItemKeepsGenericActions(t *testing.T) {
	// A step item (plan link with a step suffix, bot assignee) is ordinary
	// work: the plan buttons must not appear.
	m, _ := fixtureModel()
	item := Item{
		UID: "wi-step", Number: 22, Title: "write tests", Status: StatusNeedsYou,
		AssigneeKind: "owner", Revision: 1, UpdatedAt: testNow,
		Links: []Link{{Kind: "plan", Ref: "plan:rp-1/step-1"}},
	}
	m.Snapshot.Items = append(m.Snapshot.Items, item)
	m.Snapshot.Detail = &Detail{Item: item, Events: []Event{}}
	st := &State{OpenUID: item.UID}
	m.State = st
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if _, ok := tt.Find("批准计划"); ok {
		t.Fatal("plan buttons visible on a step item")
	}
}
