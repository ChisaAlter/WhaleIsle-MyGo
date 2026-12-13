package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/i18n"
)

func writeUIContentFixture(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitUIContentSearch(t *testing.T, tabs *Tabs, tt *ui.Tester, wantQuery string) workspacefs.ContentSearchSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tabs.ContentSearch != nil {
			snap := tabs.ContentSearch.View()
			if !snap.Busy && snap.Query == wantQuery {
				tt.Frame()
				return snap
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for content search query %q: %+v", wantQuery, tabs.ContentSearch.View())
	return workspacefs.ContentSearchSnapshot{}
}

func TestExplorerContentSearchModeToggleGroupCollapseAndJump(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	root := t.TempDir()
	writeUIContentFixture(t, root, "pkg/search.go", "package pkg\n\nfunc EnsureScoped() {}\nfunc ensureScopedLow() {}\n")
	writeUIContentFixture(t, root, "other/note.txt", "EnsureScoped_extra\n")

	filter := ""
	expanded := map[string]bool{}
	cs := &workspacefs.ContentSearch{}
	cs.SetDebounce(0)
	tabs := &Tabs{ContentSearch: cs}
	t.Cleanup(tabs.Dispose)

	var opened []string
	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		Filter:        &filter,
		Expanded:      &expanded,
		WorkspaceRoot: root,
		BindingID:     "content-search-ui-test",
		ThemeID:       "deepseek.light",
		OnOpenResource: func(path string) error {
			opened = append(opened, path)
			return nil
		},
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 360, 560)
	tt.Frame()

	// Switch from Files mode to Content mode.
	if err := tt.Click("Content"); err != nil {
		t.Fatalf("click Content mode: %v", err)
	}
	if !isContentSearchMode(m) {
		t.Fatal("expected content search mode after clicking Content")
	}

	// Type search query.
	if err := tt.Click("Search content"); err != nil {
		t.Fatalf("click Search content input: %v", err)
	}
	tt.Type("EnsureScoped")
	snap := waitUIContentSearch(t, tabs, tt, "EnsureScoped")
	if snap.TotalFiles != 2 || snap.TotalMatches != 3 {
		t.Fatalf("got %d files / %d matches, want 2 / 3", snap.TotalFiles, snap.TotalMatches)
	}
	if !tt.HasText("3 matches · 2 files") {
		t.Fatalf("missing summary text in rendered frame: %v", tt.Texts())
	}

	// Clicking a match row invokes OnOpenResource with rel:line.
	if err := tt.Click("Content match pkg/search.go line 3"); err != nil {
		t.Fatalf("click content match row: %v", err)
	}
	if len(opened) != 1 || opened[0] != "pkg/search.go:3" {
		t.Fatalf("opened = %v, want [pkg/search.go:3]", opened)
	}

	// Collapsing file group hides its match rows; clicking again expands.
	if err := tt.Click("File group pkg/search.go"); err != nil {
		t.Fatalf("collapse file group: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Content match pkg/search.go line 3"); ok {
		t.Fatal("match row should be hidden when group is collapsed")
	}
	if err := tt.Click("File group pkg/search.go"); err != nil {
		t.Fatalf("expand file group: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Content match pkg/search.go line 3"); !ok {
		t.Fatal("match row should reappear when group is expanded")
	}

	// Toggle Match case + Match whole word -> narrows from 3 matches to 1.
	if err := tt.Click("Match case"); err != nil {
		t.Fatalf("click Match case: %v", err)
	}
	if err := tt.Click("Match whole word"); err != nil {
		t.Fatalf("click Match whole word: %v", err)
	}
	snap = waitUIContentSearch(t, tabs, tt, "EnsureScoped")
	if snap.TotalMatches != 1 {
		t.Fatalf("case+wholeword got %d matches, want 1", snap.TotalMatches)
	}

	// Enable regex and type invalid pattern -> localized error, no crash.
	if err := tt.Click("Use regular expression"); err != nil {
		t.Fatalf("click regex toggle: %v", err)
	}
	filter = "[invalid"
	tt.Frame()
	if !tt.HasText("Invalid regular expression. Check the syntax and try again.") {
		t.Fatalf("missing invalid regex error copy: %v", tt.Texts())
	}
}

func TestExplorerContentSearchRespectsSearchOptionsAndHostOnly(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	root := t.TempDir()
	writeUIContentFixture(t, root, "visible.txt", "magic_token\n")
	writeUIContentFixture(t, root, ".hidden.txt", "magic_token\n")

	prefs := config.WorkspaceFileSearchPreferences{}
	filter := "magic_token"
	expanded := map[string]bool{}
	cs := &workspacefs.ContentSearch{}
	cs.SetDebounce(0)
	tabs := &Tabs{ContentSearch: cs, searchMode: fileSearchModeContent}
	t.Cleanup(tabs.Dispose)

	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		Filter:        &filter,
		Expanded:      &expanded,
		WorkspaceRoot: root,
		BindingID:     "content-opts-test",
		ThemeID:       "deepseek.light",
		SearchOptions: &WorkspaceSearchOptions{
			Read: func() config.WorkspaceFileSearchPreferences { return prefs.Canonical() },
			Save: func(p config.WorkspaceFileSearchPreferences) bool { prefs = p.Canonical(); return true },
		},
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 360, 560)
	snap := waitUIContentSearch(t, tabs, tt, "magic_token")
	if snap.TotalFiles != 1 {
		t.Fatalf("default hidden=false got %d files, want 1", snap.TotalFiles)
	}

	// Enabling IncludeHidden via preferences refreshes content search.
	prefs.IncludeHidden = true
	snap = waitUIContentSearch(t, tabs, tt, "magic_token")
	if snap.TotalFiles != 2 {
		t.Fatalf("hidden=true got %d files, want 2", snap.TotalFiles)
	}

	// HostOnly without remote content search refuses local read and shows localized message.
	m.HostOnly = true
	tt.Frame()
	if !tt.HasText("Content search is not available for this remote workspace yet.") {
		t.Fatalf("missing HostOnly unavailable message: %v", tt.Texts())
	}
	if tabs.ContentSearch.View().TotalMatches != 0 {
		t.Fatal("HostOnly should not expose local matches")
	}
}

func TestContentSearchMatchPreservesUnsavedDraftAndSingleFileFind(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	root := t.TempDir()
	rel := "draft.go"
	original := "line1\nline2\nline3 target\nline4\n"
	writeUIContentFixture(t, root, rel, original)

	selected := rel
	preview := original
	draft := "line1 edited\nline2\nline3 target\nline4\n"
	editing := true
	tabs := &Tabs{
		Root: root,
		Workspaces: map[string]*WorkspaceTabs{
			filepath.Clean(root): {
				Active: rel,
				Open: []*FileTab{{
					Path:      rel,
					Preview:   original,
					Draft:     draft,
					Editing:   true,
					findOpen:  true,
					findQuery: "line2",
				}},
			},
		},
	}
	t.Cleanup(tabs.Dispose)

	m := Model{
		WorkspaceRoot: root,
		SelectedFile:  &selected,
		Preview:       &preview,
		EditDraft:     &draft,
		Editing:       &editing,
		Tabs:          tabs,
		ThemeID:       "deepseek.light",
	}

	openContentSearchMatch(m, rel, 3)

	tab := selectedTab(m)
	if tab == nil {
		t.Fatal("expected selected tab")
	}
	if draft != "line1 edited\nline2\nline3 target\nline4\n" || tab.Draft != draft {
		t.Fatalf("unsaved draft was altered: model=%q tab=%q", draft, tab.Draft)
	}
	if tab.revealLine != 3 {
		t.Fatalf("revealLine = %d, want 3", tab.revealLine)
	}
	if !tab.findOpen || tab.findQuery != "line2" {
		t.Fatalf("single-file find state disturbed: open=%v query=%q", tab.findOpen, tab.findQuery)
	}
}
