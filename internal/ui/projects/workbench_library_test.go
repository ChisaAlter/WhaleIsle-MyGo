package projects

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/i18n"
)

func TestWorkbenchLibraryPreviewsDocumentInSharedDrawer(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 900
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerOpen, Tab: DrawerThreads, DrawerWidth: WorkbenchDrawerDefaultWidth}
	m.OnDocuments = func(id string) {
		m.Documents = &projectflow.DocumentSnapshot{Scope: projectflow.DocumentScope{ProjectID: id}, Loaded: true, Docs: []projectflow.DocumentEntry{{Path: "docs/guide.md", Size: 10}}}
	}
	m.OnDocumentAction = func(action, path string) {
		if action == "read" {
			m.Documents.SelectedPath = path
			m.Documents.Text = "Guide body preview"
			m.Documents.TextLoaded = true
		}
	}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	tt.Frame()
	if err := tt.Click("Library"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Preview document: docs/guide.md"); err != nil {
		t.Fatal(err)
	}
	if o.Workbench.Preview.Kind != PreviewDocument || o.Workbench.Preview.Path != "docs/guide.md" {
		t.Fatalf("preview=%+v", o.Workbench.Preview)
	}
	if !tt.HasText("Guide body preview") {
		t.Fatalf("document preview missing: %q", tt.Texts())
	}
	if tt.HasText("Back to documents") {
		t.Fatal("library preview opened the old documents modal chrome")
	}
	if !tt.HasText("Project materials") {
		t.Fatal("materials are not folded into the same library column")
	}
}

func TestWorkbenchLibraryEmptyAndFailureStatesAreVisible(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 900
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerOpen, Tab: DrawerLibrary, DrawerWidth: WorkbenchDrawerDefaultWidth}
	m.Documents = &projectflow.DocumentSnapshot{Scope: projectflow.DocumentScope{ProjectID: "project-fixture"}, Loaded: true}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	tt.Frame()
	if !tt.HasText("This Project has no standalone documents yet.") {
		t.Fatal("empty library state is not visible")
	}

	m.Documents = &projectflow.DocumentSnapshot{Scope: projectflow.DocumentScope{ProjectID: "project-fixture"}, Error: "network is down"}
	tt.Frame()
	if !tt.HasText("The network is unavailable. Check your connection and try again; the log has the details.") {
		t.Fatalf("library failure sentence missing: %q", tt.Texts())
	}
	if tt.HasText("This Project has no standalone documents yet.") {
		t.Fatal("failed library read is presented as an empty success")
	}
}

func TestWorkbenchLibraryDirtyMaterialDialogBlocksNavigation(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 900
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerOpen, Tab: DrawerLibrary, DrawerWidth: WorkbenchDrawerDefaultWidth}
	m.Documents = &projectflow.DocumentSnapshot{Scope: projectflow.DocumentScope{ProjectID: "project-fixture"}, Loaded: true}
	m.MaterialMutable = true
	m.Material = &projectflow.MaterialDraft{ProjectID: "project-fixture", Path: "charter.md", Draft: "unsaved rule", Saved: "saved rule", Loaded: true}
	opened := ""
	m.OnMaterial = func(id, path string) { opened = path }
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	tt.Frame()
	if err := tt.Click("Preview material: Notes"); err != nil {
		t.Fatal(err)
	}
	if opened != "" {
		t.Fatalf("dirty material navigation opened %q", opened)
	}
	if !tt.HasText("Save or discard this material's changes before continuing.") {
		t.Fatalf("dirty-material dialog missing: %q", tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "Choose folder") {
		t.Fatal("forbidden choose-folder action appeared")
	}
}
