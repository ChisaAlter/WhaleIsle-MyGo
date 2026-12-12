package settings

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestSettingsDialogActionsRemainAvailable(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)
	const title = "Change your workspace preferences"
	open := true
	var canceled, confirmed int
	mode := "editor"
	tt := ui.NewTester(func(c *ui.Context) {
		switch mode {
		case "editor":
			bodyDialogFooter(c, &open, title, func() {
				ui.Text(c, "Choose a default")
			}, func() {
				coss.Button(c, "Use recommended settings", coss.ButtonOptions{Variant: coss.ButtonOutline})
				coss.Button(c, "Save my preferences", coss.ButtonOptions{})
			})
		case "confirm":
			ConfirmDialog(c, ConfirmOptions{Title: title, Body: "Check the settings before replacing them.", Danger: true,
				CancelLabel: "Keep current preferences", ConfirmLabel: "Replace preferences",
				OnCancel: func() { canceled++; mode = "" }, OnConfirm: func() { confirmed++; mode = "" }})
		}
	}, 340, 450)
	now := time.Now()
	tt.SetTime(now)
	tt.SetTime(now.Add(time.Second))
	visible := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.X < 0 || r.X+r.W > 340 || r.Y < 0 || r.Y+r.H > 450 {
			t.Fatalf("%q is not wholly visible at narrow width: %v", label, r)
		}
		return r
	}
	heading, close := visible(title), visible("Close")
	if heading.X+heading.W > close.X+1 {
		t.Fatalf("editor heading overlaps close: %v vs %v", heading, close)
	}
	if visible("Use recommended settings").Y >= visible("Save my preferences").Y {
		t.Fatal("editor's quiet and primary actions failed to wrap in order")
	}
	if err := tt.Click("Close"); err != nil || open {
		t.Fatalf("editor close: open=%v err=%v", open, err)
	}
	mode = "confirm"
	tt.SetTime(now.Add(2 * time.Second))
	tt.Frame()
	visible("Replace preferences")
	if !tt.Focused("Keep current preferences") {
		t.Fatal("destructive confirmation did not focus safe cancel")
	}
	tt.Key(0, ui.KeyEscape)
	if canceled != 1 || confirmed != 0 {
		t.Fatalf("Escape must cancel only: canceled=%d confirmed=%d", canceled, confirmed)
	}
}

func TestOnboardingCreditActionIsNotBelowArtwork(t *testing.T) {
	for _, locale := range []string{i18n.LocaleZH, "en"} {
		i18n.SetLocale(locale)
		defer i18n.SetLocale(i18n.DefaultLocale)
		snapshot := store.OnboardingView{
			Visible: true, CreditKnown: true,
			Progress: store.OnboardingProgress{Step: "credit"},
		}
		for _, width := range []int{360, 1120} {
			tt := ui.NewTester(func(c *ui.Context) {
				renderDesktopOnboarding(c, nil, snapshot, nil, theme.IDDeepseekLight, false)
			}, width, 460)
			tt.Frame()
			title, ok := tt.Find(i18n.Pick("准备可用额度", "Add credits"))
			if !ok || title.Y >= 170 {
				t.Errorf("width=%d locale=%s credit heading obstructed by artwork: %v", width, locale, title)
			}
			next, ok := tt.Find(i18n.Pick("下一步", "Next"))
			if !ok || next.Y+next.H > 460 || next.X+next.W > float32(width) {
				t.Errorf("width=%d locale=%s next action not reachable before scrolling: %v", width, locale, next)
			}
			for _, text := range tt.Texts() {
				if box, found := tt.Find(text); found && box.X+box.W > float32(width)+1 {
					t.Errorf("width=%d locale=%s horizontally clipped copy %q: %+v", width, locale, text, box)
				}
			}
		}
	}
}
