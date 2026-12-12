package composer

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
)

func TestFileIntakeActionsFitNarrowDraft(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	phases := []struct {
		name   string
		status func() string
		action func() string
	}{
		{"empty", func() string { return "" }, func() string { return "" }},
		{"busy", func() string { return composerText("正在准备文件…", "Preparing files…") }, func() string { return "" }},
		{"restored", func() string {
			return composerText("已恢复上次选择的文件，尚未添加到草稿。", "Your file selection was restored but not added to this draft.")
		}, func() string { return composerText("继续准备", "Resume preparation") }},
		{"failed", func() string { return composerText("无法准备该文件。", "This file could not be prepared.") }, func() string { return composerText("重新准备", "Retry preparation") }},
		{"ready", func() string {
			return composerText("文件已准备好，可添加到草稿。", "Files are ready to add to your draft.")
		}, func() string { return composerText("添加文件", "Add files") }},
	}
	for _, phase := range phases {
		for _, loc := range []string{i18n.LocaleZH, i18n.LocaleEN} {
			for _, dark := range []bool{false, true} {
				for _, width := range []int{218, 440} {
					t.Run(fmt.Sprintf("%s/%s/dark=%v/%d", phase.name, loc, dark, width), func(t *testing.T) {
						i18n.SetLocale(loc)
						d := NewDraftState("Dummy")
						if phase.name != "empty" {
							op := d.BeginFileIntake([]string{"fixture.txt"}, true, nil)
							op.Busy = phase.name == "busy"
							op.Ready = phase.name == "ready"
							if phase.name == "failed" {
								op.Error = phase.status()
							}
							op.Retry = func() {}
							op.Apply = func() {}
						}
						tt := ui.NewTester(func(c *ui.Context) {
							if dark {
								c.SetTheme(ui.DarkTheme())
							}
							paintFileIntake(c, d, c.Theme().TextMuted)
						}, width, 162)
						if phase.name == "empty" {
							if len(tt.Texts()) != 0 {
								t.Fatalf("empty draft painted stale file intake: %v", tt.Texts())
							}
							return
						}
						caption := phase.status()
						text, ok := tt.Find(caption)
						if !ok || text.W < float32(width)*.3 || text.H > 60 {
							t.Fatalf("caption loses readability at %d: %v; %v", width, text, tt.Texts())
						}
						actionLabels := []string{composerText("取消", "Cancel"), composerText("继续准备", "Resume preparation"), composerText("重新准备", "Retry preparation"), composerText("添加文件", "Add files")}
						for i, label := range actionLabels {
							r, ok := tt.Find(label)
							if i != 0 && label != phase.action() {
								if ok {
									t.Fatalf("unexpected action %q for %s", label, phase.name)
								}
								continue
							}
							if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > float32(width) || r.H <= 0 {
								t.Fatalf("clipped action %q: %v, width=%d", label, r, width)
							}
						}
					})
				}
			}
		}
	}
}
