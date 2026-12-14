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

func waitContentReplaceIdle(t *testing.T, tabs *Tabs, tt *ui.Tester) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if !isContentReplaceBusy(tabs) {
			tt.Frame()
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for content replace runner to finish")
}

func TestContentSearchSameLineThreeMatchesAndGlobFilterUI(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	root := t.TempDir()
	writeUIContentFixture(t, root, "internal/ui/multi.go", "package ui\n// foo and foo and foo\n")
	writeUIContentFixture(t, root, "internal/ui/multi_test.go", "package ui\n// foo\n")
	writeUIContentFixture(t, root, "docs/notes.md", "foo\n")

	filter := "foo"
	expanded := map[string]bool{}
	cs := &workspacefs.ContentSearch{}
	cs.SetDebounce(0)
	tabs := &Tabs{
		ContentSearch:   cs,
		searchMode:      fileSearchModeContent,
		contentGlobOpen: true,
	}
	t.Cleanup(tabs.Dispose)

	var opened []string
	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		Filter:        &filter,
		Expanded:      &expanded,
		WorkspaceRoot: root,
		BindingID:     "content-multi-glob-test",
		ThemeID:       "deepseek.light",
		OnOpenResource: func(path string) error {
			opened = append(opened, path)
			return nil
		},
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 420, 620)
	tabs.contentIncludeGlob = "internal/**/*.go"
	tabs.contentExcludeGlob = "**/*_test.go"
	snap := waitUIContentSearch(t, tabs, tt, "foo")
	if snap.TotalFiles != 1 || snap.TotalMatches != 3 {
		t.Fatalf("got %d files / %d matches, want 1 / 3", snap.TotalFiles, snap.TotalMatches)
	}
	if !tt.HasText("3 matches · 1 files") {
		t.Fatalf("missing summary text: %v", tt.Texts())
	}

	// Clicking the 2nd and 3rd occurrences on line 2 opens with exact column.
	if err := tt.Click("Content match internal/ui/multi.go line 2 col 12"); err != nil {
		t.Fatalf("click col 12 match: %v", err)
	}
	if err := tt.Click("Content match internal/ui/multi.go line 2 col 20"); err != nil {
		t.Fatalf("click col 20 match: %v", err)
	}
	if len(opened) != 2 || opened[0] != "internal/ui/multi.go:2:12" || opened[1] != "internal/ui/multi.go:2:20" {
		t.Fatalf("opened = %v, want col 12 and col 20", opened)
	}

	// Invalid glob shows bilingual error copy without crashing.
	tabs.contentIncludeGlob = "[invalid"
	tt.Frame()
	if !tt.HasText("Invalid file filter glob pattern. Check brackets or wildcards and try again.") {
		t.Fatalf("missing invalid glob copy: %v", tt.Texts())
	}
}

func TestContentSearchBatchReplaceTabsSyncAndUndoConflict(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	root := t.TempDir()
	writeUIContentFixture(t, root, "f1.go", "package p\nvar a = oldSym\n")
	writeUIContentFixture(t, root, "f2.go", "package p\nvar b = oldSym\n")
	writeUIContentFixture(t, root, "f3.go", "package p\nvar c = oldSym\n")
	writeUIContentFixture(t, root, "f4.go", "package p\nvar d = oldSym\n")
	writeUIContentFixture(t, root, "f5.go", "package p\nvar e = oldSym\n")

	f1Orig := "package p\nvar a = oldSym\n"
	f2Orig := "package p\nvar b = oldSym\n"
	f2DirtyDraft := "package p\nvar b = oldSym // unsaved\n"

	selected := "f1.go"
	preview := f1Orig
	draft := f1Orig
	editing := true
	filter := "oldSym"
	expanded := map[string]bool{}
	cs := &workspacefs.ContentSearch{}
	cs.SetDebounce(0)

	cleanTab := &FileTab{
		Path:           "f1.go",
		Preview:        f1Orig,
		Draft:          f1Orig,
		Editing:        true,
		findCacheValid: true,
		saveRevision:   1,
	}
	dirtyTab := &FileTab{
		Path:    "f2.go",
		Preview: f2Orig,
		Draft:   f2DirtyDraft,
		Editing: true,
	}
	tabs := &Tabs{
		Root: root,
		Workspaces: map[string]*WorkspaceTabs{
			filepath.Clean(root): {
				Active: "f1.go",
				Open:   []*FileTab{cleanTab, dirtyTab},
			},
		},
		ContentSearch:       cs,
		searchMode:          fileSearchModeContent,
		contentReplaceOpen:  true,
		contentReplaceQuery: "newSym",
	}
	t.Cleanup(tabs.Dispose)

	m := Model{
		Tabs:          tabs,
		Filter:        &filter,
		Expanded:      &expanded,
		SelectedFile:  &selected,
		Preview:       &preview,
		EditDraft:     &draft,
		Editing:       &editing,
		WorkspaceRoot: root,
		BindingID:     "content-batch-replace-test",
		ThemeID:       "deepseek.light",
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 640, 720)
	snap := waitUIContentSearch(t, tabs, tt, "oldSym")
	if snap.TotalFiles != 5 || snap.TotalMatches != 5 {
		t.Fatalf("got %d files / %d matches, want 5 / 5", snap.TotalFiles, snap.TotalMatches)
	}

	// Open confirm dialog and verify dirty tab warning is shown.
	if err := tt.Click("Replace all"); err != nil {
		t.Fatalf("click Replace all: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Confirm batch replace") || !tt.HasText("f2.go") {
		t.Fatalf("expected confirm dialog listing dirty tab f2.go: %v", tt.Texts())
	}

	// Confirm with default (applyToDirty=false): replaces 4 clean files, skips f2.go.
	if err := tt.Click("Replace"); err != nil {
		t.Fatalf("click Replace confirm: %v", err)
	}
	waitContentReplaceIdle(t, tabs, tt)

	// Clean open tab f1.go refreshed automatically without conflict banner.
	if cleanTab.Preview != "package p\nvar a = newSym\n" || cleanTab.Draft != "package p\nvar a = newSym\n" {
		t.Fatalf("cleanTab not refreshed: preview=%q draft=%q", cleanTab.Preview, cleanTab.Draft)
	}
	if preview != "package p\nvar a = newSym\n" || draft != "package p\nvar a = newSym\n" {
		t.Fatalf("active model not refreshed: preview=%q draft=%q", preview, draft)
	}
	if cleanTab.saveRevision <= 1 || cleanTab.hasConflict || cleanTab.findCacheValid {
		t.Fatalf("cleanTab sync invariants failed: rev=%d conflict=%v findCache=%v", cleanTab.saveRevision, cleanTab.hasConflict, cleanTab.findCacheValid)
	}

	// Dirty open tab f2.go kept its draft and disk content untouched.
	if dirtyTab.Draft != f2DirtyDraft {
		t.Fatalf("dirtyTab draft altered: %q", dirtyTab.Draft)
	}
	gotF2Disk, _ := os.ReadFile(filepath.Join(root, "f2.go"))
	if string(gotF2Disk) != f2Orig {
		t.Fatalf("dirty file f2.go disk was overwritten: %q", string(gotF2Disk))
	}
	if !tt.HasText("skipped 1 dirty files") {
		t.Fatalf("expected skipped dirty file notice: %v", tt.Texts())
	}

	// Externally edit f3.go before clicking Undo last replace.
	f3Path := filepath.Join(root, "f3.go")
	if err := os.WriteFile(f3Path, []byte("package p\nvar c = newSym // external\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Undo last replace"); err != nil {
		t.Fatalf("click Undo last replace: %v", err)
	}
	waitContentReplaceIdle(t, tabs, tt)

	// f1.go, f4.go, f5.go restored; f3.go skipped with conflict notice.
	gotF1Disk, _ := os.ReadFile(filepath.Join(root, "f1.go"))
	if string(gotF1Disk) != f1Orig || cleanTab.Preview != f1Orig {
		t.Fatalf("f1.go not restored: disk=%q tab=%q", string(gotF1Disk), cleanTab.Preview)
	}
	gotF3Disk, _ := os.ReadFile(f3Path)
	if string(gotF3Disk) != "package p\nvar c = newSym // external\n" {
		t.Fatalf("externally modified f3.go was overwritten: %q", string(gotF3Disk))
	}
	if !tt.HasText("f3.go") {
		t.Fatalf("expected undo conflict notice naming f3.go: %v", tt.Texts())
	}

	// Now test opt-in "Also apply to unsaved drafts" on dirtyTab.
	snap = waitUIContentSearch(t, tabs, tt, "oldSym")
	if snap.TotalMatches == 0 {
		t.Fatal("expected matches after undo")
	}
	if err := tt.Click("Replace all"); err != nil {
		t.Fatalf("click Replace all (2nd): %v", err)
	}
	tt.Frame()
	if err := tt.Click("Also apply to unsaved drafts"); err != nil {
		t.Fatalf("check Also apply to unsaved drafts: %v", err)
	}
	if err := tt.Click("Replace"); err != nil {
		t.Fatalf("click Replace confirm (2nd): %v", err)
	}
	waitContentReplaceIdle(t, tabs, tt)
	if dirtyTab.Draft != "package p\nvar b = newSym // unsaved\n" {
		t.Fatalf("dirtyTab draft not updated when opt-in checked: %q", dirtyTab.Draft)
	}
	gotF2Disk, _ = os.ReadFile(filepath.Join(root, "f2.go"))
	if string(gotF2Disk) != f2Orig {
		t.Fatalf("dirtyTab opt-in must not overwrite disk file: %q", string(gotF2Disk))
	}
}

func TestContentSearchHostOnlyDisablesBatchReplace(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	root := t.TempDir()
	writeUIContentFixture(t, root, "local.go", "package p\nvar x = secret\n")

	filter := "secret"
	expanded := map[string]bool{}
	cs := &workspacefs.ContentSearch{}
	cs.SetDebounce(0)
	tabs := &Tabs{
		ContentSearch:       cs,
		searchMode:          fileSearchModeContent,
		contentReplaceOpen:  true,
		contentReplaceQuery: "redacted",
	}
	t.Cleanup(tabs.Dispose)

	m := Model{
		TreeOnly:      true,
		HostOnly:      true,
		Tabs:          tabs,
		Filter:        &filter,
		Expanded:      &expanded,
		WorkspaceRoot: root,
		BindingID:     "content-hostonly-replace-test",
		ThemeID:       "deepseek.light",
	}

	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 420, 560)
	tt.Frame()

	if !tt.HasText("Remote workspace is read-only; batch replace is unavailable.") {
		t.Fatalf("missing HostOnly read-only replace notice: %v", tt.Texts())
	}
	_ = tt.Click("Replace all")
	tt.Frame()
	if tabs.contentReplaceConfirm != nil {
		t.Fatal("HostOnly must not open batch replace confirmation dialog")
	}
	got, _ := os.ReadFile(filepath.Join(root, "local.go"))
	if string(got) != "package p\nvar x = secret\n" {
		t.Fatalf("HostOnly touched local file: %q", string(got))
	}
}
