package chat

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func measureTranscriptGroupHeight(t *testing.T, control transcriptControl) float32 {
	t.Helper()
	expanded := map[string]bool{}
	m := Model{ThinkingExpanded: &expanded}
	delta := theme.RenderPreferences().Chat.Size - 14
	y := float32(-1)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			transcriptGroupView(c, control, m, ui.RGB(90, 90, 90), ui.RGB(20, 20, 20), delta)
			ui.Box(c).Height(1).Label("after transcript group").ObserveLayout(func(r ui.Rect) { y = r.Y })
		})
	}, 420, 160)
	tt.Frame()
	if y < 0 {
		t.Fatal("transcript group measurement row missing")
	}
	return y
}

func TestTranscriptRunningProcessGroupUsesReadableStatusHeight(t *testing.T) {
	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })

	for _, size := range []float32{14, 18} {
		prefs := theme.Defaults()
		prefs.Chat.Size = size
		theme.SetPreferences(prefs)
		delta := size - 14
		control := transcriptControl{
			key:     "transcript-group:test:running",
			label:   i18n.T(i18n.KeyChatProcessAnalyzing),
			running: true,
		}
		got := measureTranscriptGroupHeight(t, control)
		want := float32(40) + delta
		if math.Abs(float64(got-want)) > .5 {
			t.Fatalf("running analyzing row height at chat size %v: got %v, want about %v", size, got, want)
		}
		if got <= 24+delta+.5 {
			t.Fatalf("running analyzing row at chat size %v remains the compact process line: got %v, compact ceiling %v", size, got, 24+delta)
		}
	}
}

func TestTranscriptCompletedProcessGroupStaysCompact(t *testing.T) {
	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })
	prefs := theme.Defaults()
	prefs.Chat.Size = 14
	theme.SetPreferences(prefs)

	got := measureTranscriptGroupHeight(t, transcriptControl{
		key:   "transcript-group:test:complete",
		label: i18n.T(i18n.KeyChatProcessComplete),
	})
	if got > 24.5 {
		t.Fatalf("completed process group was inflated: got %v, want the compact line at or below 24", got)
	}
}
