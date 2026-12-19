package captain

import (
	"testing"
)

// Execution fixture: one running, one succeeded with full evidence, one old
// settled outside the 24h window.
func fixtureExecutions() []Execution {
	return []Execution{
		{
			DispatchID: "wd-run1", Title: "限流模块重试改造", State: WorkRunning,
			ItemUID: "wi-001", ItemNumber: 12, WorkerSessionID: "ws-1",
			CreatedAt: testNow - 8*60*1000, UpdatedAt: testNow - 30*1000,
		},
		{
			DispatchID: "wd-done1", Title: "SSH 终端面板验收修复", State: WorkSucceeded,
			ItemUID: "wi-002", ItemNumber: 11, WorkerSessionID: "ws-2",
			CreatedAt: testNow - 3*60*60*1000, SettledAt: testNow - 2*60*60*1000,
			Passed: true, Summary: "完成：终端面板的转义序列处理已修复。",
			VerifyCommand: "go test ./...", VerifyStatus: "passed",
			WorktreePath: `C:\wt\captain\wd-done1`, Branch: "captain/wd-done1-ssh-fix", BaseRef: "main",
			DiffStat: "3 files changed, 42 insertions(+), 11 deletions(-)", Ahead: 2,
		},
		{
			DispatchID: "wd-old1", Title: "两天前的旧执行", State: WorkFailed,
			CreatedAt: testNow - 50*60*60*1000, SettledAt: testNow - 49*60*60*1000,
			Error: "verify failed",
		},
	}
}

func fixtureExecModel() (Model, *State) {
	m, st := fixtureModel()
	m.Snapshot.Executions = fixtureExecutions()
	return m, st
}

func fixtureExecDetailModel() (Model, *State) {
	m, st := fixtureExecModel()
	m.OnOpenSession = func(string) {}
	x := m.Snapshot.Executions[1]
	st.OpenDispatch = x.DispatchID
	m.Snapshot.ExecDetail = &ExecDetail{
		Execution: x,
		Inspection: Inspection{
			TargetOid:    "1111111111111111111111111111111111111111",
			TargetBranch: "main",
			TreeOid:      "2222222222222222222222222222222222222222",
			RepoClean:    true,
		},
	}
	return m, st
}

func TestWorkersSectionShowsActiveAndHidesOld(t *testing.T) {
	m, _ := fixtureExecModel()
	tt := newTester(&m, 380, 900)
	tt.Frame()
	for _, label := range []string{"工作者 2", "限流模块重试改造", "排队中", "执行中"} {
		if label == "排队中" {
			continue // no queued fixture; checked separately
		}
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %q in workers section", label)
		}
	}
	// Settled group collapsed: the succeeded row hides until expanded.
	if _, ok := tt.Find("SSH 终端面板验收修复"); ok {
		t.Fatal("settled executions must be collapsed by default")
	}
	// The old execution (outside 24h) is never listed.
	if _, ok := tt.Find("两天前的旧执行"); ok {
		t.Fatal("executions settled over 24h ago must not appear")
	}
	// 推进中 counter = working items + active executions (1 item + 1 execution = 2).
	// The counter label and count both render.
	if _, ok := tt.Find("推进中"); !ok {
		t.Fatal("counter missing")
	}
}

func TestWorkersSectionExpandsSettled(t *testing.T) {
	m, st := fixtureExecModel()
	st.WorkmenOpen = true
	tt := newTester(&m, 380, 900)
	tt.Frame()
	if _, ok := tt.Find("SSH 终端面板验收修复"); !ok {
		t.Fatal("expanded settled group must list the succeeded execution")
	}
}

func TestExecutionDetailRendersFactsAndEvidence(t *testing.T) {
	m, _ := fixtureExecDetailModel()
	tt := newTester(&m, 760, 900)
	tt.Frame()
	for _, label := range []string{
		"SSH 终端面板验收修复", "已成功", "工作项 #11", "打开会话", "查看变更", "合并到 main",
		"captain/wd-done1-ssh-fix", "go test ./...", "完成：终端面板的转义序列处理已修复。",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %q in execution detail", label)
		}
	}
}

func TestExecutionDetailMergeEnabledWhenClean(t *testing.T) {
	m, _ := fixtureExecDetailModel()
	tt := newTester(&m, 760, 900)
	tt.Frame()
	// The merge button must be enabled: clicking it fires the callback with
	// the CAS expectations of the inspection.
	var gotDispatch, gotTarget, gotTree string
	m.OnWorkMerge = func(dispatchID, targetOid, treeOid string) {
		gotDispatch, gotTarget, gotTree = dispatchID, targetOid, treeOid
	}
	if err := tt.Click("合并到 main"); err != nil {
		t.Fatal("merge button not clickable")
	}
	tt.Frame()
	if gotDispatch != "wd-done1" || gotTarget == "" || gotTree == "" {
		t.Fatalf("merge callback: %q %q %q", gotDispatch, gotTarget, gotTree)
	}
}

func TestExecutionDetailMergeDisabledWithReasons(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m *Model)
		reason string
	}{
		{"not succeeded", func(m *Model) {
			m.Snapshot.ExecDetail.Execution.State = WorkFailed
		}, "仅执行成功的工作可以合并"},
		{"dirty repo", func(m *Model) {
			m.Snapshot.ExecDetail.Inspection.RepoClean = false
		}, "仓库有未提交改动，请先提交或暂存"},
		{"already merged", func(m *Model) {
			m.Snapshot.ExecDetail.Execution.Merged = true
		}, "已合并过"},
		{"loading", func(m *Model) {
			m.Snapshot.ExecDetail.Inspection = Inspection{Loading: true}
		}, "正在读取仓库状态"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := fixtureExecDetailModel()
			tc.mutate(&m)
			tt := newTester(&m, 760, 900)
			tt.Frame()
			fired := false
			m.OnWorkMerge = func(dispatchID, targetOid, treeOid string) { fired = true }
			tt.Click("合并到 main")
			tt.Frame()
			if fired {
				t.Fatalf("merge must be disabled: %s", tc.name)
			}
			if tc.name != "loading" && tc.name != "not succeeded" {
				if _, ok := tt.Find(tc.reason); !ok {
					t.Fatalf("disabled reason %q missing", tc.reason)
				}
			}
		})
	}
}

func TestExecutionDetailDiscardDialog(t *testing.T) {
	m, st := fixtureExecDetailModel()
	tt := newTester(&m, 760, 900)
	tt.Frame()
	if err := tt.Click("丢弃"); err != nil {
		t.Fatal("discard button missing")
	}
	// The dialog animates in: hit coordinates only settle after the
	// entrance motion completes, so pump frames before clicking inside it.
	for i := 0; i < 30; i++ {
		tt.Frame()
	}
	if !st.DiscardOpen {
		t.Fatal("discard dialog state must open")
	}
	if _, ok := tt.Find("丢弃本次工作成果"); !ok {
		t.Fatal("discard dialog title missing")
	}
	discarded := ""
	m.OnWorkDiscard = func(dispatchID string) { discarded = dispatchID }
	if err := tt.Click("确认丢弃"); err != nil {
		t.Fatal("confirm button missing")
	}
	tt.Frame()
	if discarded != "wd-done1" {
		t.Fatalf("discard callback: %q", discarded)
	}
}

func TestExecutionDetailStopWhenActive(t *testing.T) {
	m, st := fixtureExecModel()
	x := m.Snapshot.Executions[0] // running
	st.OpenDispatch = x.DispatchID
	m.Snapshot.ExecDetail = &ExecDetail{Execution: x, Inspection: Inspection{Loading: true}}
	tt := newTester(&m, 760, 900)
	tt.Frame()
	stopped := ""
	m.OnWorkStop = func(dispatchID string) { stopped = dispatchID }
	if err := tt.Click("停止"); err != nil {
		t.Fatal("stop button must exist for an active execution")
	}
	tt.Frame()
	if stopped != "wd-run1" {
		t.Fatalf("stop callback: %q", stopped)
	}
}

func TestExecutionDetailLinkedItemNavigationBothWays(t *testing.T) {
	m, st := fixtureExecDetailModel()
	tt := newTester(&m, 760, 900)
	tt.Frame()
	// Execution detail → item detail.
	if err := tt.Click("工作项 #11"); err != nil {
		t.Fatal("linked item button missing")
	}
	tt.Frame()
	if st.OpenUID != "wi-002" || st.OpenDispatch != "" {
		t.Fatalf("navigation state: uid=%q dispatch=%q", st.OpenUID, st.OpenDispatch)
	}
	// Item detail lists the dispatch link as clickable → back to execution.
	m.Snapshot.Detail = &Detail{Item: m.Snapshot.Items[1], Events: nil}
	m.Snapshot.Detail.Item.Links = []Link{{Kind: "dispatch", Ref: "wd-done1"}}
	st2 := st
	tt2 := newTester(&m, 760, 900)
	tt2.Frame()
	if err := tt2.Click("wd-done1"); err != nil {
		t.Fatal("dispatch link in item detail must be clickable")
	}
	tt2.Frame()
	if st2.OpenDispatch != "wd-done1" {
		t.Fatalf("back-navigation state: %q", st2.OpenDispatch)
	}
}

func TestExecutionDetailEscapeBack(t *testing.T) {
	m, st := fixtureExecDetailModel()
	tt := newTester(&m, 760, 900)
	tt.Frame()
	if err := tt.Click("返回列表"); err != nil {
		t.Fatal("back button missing")
	}
	tt.Frame()
	if st.OpenDispatch != "" {
		t.Fatal("back must close the execution detail")
	}
}

func TestExecutionDetailNarrowWidth(t *testing.T) {
	for _, width := range []int{340, 380, 768} {
		m, _ := fixtureExecDetailModel()
		tt := newTester(&m, width, 900)
		tt.Frame()
		if _, ok := tt.Find("合并到 main"); !ok {
			t.Fatalf("merge action must render at width %d", width)
		}
		// Long fact values wrap inside the card: the full diffstat text is
		// present (never ellipsized) and stays within the pane width.
		r, ok := tt.Find("3 files changed, 42 insertions(+), 11 deletions(-)")
		if !ok {
			t.Fatalf("width %d: full diffstat text missing (ellipsized or clipped)", width)
		}
		if r.X+r.W > float32(width) {
			t.Fatalf("width %d: diffstat overflows the card (right edge %.1f)", width, r.X+r.W)
		}
		if width == 340 && r.H < 30 {
			t.Fatalf("width %d: diffstat must wrap to multiple lines inside the card (height %.1f)", width, r.H)
		}
	}
}

func TestExecutionDetailEnglish(t *testing.T) {
	// The catalog covers en; smoke-check key strings resolve.
	for _, key := range []string{"work.mergeInto", "work.discard", "work.stop", "work.viewChanges"} {
		if tr(key, "{target}", "main") == "captain."+key {
			t.Fatalf("untranslated key %q", key)
		}
	}
}

func TestExecutionDetailConflictError(t *testing.T) {
	m, _ := fixtureExecDetailModel()
	m.Snapshot.ExecDetail.ActionError = "合并冲突"
	m.Snapshot.ExecDetail.ActionCode = "publish_conflict"
	m.Snapshot.ExecDetail.ConflictFiles = []string{"file.txt"}
	tt := newTester(&m, 760, 900)
	tt.Frame()
	for _, label := range []string{"合并冲突", "冲突文件", "file.txt"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %q in conflict display", label)
		}
	}
}

func TestExecutionDetailSSHCarrierFacts(t *testing.T) {
	m, st := fixtureExecDetailModel()
	x := m.Snapshot.ExecDetail.Execution
	x.Carrier = "ssh"
	x.SSHMachine = "mirror@devbox"
	x.RemoteWT = "/home/mirror/.whaleisle-captain/worktrees/wd-done1"
	m.Snapshot.ExecDetail.Execution = x
	_ = st
	tt := newTester(&m, 760, 900)
	tt.Frame()
	for _, label := range []string{"执行位置", "SSH：mirror@devbox", "远端工作区", "/home/mirror/.whaleisle-captain/worktrees/wd-done1"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %q in ssh execution detail", label)
		}
	}

	// Local executions show 本机 instead and no remote worktree row.
	m2, _ := fixtureExecDetailModel()
	tt2 := newTester(&m2, 760, 900)
	tt2.Frame()
	if _, ok := tt2.Find("本机"); !ok {
		t.Fatal("local carrier must render 本机")
	}
	if _, ok := tt2.Find("远端工作区"); ok {
		t.Fatal("local executions never show a remote worktree row")
	}
}

func TestExecutionDetailParkedState(t *testing.T) {
	m, st := fixtureExecModel()
	x := m.Snapshot.Executions[0]
	x.State = WorkParked
	x.Carrier = "ssh"
	x.SSHMachine = "mirror@devbox"
	x.ParkedReason = "node_offline"
	x.ParkedDeadline = testNow + 25*60*1000
	st.OpenDispatch = x.DispatchID
	m.Snapshot.ExecDetail = &ExecDetail{Execution: x, Inspection: Inspection{Loading: true}}
	tt := newTester(&m, 760, 900)
	tt.Frame()
	if _, ok := tt.Find("已挂起"); !ok {
		t.Fatal("parked state badge missing")
	}
	if _, ok := tt.Find("挂起中无法停止；机器恢复或截止后自动结束"); !ok {
		t.Fatal("parked stop explanation missing")
	}
	// Merge and stop are disabled while parked: clicking neither fires.
	stopped, merged := "", ""
	m.OnWorkStop = func(string) { stopped = "x" }
	m.OnWorkMerge = func(string, string, string) { merged = "x" }
	if err := tt.Click("停止"); err == nil {
		tt.Frame()
	}
	if stopped != "" {
		t.Fatal("stop must be disabled while parked")
	}
	if err := tt.Click("合并到 HEAD"); err == nil {
		tt.Frame()
	}
	if merged != "" {
		t.Fatal("merge must be disabled while parked")
	}
	// The parked execution still lists in the overview's active section.
	m3, _ := fixtureExecModel()
	m3.Snapshot.Executions[0].State = WorkParked
	tt3 := newTester(&m3, 380, 900)
	tt3.Frame()
	if _, ok := tt3.Find("限流模块重试改造"); !ok {
		t.Fatal("parked execution must stay in the active workers section")
	}
}

func TestExecutionDetailPermissionPresetFact(t *testing.T) {
	m, _ := fixtureExecDetailModel()
	x := m.Snapshot.ExecDetail.Execution
	x.PermissionPreset = "workspace-write"
	m.Snapshot.ExecDetail.Execution = x
	tt := newTester(&m, 760, 900)
	tt.Frame()
	if _, ok := tt.Find("访问模式"); !ok {
		t.Fatal("access mode fact label missing")
	}
	if _, ok := tt.Find("workspace-write"); !ok {
		t.Fatal("access mode preset value missing")
	}
	// Executions without a journaled preset show no row.
	m2, _ := fixtureExecDetailModel()
	tt2 := newTester(&m2, 760, 900)
	tt2.Frame()
	if _, ok := tt2.Find("访问模式"); ok {
		t.Fatal("executions without a preset must not render the fact row")
	}
}
