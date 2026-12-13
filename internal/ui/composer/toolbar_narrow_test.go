package composer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/state"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

// The InputBar keeps one toolbar row at every width: at the width the composer
// has beside an open right pane, the permission chip stays on the attach row
// and the model chip shrinks instead of sliding under the send button.
func TestComposerToolbarStaysOneRowWhenNarrow(t *testing.T) {
	m := permissionModelFixture()
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 400, 420)
	permission, ok := tt.Find(i18n.T(i18n.KeyComposerPermissionWorkspace))
	model, okModel := tt.Find(composerText("模型目录", "Model catalog"))
	send, okSend := tt.Find(i18n.T(i18n.KeyComposerSend))
	if !ok || !okModel || !okSend {
		t.Fatalf("toolbar seats missing: permission=%v model=%v send=%v", ok, okModel, okSend)
	}
	mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	if d := mid(permission) - mid(send); d > 4 || d < -4 {
		t.Fatalf("permission chip left the toolbar row: permission=%+v send=%+v", permission, send)
	}
	if d := mid(model) - mid(send); d > 4 || d < -4 {
		t.Fatalf("model chip left the toolbar row: model=%+v send=%+v", model, send)
	}
	if model.X+model.W > send.X {
		t.Fatalf("model chip runs under the send button: model=%+v send=%+v", model, send)
	}
	if permission.X+permission.W > model.X {
		t.Fatalf("permission chip overlaps the model chip: permission=%+v model=%+v", permission, model)
	}
}

// Without a catalog the model seat is a plain chip; it must shrink the same way.
func TestComposerToolbarSeatShrinksWithoutCatalog(t *testing.T) {
	m := permissionModelFixture()
	m.Snapshot.ModelLabels = nil
	m.Snapshot.SelectedModel = "ui-compare-fixture-with-a-long-route-name"
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 400, 420)
	model, okModel := tt.Find("ui-compare-fixture-with-a-long-route-name")
	send, okSend := tt.Find(i18n.T(i18n.KeyComposerSend))
	if !okModel || !okSend {
		t.Fatalf("toolbar seats missing: model=%v send=%v", okModel, okSend)
	}
	if model.X+model.W > send.X {
		t.Fatalf("model seat runs under the send button: model=%+v send=%+v", model, send)
	}
}

func TestComposerNarrowToolbarKeepsSendAndStopClickableUnderVoiceAndErrors(t *testing.T) {
	const width = 400
	mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }

	t.Run("simultaneous-voice-recording-plan-error-and-model-error-send", func(t *testing.T) {
		m := permissionModelFixture()
		draft := "hello"
		m.Draft = &draft
		m.State = NewDraftState(draft)
		m.Voice.Phase = "recording"
		m.Voice.Level = 0.6
		m.Voice.Message = "Microphone capture warning with a very long diagnostic message that should ellipsize"
		m.OnStopVoice = func() {}
		m.OnCancelVoice = func() {}
		m.Snapshot.PlanModeControl = session.PlanModeControl{
			Present:   true,
			Effective: true,
			Error:     "Plan mode exit failed because the host rejected the request",
		}
		m.OnExitPlanMode = func() {}
		m.Snapshot.ModelLabels = nil
		m.Snapshot.ModelsErr = state.FaultText("Model catalog request timed out after connecting to upstream service")
		retried := false
		m.OnRetryModels = func() { retried = true }
		sent := false
		m.OnSend = func(string) { sent = true }

		tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, width, 420)
		send, okSend := tt.Find(i18n.T(i18n.KeyComposerSend))
		if !okSend {
			t.Fatalf("send button missing in %v", tt.Texts())
		}
		if send.X < 0 || send.X+send.W > width+0.5 {
			t.Fatalf("send button left the 400 DIP viewport: send=%+v", send)
		}
		planErr, okPlanErr := tt.Find(m.Snapshot.PlanModeControl.Error)
		if !okPlanErr {
			t.Fatalf("plan mode error missing in %v", tt.Texts())
		}
		if planErr.Y < send.Y+send.H-1 {
			t.Fatalf("plan mode error stacked inside toolbar instead of below it: planErr=%+v send=%+v", planErr, send)
		}
		planBtn, okPlanBtn := tt.Find("计划模式已开启，按下关闭")
		if !okPlanBtn {
			planBtn, okPlanBtn = tt.Find("Plan mode on, press to turn off")
		}
		if !okPlanBtn {
			t.Fatalf("plan mode button missing")
		}
		if d := mid(planBtn) - mid(send); d > 4 || d < -4 {
			t.Fatalf("plan mode button misaligned with send button: planBtn=%+v send=%+v", planBtn, send)
		}
		reload, okReload := tt.Find(i18n.T(i18n.KeyComposerModelReload))
		if !okReload {
			t.Fatalf("model reload button missing")
		}
		if reload.X+reload.W > send.X+0.5 {
			t.Fatalf("model reload button overlaps send button: reload=%+v send=%+v", reload, send)
		}
		if err := tt.Click(i18n.T(i18n.KeyComposerModelReload)); err != nil {
			t.Fatalf("reload button not clickable: %v", err)
		}
		if !retried {
			t.Fatal("reload button click did not invoke OnRetryModels")
		}
		if err := tt.Click(i18n.T(i18n.KeyComposerSend)); err != nil {
			t.Fatalf("send button not clickable: %v", err)
		}
		if !sent {
			t.Fatal("send button click did not invoke OnSend")
		}
	})

	t.Run("simultaneous-voice-recording-and-errors-stop", func(t *testing.T) {
		m := permissionModelFixture()
		draft := ""
		m.Draft = &draft
		m.State = NewDraftState(draft)
		m.Snapshot.PromptBusy = true
		m.Voice.Phase = "recording"
		m.Voice.Level = 0.4
		m.OnStopVoice = func() {}
		m.OnCancelVoice = func() {}
		m.Snapshot.PlanModeControl = session.PlanModeControl{
			Present:   true,
			Effective: true,
			Error:     "Cannot leave plan mode right now",
		}
		m.Snapshot.ModelLabels = nil
		m.Snapshot.ModelsErr = state.FaultText("Failed to refresh model list from host")
		m.OnRetryModels = func() {}
		stopped := false
		m.OnStop = func() { stopped = true }

		tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, width, 420)
		stop, okStop := tt.Find(i18n.T(i18n.KeyComposerStop))
		if !okStop {
			t.Fatalf("stop button missing in %v", tt.Texts())
		}
		if stop.X < 0 || stop.X+stop.W > width+0.5 {
			t.Fatalf("stop button left the 400 DIP viewport: stop=%+v", stop)
		}
		if err := tt.Click(i18n.T(i18n.KeyComposerStop)); err != nil {
			t.Fatalf("stop button not clickable: %v", err)
		}
		if !stopped {
			t.Fatal("stop button click did not invoke OnStop")
		}
	})
}
