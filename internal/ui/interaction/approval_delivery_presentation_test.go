package interaction

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/state"
	storeinteraction "whaleisle/internal/store/interaction"
	"whaleisle/internal/ui/i18n"
)

type approvalDeliveryRecorder struct {
	CardStore
	retried     string
	live        *storeinteraction.ViewState
	allow, deny int
}

func (r *approvalDeliveryRecorder) SnapshotForAgent(id string) storeinteraction.ViewState {
	if r.live != nil {
		return *r.live
	}
	return r.CardStore.SnapshotForAgent(id)
}
func (r *approvalDeliveryRecorder) ResolveAllow(string) { r.allow++ }
func (r *approvalDeliveryRecorder) ResolveDeny(string)  { r.deny++ }

func (r *approvalDeliveryRecorder) Retry(id string) { r.retried = id }

func TestStaleApprovalClickCannotChangePriorDecision(t *testing.T) {
	rendered := storeinteraction.Pending{Event: storeinteraction.EventApproval, EventID: "fixture-event", AgentID: "fixture-session", Title: "Read file"}
	for _, button := range []string{i18n.KeyInteractionAllow, i18n.KeyInteractionDeny} {
		live := rendered
		snap := storeinteraction.ViewState{Pending: []storeinteraction.Pending{rendered}}
		live.Error = state.FaultText("Synthetic failed delivery")
		failed := storeinteraction.ViewState{Pending: []storeinteraction.Pending{live}}
		rec := &approvalDeliveryRecorder{CardStore: storeinteraction.New(), live: &failed}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() { View(c, Model{Store: rec, Snapshot: snap}) })
		}, 520, 360)
		if err := tt.Click(i18n.T(button)); err != nil {
			t.Fatal(err)
		}
		if rec.allow != 0 || rec.deny != 0 {
			t.Fatalf("stale decision gesture invoked allow=%d deny=%d", rec.allow, rec.deny)
		}
	}
}

func TestApprovalDeliveryPresentation(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	for _, loc := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		i18n.SetLocale(loc)
		for _, viewport := range []struct {
			width int
			dark  bool
		}{{256, false}, {256, true}, {520, false}, {520, true}} {
			for _, phase := range []string{"waiting", "sending", "failed"} {
				t.Run(fmt.Sprintf("%s/%s/%d/dark=%v", loc, phase, viewport.width, viewport.dark), func(t *testing.T) {
					p := storeinteraction.Pending{EventID: "fixture-event", AgentID: "fixture-session", Event: storeinteraction.EventApproval, Title: "Read file"}
					rec := &approvalDeliveryRecorder{CardStore: storeinteraction.New()}
					label := i18n.T(i18n.KeyChatApprovalWaiting)
					switch phase {
					case "sending":
						p.Sending = true
						label = interactionLocaleText("decision.sending")
					case "failed":
						p.Error = state.FaultText(storeinteraction.QuestionDeliveryStopped)
						label = interactionLocaleText("decision.unconfirmed")
					}
					tt := ui.NewTester(func(c *ui.Context) {
						if viewport.dark {
							c.SetTheme(ui.DarkTheme())
						}
						ui.Column(c).Fill().Children(func() {
							View(c, Model{Store: rec, Snapshot: storeinteraction.ViewState{Pending: []storeinteraction.Pending{p}}, ThemeID: "deepseek", SystemDark: viewport.dark})
						})
					}, viewport.width, 360)
					foundStatus := false
					for _, node := range tt.FlowSnapshot() {
						if node.Text == label && node.Role == ui.RoleStatus && node.Rect.W > 0 && node.Rect.X+node.Rect.W <= float32(viewport.width) {
							foundStatus = true
						}
					}
					if !foundStatus {
						t.Fatalf("missing an in-bounds accessible status for %q", label)
					}
					for _, v := range []struct {
						text    string
						present bool
					}{
						{label, true},
						{interactionLocaleText("decision.interrupted"), phase == "failed"},
						{interactionLocaleText("delivery.stopped"), false},
						{i18n.T(i18n.KeyInteractionAllow), phase == "waiting"},
						{i18n.T(i18n.KeyInteractionDeny), phase == "waiting"},
						{interactionLocaleText("decision.resend"), phase == "failed"},
						{i18n.T(i18n.KeyInteractionContinue), false},
					} {
						if tt.HasText(v.text) != v.present {
							t.Fatalf("presence of %q: want %v, rendered %v", v.text, v.present, tt.Texts())
						}
					}
					if phase == "failed" {
						if err := tt.Click(interactionLocaleText("decision.resend")); err != nil {
							t.Fatal(err)
						}
						if rec.retried != p.EventID {
							t.Fatalf("retried %q, want original event", rec.retried)
						}
					}
				})
			}
		}
	}
}
