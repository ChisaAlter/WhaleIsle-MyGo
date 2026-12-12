package projects

import (
	"github.com/egoist/mygo/ui"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestParityNativeProjectEntryAndHistoricalActions(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	created := 0
	m := Model{Listing: projectflow.Listing{Available: true}, Workspace: "fixture", OnCreate: func() { created++ }}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 700, 700)
	captureParityUI(t, tt, "first-project-entry.png")
	if err := tt.Click("Add Project…"); err != nil {
		t.Fatal("first-create entry was hidden", err)
	}
	if created != 1 {
		t.Fatal("first-create action was not consumed")
	}
	file := projectflow.Artifact{Path: "result.md", WorkstreamID: "work", DelegationRef: "old"}
	terminal := projectflow.DeliveryTerminalRef{WorkstreamID: "work", DelegationRef: "old", RunID: "run"}
	opened, located := 0, 0
	m.OnOpenAuthorizedFile = func(target projectflow.FileTarget) {
		if target.Root != "worker-root" {
			t.Error("root lost", target)
		}
		opened++
	}
	m.OnDeliveryFile = func(got projectflow.Artifact, open func(projectflow.FileTarget)) {
		if got != file {
			t.Error("artifact changed")
		}
		open(projectflow.FileTarget{Root: "worker-root"})
	}
	m.OnDeliveryTerminal = func(got projectflow.DeliveryTerminalRef) {
		if got != terminal {
			t.Error("settlement changed")
		}
		located++
	}
	delivery := projectflow.HistoricalDelivery{Artifacts: []projectflow.Artifact{file}, TerminalRefs: []projectflow.DeliveryTerminalRef{terminal}}
	tt = ui.NewTester(func(c *ui.Context) { ui.Column(c).Fill().Children(func() { deliveryRecordView(c, m, delivery) }) }, 800, 800)
	captureParityUI(t, tt, "historical-file-and-process.png")
	if err := tt.Click("Open referenced file: result.md"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Locate recorded execution: work · old · run"); err != nil {
		t.Fatal(err)
	}
	if opened != 1 || located != 1 {
		t.Fatal("historical text has no production action", opened, located)
	}
}

func TestParityHeroUsesSessionDirectoryAndRefusal(t *testing.T) {
	defer i18n.SetLocale(i18n.DefaultLocale)
	for _, tc := range []struct{ locale, choose, create, resume, change string }{
		{i18n.LocaleEN, "Choose a workspace for Project…", "Create Project", "Continue Project", "Choose another workspace…"},
		{i18n.LocaleZH, "为 Project 选择工作区…", "新建 Project", "继续 Project", "选择其他工作区…"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			i18n.SetLocale(tc.locale)
			opened, picked := 0, 0
			m := Model{Listing: projectflow.Listing{Available: true}, Workspace: "/unrelated-config-directory", HeroWorkspace: "/selected", OnCreateFromDraft: func() { opened++ }}
			snap := session.ViewState{SelectedID: "blank", ScratchCwd: "/scratch"}
			render := func() *ui.Tester {
				return ui.NewTester(func(c *ui.Context) {
					ui.Column(c).Fill().Children(func() { HeroOption(c, m, snap, func() { picked++ }) })
				}, 360, 220)
			}
			for _, cwd := range []string{"", snap.ScratchCwd} {
				snap.SelectedCwd = cwd
				tt := render()
				if button, ok := tt.Find(tc.choose); !ok || button.X < 0 || button.X+button.W > 360 {
					t.Fatalf("workspace action outside narrow viewport: %+v", button)
				}
				if err := tt.Click(tc.choose); err != nil || tt.HasText(tc.create) || opened != 0 {
					t.Fatalf("no-folder session failed to offer safe setup: %q: %v", cwd, err)
				}
			}
			snap.SelectedCwd = m.HeroWorkspace
			tt := render()
			captureParityUI(t, tt, "hero-project-option-"+tc.locale+".png")
			if err := tt.Click(tc.create); err != nil || opened != 1 {
				t.Fatal("selected directory action missing", err, opened)
			}
			m.HeroExisting = true
			tt = render()
			if err := tt.Click(tc.resume); err != nil || opened != 2 || tt.HasText(tc.create) {
				t.Fatal("existing Project incorrectly offered creation", err, opened)
			}
			m.HeroDirectoryReason = "home"
			tt = render()
			explanation, ok := tt.Find(directoryRefusalText("home"))
			if !ok || explanation.X < 0 || explanation.X+explanation.W > 360 || explanation.Y+explanation.H > 220 || tt.HasText(tc.resume) {
				t.Fatalf("folder restriction must be visible in the narrow viewport: %+v", explanation)
			}
			if err := tt.Click(tc.change); err != nil || picked != 3 || opened != 2 {
				t.Fatal("folder refusal should only choose a replacement", err, picked, opened)
			}
			m.HeroDirectoryReason = ""
			m.Busy = true
			_ = render().Click(tc.resume)
			if opened != 2 {
				t.Fatal("busy Project accepted another request")
			}
			m.Busy = false
			snap.SelectedCwd = "/new-selected"
			if render().HasText(tc.resume) {
				t.Fatal("stale directory binding was actionable")
			}
			snap.SelectedCwd = snap.ScratchCwd
			m.Listing.Available = false
			if render().HasText(tc.choose) {
				t.Fatal("unavailable Project plugin exposed its Hero entry")
			}
		})
	}
}

func TestParityProjectOwnedComposerAndRules(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	project := projectflow.Project{ID: "p", CoordinatorSessionID: "lead", Lifecycle: "archived"}
	restored := 0
	m := Model{Listing: projectflow.Listing{Available: true, Projects: []projectflow.Project{project}}, OnRestoreProject: func(id string) {
		if id != "p" {
			t.Error(id)
		}
		restored++
	}}
	owned := false
	tt := ui.NewTester(func(c *ui.Context) { owned = ConversationComposer(c, m, "lead", "") }, 700, 400)
	captureParityUI(t, tt, "archived-project-composer.png")
	if !owned {
		t.Fatal("archived Lead lost its composer owner")
	}
	if err := tt.Click("Restore Project"); err != nil {
		t.Fatal(err)
	}
	if restored != 1 {
		t.Fatal("restore action missing")
	}
	project.Lifecycle = "ready"
	m.Listing.Projects = []projectflow.Project{project}
	if _, known, _ := ConversationProject(m, "ordinary", ""); known {
		t.Fatal("ordinary Session captured by Project")
	}
	draft := projectflow.MaterialDraft{ProjectID: "p", Path: "charter.md", Loaded: true}
	m.Material = &draft
	m.MaterialMutable = true
	tt = ui.NewTester(func(c *ui.Context) { ui.Column(c).Fill().Children(func() { materialsView(c, m) }) }, 850, 900)
	captureParityUI(t, tt, "project-charter-shortcuts.png")
	if err := tt.Click("Tests"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(draft.Draft, "must include tests") {
		t.Fatal("rule shortcut did not edit the draft", draft.Draft)
	}
	if err := tt.Click("✓ Tests"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(draft.Draft, "must include tests") {
		t.Fatal("rule shortcut could not remove the original rule")
	}
}

func captureParityUI(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("WHALE_PARITY_CAPTURE_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
