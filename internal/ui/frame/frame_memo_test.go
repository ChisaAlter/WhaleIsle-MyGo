package frame

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestWorkspaceCaptionMemoVersionInvalidatesOnAllInputs(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	baseInputs := func() (Model, session.ViewState, interaction.ViewState, bool, uint64, uint64, uint64) {
		sizes := DefaultLayout()
		sizes.Center = 820
		m := Model{
			ThemeID:             theme.DefaultID,
			SystemDark:          false,
			WorkspacePage:       false,
			Sizes:               &sizes,
			RightOverlayReserve: 0,
			captionRightInset:   112,
		}
		snap := session.ViewState{
			SelectedID:           "s1",
			SelectedSummaryBlank: false,
			SelectedAgentPreset:  "default",
			PromptBusy:           false,
			PromptAttempted:      false,
			ClientReady:          true,
			Items: []session.Item{
				{SessionID: "s1", Title: "Initial Title", Cwd: "/repo"},
			},
		}
		isnap := interaction.ViewState{}
		return m, snap, isnap, false, 1, 2, 3
	}

	m, snap, isnap, hero, sr, jr, scr := baseInputs()
	base := workspaceCaptionMemoVersion(&m, &snap, &isnap, hero, sr, jr, scr)
	if again := workspaceCaptionMemoVersion(&m, &snap, &isnap, hero, sr, jr, scr); again != base {
		t.Fatalf("workspaceCaptionMemoVersion not deterministic: %d != %d", again, base)
	}

	cases := []struct {
		name   string
		mutate func(*Model, *session.ViewState, *interaction.ViewState, *bool, *uint64, *uint64, *uint64)
	}{
		{"ThemeID", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.ThemeID = "claude-dark"
		}},
		{"SystemDark", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.SystemDark = true
		}},
		{"WorkspacePage", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.WorkspacePage = true
		}},
		{"Hero", func(_ *Model, _ *session.ViewState, _ *interaction.ViewState, hero *bool, _, _, _ *uint64) {
			*hero = true
		}},
		{"CenterWidth", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.Sizes.Center = 960
		}},
		{"RightOverlayReserve", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.RightOverlayReserve = 240
		}},
		{"CaptionRightInset", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.captionRightInset = 8
		}},
		{"StoreRev", func(_ *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, sr, _, _ *uint64) {
			*sr = 99
		}},
		{"JobsRev", func(_ *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, jr, _ *uint64) {
			*jr = 99
		}},
		{"SchedRev", func(_ *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, scr *uint64) {
			*scr = 99
		}},
		{"SelectedID", func(_ *Model, s *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			s.SelectedID = "s2"
		}},
		{"SelectedSummaryBlank", func(_ *Model, s *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			s.SelectedSummaryBlank = true
		}},
		{"SelectedAgentPreset", func(_ *Model, s *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			s.SelectedAgentPreset = "coder"
		}},
		{"PromptBusy", func(_ *Model, s *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			s.PromptBusy = true
		}},
		{"SessionTitle", func(_ *Model, s *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			s.Items[0].Title = "Updated Title"
		}},
		{"SessionRunning", func(_ *Model, s *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			s.Items[0].Running = true
		}},
		{"HideTerminalToggle", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.TitlebarPreferences.HideTerminalToggle = true
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nm, ns, ni, nh, nsr, njr, nscr := baseInputs()
			tc.mutate(&nm, &ns, &ni, &nh, &nsr, &njr, &nscr)
			if got := workspaceCaptionMemoVersion(&nm, &ns, &ni, nh, nsr, njr, nscr); got == base {
				t.Fatalf("workspaceCaptionMemoVersion did not invalidate on %s", tc.name)
			}
		})
	}

	i18n.SetLocale(i18n.LocaleZH)
	if got := workspaceCaptionMemoVersion(&m, &snap, &isnap, hero, sr, jr, scr); got == base {
		t.Fatal("workspaceCaptionMemoVersion did not invalidate on locale change")
	}
}

func TestComposerAdapterReusesCallbacksAcrossFrames(t *testing.T) {
	store1 := session.New()
	store2 := session.New()

	var currentStore = store1
	var gotAdapter *composerAdapter
	tt := ui.NewTester(func(c *ui.Context) {
		gotAdapter = frameComposerAdapter(c, currentStore)
	}, 400, 200)
	tt.Frame()

	first := gotAdapter
	if first == nil || first.composer.OnSend == nil || first.composer.OnStop == nil || first.goalDock.OnEditGoal == nil {
		t.Fatal("expected composerAdapter to bind callbacks for store1")
	}
	sendPtr1 := reflect.ValueOf(first.composer.OnSend).Pointer()
	stopPtr1 := reflect.ValueOf(first.composer.OnStop).Pointer()
	goalPtr1 := reflect.ValueOf(first.goalDock.OnEditGoal).Pointer()

	tt.Frame()
	if gotAdapter != first {
		t.Fatal("expected composerAdapter instance to persist across frames")
	}
	if reflect.ValueOf(gotAdapter.composer.OnSend).Pointer() != sendPtr1 ||
		reflect.ValueOf(gotAdapter.composer.OnStop).Pointer() != stopPtr1 ||
		reflect.ValueOf(gotAdapter.goalDock.OnEditGoal).Pointer() != goalPtr1 {
		t.Fatal("expected composerAdapter callbacks to be reused without reallocation on unchanged store")
	}

	// Verify OnClearDraft operates through the adapter's dynamic fields.
	draft := "hello"
	editSeq := float64(7)
	gotAdapter.draft = &draft
	gotAdapter.editMessageSeq = &editSeq
	gotAdapter.composer.OnClearDraft()
	if draft != "" || editSeq != 0 {
		t.Fatalf("OnClearDraft did not clear draft/editSeq: draft=%q editSeq=%v", draft, editSeq)
	}

	// Switching store must rebind adapter to the new store and reset composer state.
	gotAdapter.composer.Hero = true
	currentStore = store2
	tt.Frame()
	if gotAdapter.store != store2 {
		t.Fatal("expected composerAdapter to rebind when store changes")
	}
	if gotAdapter.composer.Hero {
		t.Fatal("expected composerAdapter.bind to reset composer model when store changes")
	}
}

func TestFrameViewPtrMemoParityWithMemoOff(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	render := func(memoOff bool) ([]string, []byte) {
		if memoOff {
			t.Setenv("MYGO_MEMO", "off")
		} else {
			t.Setenv("MYGO_MEMO", "")
		}
		store := session.New()
		sizes := DefaultLayout()
		draft := ""
		m := Model{
			Store:      store,
			Sizes:      &sizes,
			Draft:      &draft,
			ThemeID:    theme.DefaultID,
			SystemDark: false,
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ViewPtr(c, &m)
		}, 1280, 800)
		tt.Frame()
		tt.Frame()
		texts := append([]string(nil), tt.Texts()...)
		img := tt.Image()
		return texts, append([]byte(nil), img.Pix...)
	}

	memoTexts, memoPix := render(false)
	offTexts, offPix := render(true)

	if !reflect.DeepEqual(memoTexts, offTexts) {
		t.Fatalf("frame texts differ between Memo and MYGO_MEMO=off:\nmemo=%v\noff =%v", memoTexts, offTexts)
	}
	if !bytes.Equal(memoPix, offPix) {
		t.Fatal("frame rendered pixels differ between Memo and MYGO_MEMO=off")
	}
}
