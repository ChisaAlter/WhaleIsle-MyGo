package interaction

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/state"
	storeinteraction "whaleisle/internal/store/interaction"
	"whaleisle/internal/ui/i18n"
)

func TestApprovalActionsIgnoreCompositionKeys(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(prev) })
	pending := storeinteraction.Pending{EventID: "fixture", AgentID: "conversation", Event: storeinteraction.EventApproval, Title: "Read file"}
	for _, phase := range []string{"deny", "allow", "retry"} {
		t.Run(phase, func(t *testing.T) {
			p := pending
			label := i18n.T(i18n.KeyInteractionDeny)
			if phase == "allow" {
				label = i18n.T(i18n.KeyInteractionAllow)
			}
			if phase == "retry" {
				p.Error = state.FaultText("Failed")
				label = interactionLocaleText("decision.resend")
			}
			snap := storeinteraction.ViewState{Pending: []storeinteraction.Pending{p}}
			rec := &approvalDeliveryRecorder{CardStore: storeinteraction.New(), live: &snap}
			tt := ui.NewTester(func(c *ui.Context) {
				c.SetTheme(ui.DarkTheme())
				ui.Column(c).Fill().Children(func() { View(c, Model{Store: rec, Snapshot: snap, ThemeID: "deepseek.dark", SystemDark: true}) })
			}, 256, 370)
			for tabs := 0; tabs < 16 && (!tt.Focused(label) || tt.Focused(approvalCardFocusLabel(p))); tabs++ {
				tt.Key(0, ui.KeyTab)
			}
			if !tt.Focused(label) || tt.Focused(approvalCardFocusLabel(p)) {
				t.Fatalf("keyboard could not focus action %q", label)
			}
			tt.Compose("拼", 1)
			tt.Key(0, ui.KeySpace)
			tt.Key(0, ui.KeyEnter)
			tt.Compose("", 0)
			tt.Key(0, ui.KeyEnter)
			if rec.allow != 0 || rec.deny != 0 || rec.retried != "" {
				t.Fatalf("composition triggered action: allow=%d deny=%d retry=%q", rec.allow, rec.deny, rec.retried)
			}
			tt.Key(0, ui.KeyEnter)
			switch phase {
			case "allow":
				if rec.allow != 1 || rec.deny != 0 {
					t.Fatal("focused Allow did not activate once")
				}
			case "deny":
				if rec.deny != 1 || rec.allow != 0 {
					t.Fatal("focused Deny did not activate once")
				}
			case "retry":
				if rec.retried != p.EventID || rec.allow != 0 || rec.deny != 0 {
					t.Fatal("focused retry did not resend original decision")
				}
			}
		})
	}
}
