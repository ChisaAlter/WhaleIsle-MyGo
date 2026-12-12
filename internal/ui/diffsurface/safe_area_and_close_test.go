package diffsurface

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
)

func TestGitProgressReservesTitleBarSafeArea(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	defer i18n.SetLocale(old)

	progress := git.NewProgress("git push", "C:/repo", nil)
	progress.Finish("Done", false)

	for _, tc := range []struct {
		name  string
		width int
		bar   ui.TitleBar
	}{
		{name: "narrow-windows", width: 640, bar: ui.TitleBar{Height: 12, Right: 104}},
		{name: "win11-wide-caption", width: 1024, bar: ui.TitleBar{Height: 32, Right: 138}},
		{name: "macos-traffic-lights", width: 800, bar: ui.TitleBar{Height: 28, Left: 72}},
		{name: "fullscreen", width: 1280, bar: ui.TitleBar{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					DrawGitProgress(c, progress, ui.RGB(24, 24, 24), ui.RGB(120, 120, 120), func() {})
				})
			}, tc.width, 200)
			tt.SetTitleBar(tc.bar)
			r, ok := tt.Find("关闭进度")
			if !ok {
				t.Fatal("missing dismiss button")
			}
			if r.X+r.W > float32(tc.width)-tc.bar.Right+0.5 {
				t.Fatalf("dismiss button overlaps right caption safe area: right=%.1f > %.1f", r.X+r.W, float32(tc.width)-tc.bar.Right)
			}
		})
	}
}

func TestCaptionActivityOmitsTitleBarRightPadding(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	defer i18n.SetLocale(old)

	progress := git.NewProgress("git push", "C:/repo", nil)
	progress.Finish("Done", false)
	w := &Workbench{Progress: progress}
	m := Model{Workbench: w, WorkspaceRoot: "C:/repo"}

	const width = 640
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			CaptionActivity(c, m)
		})
	}, width, 300)
	tt.SetTitleBar(ui.TitleBar{Height: 32, Right: 138})

	r, ok := tt.Find("关闭进度")
	if !ok {
		t.Fatal("missing dismiss button in CaptionActivity")
	}
	// CaptionActivity sits below the titlebar inside a right-aligned floating
	// card (Right(16), Padding(12), drawGitProgress symmetric right padding 12),
	// so the dismiss button must not be pushed left by the 138+ DIP titlebar safe area.
	if r.X+r.W < float32(width)-60 {
		t.Fatalf("CaptionActivity applied titlebar right padding inside card: dismiss=%+v width=%d", r, width)
	}
}
