package chat

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh/events"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestTrajectoryParityLocalesAndViews(t *testing.T) {
	defer i18n.SetLocale(i18n.Locale())

	start, first, end := 1000.0, 1200.0, 2000.0
	turn1, step1 := 1.0, 1.0
	resSeq := 2.0
	usageJSON := json.RawMessage(`{"inputTokens":120,"outputTokens":80,"reasoningTokens":45,"totalTokens":245}`)

	snap := session.ViewState{
		SelectedID: "s-traj",
		Messages: []session.Message{
			{
				ID:               "u1",
				Seq:              1,
				Role:             "user",
				Kind:             session.MessageKindText,
				Body:             "Analyze image",
				ConversationTurn: &turn1,
				ImageRef:         "attachment:img-1",
			},
			{
				ID:               "a1",
				Seq:              2,
				Role:             "assistant",
				Kind:             session.MessageKindText,
				Body:             "Done analyzing",
				ConversationTurn: &turn1,
				ConversationStep: &step1,
				TrajectoryTime: &session.TrajectoryTiming{
					OperationID:  "assistant:a1",
					StartedAt:    &start,
					FirstTokenAt: &first,
					CompletedAt:  &end,
					Closed:       true,
				},
			},
			{
				ID:               "err1",
				Seq:              3,
				Role:             "assistant",
				Kind:             session.MessageKindTool,
				EventType:        "tool/error",
				Body:             "Tool execution failed: timeout",
				ConversationTurn: &turn1,
				ConversationStep: &step1,
				Tool: &session.ToolCallView{
					CallID: "c1",
					Name:   "bash",
					State:  "failed",
				},
			},
		},
		TrajectoryRequests: []session.TrajectoryRequest{
			{
				ID:          "req-1",
				StartSeq:    2,
				ResultSeq:   &resSeq,
				Purpose:     "chat",
				Status:      "completed",
				StartedAt:   &start,
				CompletedAt: &end,
				Usage:       usageJSON,
			},
		},
	}

	for _, tc := range []struct {
		locale         string
		wantTimeline   string
		wantTotalDur   string
		wantGeneration string
		wantTTFTDec    string
		wantOptionsTab string
		wantOptionsMsg string
		wantUsageTab   string
		wantReasoning  string
		wantError      string
		wantAttach     string
		wantImageIdx   string
	}{
		{
			locale:         i18n.LocaleZH,
			wantTimeline:   "输入",
			wantTotalDur:   "总时长",
			wantGeneration: "生成",
			wantTTFTDec:    "首 token 200 ms · 解码 800 ms",
			wantOptionsTab: "选项",
			wantOptionsMsg: "未记录选项",
			wantUsageTab:   "用量",
			wantReasoning:  "推理: 45 tok",
			wantError:      "错误",
			wantAttach:     "附件",
			wantImageIdx:   "图片 1",
		},
		{
			locale:         i18n.LocaleEN,
			wantTimeline:   "Input",
			wantTotalDur:   "Total Duration",
			wantGeneration: "Generation",
			wantTTFTDec:    "TTFT 200 ms · Decoding 800 ms",
			wantOptionsTab: "Options",
			wantOptionsMsg: "Options not recorded",
			wantUsageTab:   "Usage",
			wantReasoning:  "Reasoning: 45 tok",
			wantError:      "Error",
			wantAttach:     "Attachments",
			wantImageIdx:   "Image 1",
		},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			i18n.SetLocale(tc.locale)
			selected := "a1"
			tab := "timing"
			var list ui.ListState

			tt := ui.NewTester(func(c *ui.Context) {
				TrajectoryView(c, TrajectoryModel{
					Snapshot:   snap,
					PaneWidth:  980,
					SelectedID: &selected,
					DetailTab:  &tab,
					List:       &list,
				})
			}, 980, 640)

			texts := strings.Join(tt.Texts(), "\n")
			for _, want := range []string{tc.wantTimeline, tc.wantTotalDur, tc.wantGeneration, tc.wantTTFTDec, tc.wantOptionsTab} {
				if !strings.Contains(texts, want) {
					t.Fatalf("locale %s timing view missing %q in:\n%s", tc.locale, want, texts)
				}
			}

			// Switch to Options tab.
			tab = "options"
			tt.Frame()
			texts = strings.Join(tt.Texts(), "\n")
			if !strings.Contains(texts, tc.wantOptionsMsg) {
				t.Fatalf("locale %s options tab missing %q in:\n%s", tc.locale, tc.wantOptionsMsg, texts)
			}

			// Select request row and switch to Usage tab.
			selected = "request:req-1"
			tab = "usage"
			tt.Frame()
			texts = strings.Join(tt.Texts(), "\n")
			for _, want := range []string{tc.wantUsageTab, tc.wantReasoning} {
				if !strings.Contains(texts, want) {
					t.Fatalf("locale %s usage tab missing %q in:\n%s", tc.locale, want, texts)
				}
			}

			// Select error tool row in overview tab.
			selected = "err1"
			tab = "overview"
			tt.Frame()
			texts = strings.Join(tt.Texts(), "\n")
			if !strings.Contains(texts, tc.wantError) {
				t.Fatalf("locale %s error overview missing %q in:\n%s", tc.locale, tc.wantError, texts)
			}

			// Select user message with image attachment in overview tab.
			selected = "u1"
			tab = "overview"
			tt.Frame()
			texts = strings.Join(tt.Texts(), "\n")
			for _, want := range []string{tc.wantAttach, tc.wantImageIdx} {
				if !strings.Contains(texts, want) {
					t.Fatalf("locale %s attachment overview missing %q in:\n%s", tc.locale, want, texts)
				}
			}

			// Verify buttons have CursorPointer.
			for _, it := range tt.Interactives() {
				if !slices.Contains(it.Kinds, "click") || slices.Contains(it.Kinds, "text") || it.Role == ui.RoleSplitter {
					continue
				}
				if it.Label == "" {
					continue
				}
				if it.Cursor != ui.CursorPointer {
					t.Fatalf("locale %s button %q cursor = %v, want CursorPointer", tc.locale, it.Label, it.Cursor)
				}
			}
		})
	}
}

func TestTrajectoryTurnFoldSummaryAndCombinedHistoryDiffLocales(t *testing.T) {
	defer i18n.SetLocale(i18n.Locale())

	turn1, step1 := 1.0, 1.0
	toolRead := events.RequestHeaderDataHeaderToolsItem{Name: "read", Description: "read files", Parameters: map[string]any{"type": "object"}}
	toolBash := events.RequestHeaderDataHeaderToolsItem{Name: "bash", Description: "run shell", Parameters: map[string]any{"type": "object"}}

	snap := session.ViewState{
		SelectedID: "traj-turn-diff-parity",
		Messages: []session.Message{
			{ID: "sp1", Seq: 1, Kind: session.MessageKindSystemPrompt, Body: "Initial policy"},
			{ID: "u1", Seq: 3, Role: "user", Kind: session.MessageKindText, Body: "Investigate test failure", ConversationTurn: &turn1},
			{ID: "a1", Seq: 4, Role: "assistant", Kind: session.MessageKindText, Body: "Checking logs now", ConversationTurn: &turn1, ConversationStep: &step1},
			{ID: "t1", Seq: 5, Role: "assistant", Kind: session.MessageKindTool, EventType: "tool/call", Body: "read", Args: `{"path":"test.log"}`, Raw: []byte(`{"type":"tool/call","data":{"callId":"c1","name":"read"}}`), ConversationTurn: &turn1, ConversationStep: &step1},
			{ID: "sp2", Seq: 6, Kind: session.MessageKindSystemPrompt, EventType: "system-prompt-update", Body: "Updated policy with bash", ConversationTurn: &turn1},
			{ID: "t2", Seq: 8, Role: "assistant", Kind: session.MessageKindTool, EventType: "tool/call", Body: "bash", Args: `{"cmd":"go test"}`, Raw: []byte(`{"type":"tool/call","data":{"callId":"c2","name":"bash"}}`), ConversationTurn: &turn1, ConversationStep: &step1},
		},
		TrajectoryRequestHeaders: []session.TrajectoryRequestHeader{
			{Seq: 2, Header: session.RequestInspectionHeader{Tools: []events.RequestHeaderDataHeaderToolsItem{toolRead}}},
			{Seq: 7, Header: session.RequestInspectionHeader{Tools: []events.RequestHeaderDataHeaderToolsItem{toolRead, toolBash}}},
		},
	}

	for _, tc := range []struct {
		locale       string
		wantSummary  string
		wantPrompt   string
		wantTools    string
		wantCopyHdr1 string
		wantCopyHdr2 string
	}{
		{
			locale:       i18n.LocaleZH,
			wantSummary:  "1 个步骤 · 2 个工具调用",
			wantPrompt:   "系统提示词",
			wantTools:    "工具",
			wantCopyHdr1: "--- 系统提示词 ---",
			wantCopyHdr2: "--- 工具 ---",
		},
		{
			locale:       i18n.LocaleEN,
			wantSummary:  "1 step · 2 tool calls",
			wantPrompt:   "System Prompt",
			wantTools:    "Tools",
			wantCopyHdr1: "--- System Prompt ---",
			wantCopyHdr2: "--- Tools ---",
		},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			i18n.SetLocale(tc.locale)
			selected := ""
			tab := "overview"
			turnsFold := true
			callsFold := false
			copied := ""
			var list ui.ListState

			tt := ui.NewTester(func(c *ui.Context) {
				TrajectoryView(c, TrajectoryModel{
					Snapshot:       snap,
					PaneWidth:      1100,
					SelectedID:     &selected,
					DetailTab:      &tab,
					TurnsCollapsed: &turnsFold,
					CallsCollapsed: &callsFold,
					List:           &list,
					OnCopyDetail:   func(v string) { copied = v },
				})
			}, 1100, 720)

			// Collapsed turn displays user prompt preview + localized hidden step/tool summary.
			texts := strings.Join(tt.Texts(), "\n")
			if !strings.Contains(texts, "Investigate test failure") || !strings.Contains(texts, tc.wantSummary) {
				t.Fatalf("locale %s collapsed turn missing prompt or summary %q in:\n%s", tc.locale, tc.wantSummary, texts)
			}
			if _, ok := tt.Find(trajectoryText("轨迹行 ", "Trajectory row ") + "a1"); ok {
				t.Fatalf("locale %s child row a1 should be hidden while turn is folded", tc.locale)
			}

			// Clicking the turn disclosure control restores child rows in place.
			if err := tt.Click(trajectoryText("折叠轨迹 ", "Fold trajectory ") + "u1"); err != nil {
				t.Fatal(err)
			}
			if _, ok := tt.Find(trajectoryText("轨迹行 ", "Trajectory row ") + "a1"); !ok {
				t.Fatalf("locale %s clicking turn fold did not restore child row a1", tc.locale)
			}

			// Opening History diff on t2 (Seq 8) renders both System Prompt and Tools diff sections.
			selected = "t2"
			tab = "history-diff"
			tt.Frame()
			texts = strings.Join(tt.Texts(), "\n")
			for _, want := range []string{tc.wantPrompt, tc.wantTools, "Initial policy", "Updated policy with bash", "bash"} {
				if !strings.Contains(texts, want) {
					t.Fatalf("locale %s combined history-diff missing %q in:\n%s", tc.locale, want, texts)
				}
			}

			// Copy sends complete combined patch to OnCopyDetail.
			if err := tt.Click(i18n.T(i18n.KeyTrajCopy)); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{tc.wantCopyHdr1, tc.wantCopyHdr2, "Initial policy", "Updated policy with bash", "bash"} {
				if !strings.Contains(copied, want) {
					t.Fatalf("locale %s copied patch missing %q:\n%s", tc.locale, want, copied)
				}
			}
		})
	}
}
