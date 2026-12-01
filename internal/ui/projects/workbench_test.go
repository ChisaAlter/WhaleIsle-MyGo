package projects

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
)

func TestResolveWorkbenchLayoutMatchesTwoColumnContract(t *testing.T) {
	docked := ResolveWorkbenchLayout(900, DrawerOpen, true, WorkbenchDrawerDefaultWidth)
	if docked.Mode != Docked || !docked.Open || docked.Overlay || docked.Width != WorkbenchDrawerDefaultWidth {
		t.Fatalf("docked layout=%+v", docked)
	}
	overlay := ResolveWorkbenchLayout(600, DrawerOpen, true, WorkbenchDrawerDefaultWidth)
	if overlay.Mode != Overlay || !overlay.Overlay || overlay.Width != WorkbenchDrawerDefaultWidth {
		t.Fatalf("overlay layout=%+v", overlay)
	}
	closed := ResolveWorkbenchLayout(900, DrawerClosed, true, WorkbenchDrawerDefaultWidth)
	if closed.Mode != MainOnly || closed.Open || closed.Width != 0 {
		t.Fatalf("closed layout=%+v", closed)
	}
	autoEmpty := ResolveWorkbenchLayout(900, DrawerAuto, false, WorkbenchDrawerDefaultWidth)
	if autoEmpty.Mode != MainOnly {
		t.Fatalf("empty auto layout=%+v", autoEmpty)
	}
	autoNarrow := ResolveWorkbenchLayout(600, DrawerAuto, true, WorkbenchDrawerDefaultWidth)
	if autoNarrow.Mode != MainOnly {
		t.Fatalf("narrow auto layout must collapse instead of forcing overlay: %+v", autoNarrow)
	}
	unknown := ResolveWorkbenchLayout(0, DrawerOpen, true, WorkbenchDrawerDefaultWidth)
	if unknown.Mode != Docked {
		t.Fatalf("unknown width assumes dock: %+v", unknown)
	}
}

func TestWorkbenchTabsSwitchPanelsWithoutSecondChrome(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 900
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerOpen, Tab: DrawerThreads, DrawerWidth: WorkbenchDrawerDefaultWidth}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	tt.Frame()
	if _, ok := tt.Find("Project context tabs"); !ok {
		t.Fatal("project context tabs are missing")
	}
	if !tt.HasText("Review the harbor evidence") {
		t.Fatal("threads panel is missing the existing task list")
	}
	if err := tt.Click("Library"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("Library panel"); !ok {
		t.Fatal("library panel did not become visible")
	}
	if tt.HasText("Review the harbor evidence") {
		t.Fatal("library tab still paints the threads panel")
	}
	if err := tt.Click("Memory"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("Memory panel"); !ok {
		t.Fatal("memory panel did not become visible")
	}
	if tt.HasText("Library panel") || tt.HasText("Review the harbor evidence") {
		t.Fatal("memory tab still paints another context panel")
	}
}

func TestWorkbenchNarrowOverlayIsNativeAndRightAligned(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 600
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerOpen, Tab: DrawerThreads, DrawerWidth: WorkbenchDrawerDefaultWidth}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 600, 700)
	tt.Frame()
	host, ok := tt.Find("Project context overlay host")
	if !ok {
		t.Fatal("narrow workbench did not use the overlay host")
	}
	drawer, ok := tt.Find("Project context drawer")
	if !ok || drawer.W != WorkbenchDrawerDefaultWidth {
		t.Fatalf("overlay drawer=%+v host=%+v", drawer, host)
	}
	if drawer.X+drawer.W > host.X+host.W+1 {
		t.Fatalf("drawer escaped right-aligned host: drawer=%+v host=%+v", drawer, host)
	}
	if o.workbenchLayout.Mode != Overlay || !o.workbenchLayout.Overlay {
		t.Fatalf("layout=%+v", o.workbenchLayout)
	}
}

func TestWorkbenchOverlayThreadSelectionClosesDrawer(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 600
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerOpen, Tab: DrawerThreads, DrawerWidth: WorkbenchDrawerDefaultWidth}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 600, 700)
	tt.Frame()
	if err := tt.Click("Expand task: Prepare the follow-up survey"); err != nil {
		t.Fatal(err)
	}
	if o.Workbench.Pref != DrawerClosed {
		t.Fatalf("overlay thread selection left pref=%v", o.Workbench.Pref)
	}
	if _, ok := tt.Find("Project context overlay host"); ok {
		t.Fatal("closed overlay still paints a competing column")
	}
}

func TestProjectWorkbenchPathReferencesNoWebView(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(data))
		for _, forbidden := range []string{"internal/desktop/webview", "webview2", "pluginui", "eventsource"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("%s references forbidden project-path technology %q", name, forbidden)
			}
		}
	}
}

func TestWorkbenchCollapsedStateDoesNotClaimEmptyProject(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 600
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerClosed, Tab: DrawerThreads, DrawerWidth: WorkbenchDrawerDefaultWidth}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 600, 700)
	tt.Frame()
	if tt.HasText("This Project has no threads or library items yet, so the context drawer is collapsed.") {
		t.Fatal("narrow closed drawer claimed the project was empty")
	}
	if !tt.HasText("The context drawer is hidden.") {
		t.Fatalf("honest hidden-drawer copy missing: %q", tt.Texts())
	}
	if err := tt.Click("Open project context"); err != nil {
		t.Fatal(err)
	}
	if o.Workbench.Pref != DrawerOpen {
		t.Fatalf("reopen left pref=%v", o.Workbench.Pref)
	}
}

func TestPinnedWorkbenchAutoOpensAsNarrowOverlay(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	m, o := observerTaskFixture(t)
	m.WorkbenchContainerWidth = 600
	o.Pinned = true
	o.Workbench = WorkbenchState{ProjectID: "project-fixture", Pref: DrawerAuto, Tab: DrawerThreads, DrawerWidth: WorkbenchDrawerDefaultWidth}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 600, 700)
	tt.Frame()
	if _, ok := tt.Find("Project context overlay host"); !ok {
		t.Fatalf("pinned auto workbench did not open as overlay: %q", tt.Texts())
	}
	if o.workbenchLayout.Mode != Overlay {
		t.Fatalf("layout=%+v", o.workbenchLayout)
	}
}
