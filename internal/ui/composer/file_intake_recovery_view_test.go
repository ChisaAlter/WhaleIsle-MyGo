package composer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
)

func TestRestoredFileSelectionRequiresExplicitPreparation(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	for _, tc := range []struct{ lang, status, action, add string }{
		{i18n.LocaleZH, "已恢复上次选择的文件，尚未添加到草稿。", "继续准备", "添加文件"},
		{i18n.LocaleEN, "Your file selection was restored but not added to this draft.", "Resume preparation", "Add files"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			i18n.SetLocale(tc.lang)
			d := NewDraftState("Keep this draft")
			if d.BeginFileIntake([]string{"fixture.txt"}, true, nil) == nil {
				t.Fatal("fixture selection not created")
			}
			restored, err := RestoreDraftChecked(d.SaveDraft())
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			restored.FileIntake().Retry = func() { calls++ }
			tt := ui.NewTester(func(c *ui.Context) { paintFileIntake(c, restored, c.Theme().TextMuted) }, 360, 160)
			if !tt.HasText(tc.status) || !tt.HasText(tc.action) || tt.HasText(tc.add) || calls != 0 || restored.Text != d.Text {
				t.Fatalf("unexpected recovery UI: %v; calls=%d", tt.Texts(), calls)
			}
			if err := tt.Click(tc.action); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("resume gesture triggered %d calls", calls)
			}
		})
	}
}
