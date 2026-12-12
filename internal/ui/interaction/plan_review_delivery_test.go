package interaction

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/state"
	storeinteraction "whaleisle/internal/store/interaction"
	"whaleisle/internal/ui/i18n"
)

type planActionRecorder struct {
	CardStore
	approve, dismiss, retry int
}

func (r *planActionRecorder) ApprovePlanReview(string) { r.approve++ }
func (r *planActionRecorder) DismissPlanReview(string) { r.dismiss++ }
func (r *planActionRecorder) Retry(string)             { r.retry++ }

func TestPlanReviewDeliveryAndIME(t *testing.T) {
	before := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(before) })
	for _, loc := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		for _, phase := range []string{"waiting", "sending", "failed-known", "failed-unavailable", "refused", "discussion"} {
			t.Run(fmt.Sprintf("%s/%s", loc, phase), func(t *testing.T) {
				i18n.SetLocale(loc)
				p := storeinteraction.Pending{EventID: "review", AgentID: "fixture", Event: storeinteraction.EventUserQuestions}
				card := storeinteraction.QuestionCardView{PlanReview: &storeinteraction.PlanReview{Question: "Review fixture plan", Plan: "# Fixture heading", Approve: storeinteraction.PlanReviewOption{Label: "Fixture choice"}}}
				status := i18n.Pick("计划待审", "Plan review")
				switch phase {
				case "sending":
					p.Sending = true
					status = i18n.Pick("正在发送计划决定…", "Sending plan decision…")
				case "failed-known", "failed-unavailable":
					p.Error = state.FaultText(storeinteraction.QuestionDeliveryStopped)
					card.PlanReviewCanRetry = phase == "failed-known"
					status = i18n.Pick("未收到计划决定的回执", "Plan decision not confirmed")
				case "refused":
					p.Error = state.FaultText(storeinteraction.PlanReplyNoLongerAccepted)
					status = i18n.Pick("主机不再接受此计划的回复", "Host is no longer accepting a reply")
				case "discussion":
					p.CallID = "fixture-call"
					card.PlanReviewHidden = true
					status = i18n.Pick("已返回讨论", "Back to discussion")
				}
				rec := &planActionRecorder{CardStore: storeinteraction.New()}
				tt := ui.NewTester(func(c *ui.Context) {
					c.SetTheme(ui.DarkTheme())
					ui.Column(c).Fill().Children(func() {
						View(c, Model{Store: rec, ThemeID: "deepseek.dark", SystemDark: true, Snapshot: storeinteraction.ViewState{Pending: []storeinteraction.Pending{p}, QuestionCards: map[string]storeinteraction.QuestionCardView{p.EventID: card}}})
					})
				}, 260, 340)
				foundStatus := false
				for _, n := range tt.FlowSnapshot() {
					if n.Text == status && n.Role == ui.RoleStatus {
						foundStatus = true
					}
				}
				if !foundStatus {
					t.Fatalf("missing plan status %q in %v", status, tt.Texts())
				}
				approve := i18n.Pick("同意执行", "Approve")
				dismiss := i18n.Pick("要求修改", "Request changes")
				retry := i18n.Pick("重发上次决定", "Resend decision")
				for label, want := range map[string]bool{approve: phase == "waiting", dismiss: phase == "waiting", retry: phase == "failed-known"} {
					_, got := tt.Find(label)
					if got != want {
						t.Fatalf("%q presented=%v, want %v", label, got, want)
					}
				}
				if phase != "waiting" && phase != "failed-known" {
					return
				}
				action := approve
				if phase == "failed-known" {
					action = retry
				}
				for n := 0; n < 8 && !tt.Focused(action); n++ {
					tt.Key(0, ui.KeyTab)
				}
				if !tt.Focused(action) {
					t.Fatalf("no keyboard focus for %q", action)
				}
				tt.Compose("拼", 1)
				tt.Key(0, ui.KeySpace)
				tt.Key(0, ui.KeyEnter)
				tt.Compose("", 0)
				tt.Key(0, ui.KeyEnter)
				if rec.approve+rec.dismiss+rec.retry != 0 {
					t.Fatal("IME sent or dismissed a plan review")
				}
				tt.Key(0, ui.KeySpace)
				if phase == "waiting" && rec.approve != 1 || phase == "failed-known" && rec.retry != 1 || rec.dismiss != 0 {
					t.Fatal("ordinary activation did not invoke the focused plan action")
				}
			})
		}
	}
}
