package frame

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/projectflow"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/projects"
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
		{"SelectedCwd", func(_ *Model, s *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			s.SelectedCwd = "/other/repo"
		}},
		{"OnDownloadSessionLog", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.OnDownloadSessionLog = func(string) {}
		}},
		{"OnOpenSessionFeedback", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.OnOpenSessionFeedback = func(string) {}
		}},
		{"SessionLogDownloading", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.SessionLogDownloading = func(string) bool { return true }
		}},
		{"WorkspaceOpenInApp", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.WorkspaceOpenInApp = NewWorkspaceOpenInAppState("vscode", nil)
		}},
		{"OrdinaryTeam", func(m *Model, _ *session.ViewState, _ *interaction.ViewState, _ *bool, _, _, _ *uint64) {
			m.OrdinaryTeam = func() projects.OrdinaryTeamModel {
				return projects.OrdinaryTeamModel{
					SessionID: "s1",
					Loading:   true,
					Team: &projectflow.TeamProjection{
						Members: []projectflow.TeamMember{{ID: "m1", Name: "Worker", Phase: "running", Running: true}},
					},
				}
			}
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

	t.Run("SessionLogDownloadingStateChange", func(t *testing.T) {
		nm, ns, ni, nh, nsr, njr, nscr := baseInputs()
		downloading := false
		nm.SessionLogDownloading = func(string) bool { return downloading }
		v1 := workspaceCaptionMemoVersion(&nm, &ns, &ni, nh, nsr, njr, nscr)
		downloading = true
		v2 := workspaceCaptionMemoVersion(&nm, &ns, &ni, nh, nsr, njr, nscr)
		if v1 == v2 {
			t.Fatal("workspaceCaptionMemoVersion did not invalidate when SessionLogDownloading toggled")
		}
	})

	t.Run("OrdinaryTeamStateChange", func(t *testing.T) {
		nm, ns, ni, nh, nsr, njr, nscr := baseInputs()
		teamState := &projects.OrdinaryTeamViewState{}
		taskStatus := "pending"
		nm.OrdinaryTeam = func() projects.OrdinaryTeamModel {
			return projects.OrdinaryTeamModel{
				SessionID: "s1",
				State:     teamState,
				Team: &projectflow.TeamProjection{
					Tasks: []projectflow.TeamTask{{ID: "t1", Subject: "Work", Status: taskStatus}},
				},
			}
		}
		v1 := workspaceCaptionMemoVersion(&nm, &ns, &ni, nh, nsr, njr, nscr)
		teamState.FloatingOpen = true
		v2 := workspaceCaptionMemoVersion(&nm, &ns, &ni, nh, nsr, njr, nscr)
		if v1 == v2 {
			t.Fatal("workspaceCaptionMemoVersion did not invalidate when OrdinaryTeam FloatingOpen changed")
		}
		taskStatus = "completed"
		v3 := workspaceCaptionMemoVersion(&nm, &ns, &ni, nh, nsr, njr, nscr)
		if v2 == v3 {
			t.Fatal("workspaceCaptionMemoVersion did not invalidate when OrdinaryTeam task status changed")
		}
	})

	i18n.SetLocale(i18n.LocaleZH)
	if got := workspaceCaptionMemoVersion(&m, &snap, &isnap, hero, sr, jr, scr); got == base {
		t.Fatal("workspaceCaptionMemoVersion did not invalidate on locale change")
	}
}

func TestWorkspaceCaptionMemoRefreshesAsyncOpenInAppAndPreservesStateAcrossFinishFrame(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	f := &headerOpenTransport{apps: []string{"vscode", "explorer"}, opens: make(chan headerOpenRequest, 4)}
	store := newHeaderOpenStore(t, f)
	saved := make(chan string, 2)
	openState := NewWorkspaceOpenInAppState("vscode", func(id string) error {
		saved <- id
		return errors.New("offline save failure")
	})
	defer openState.Close()

	sizes := DefaultLayout()
	sizes.Center = 960
	colors := theme.Resolve(theme.DefaultID).Light

	tt := ui.NewTester(func(c *ui.Context) {
		defer openState.FinishFrame(c)
		snap := store.Snapshot()
		isnap := interaction.ViewState{}
		m := Model{
			Store:              store,
			Sizes:              &sizes,
			ThemeID:            theme.DefaultID,
			WorkspaceOpenInApp: openState,
		}
		workspaceSharedCaptionPtr(c, &m, &snap, colors, false, &isnap)
	}, 960, 120)

	// Frame 1 starts host discovery via workspaceSharedCaptionPtr before Memo.
	tt.Frame()
	waitHeaderOpen(t, func() bool { return len(openState.ctrl.Published().Value.Apps) == 2 })

	// Frame 2 must bust caption Memo once async app discovery publishes Apps.
	tt.Frame()
	if _, ok := tt.Find("Open in VS Code"); !ok {
		t.Fatalf("caption Memo did not refresh after async OpenInApp discovery; texts=%v", tt.Texts())
	}

	// Launch with remember=true triggers a save failure on C:/fixture/A.
	if !openState.launch("A", "C:/fixture/A", "explorer", true) {
		t.Fatal("expected OpenInApp launch to be admitted")
	}
	req := nextHeaderOpen(t, f)
	close(req.release)
	<-saved
	waitHeaderOpen(t, func() bool {
		v := openState.ctrl.Published().Value
		return !v.Busy && v.Failure == session.OpenInAppFailureSave
	})

	// Frame 3 renders failure state; Frames 4 & 5 hit caption Memo on steady state.
	// BeginView must run ahead of convCol.Memo so FinishFrame never retires viewPath/Failure.
	tt.Frame()
	tt.Frame()
	tt.Frame()
	view := openState.ctrl.Published().Value
	if view.ViewPath != "C:/fixture/A" || view.Failure != session.OpenInAppFailureSave {
		t.Fatalf("FinishFrame cleared OpenInApp state across Memo hit frames: %+v", view)
	}
	if _, ok := tt.Find("Application opened, but the choice could not be saved."); !ok {
		t.Fatalf("expected OpenInApp failure alert to stay rendered across Memo hit frames; texts=%v", tt.Texts())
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
