package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/testwait"
	"whaleisle/internal/ui/i18n"
)

func TestWorkspaceSearchOptionsThroughNativeExplorer(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	prefs := config.WorkspaceFileSearchPreferences{}
	var filter string
	expanded := map[string]bool{}
	tabs := &Tabs{}
	t.Cleanup(tabs.Dispose)
	requests := make(chan api.WorkspaceFileSearchRequest, 8)
	opened := ""
	m := Model{TreeOnly: true, Tabs: tabs, Filter: &filter, Expanded: &expanded, WorkspaceRoot: t.TempDir(), BindingID: "files-search-test",
		OnOpenResource: func(path string) error { opened = path; return nil },
		SearchOptions: &WorkspaceSearchOptions{Generation: 17,
			Read: func() config.WorkspaceFileSearchPreferences { return prefs.Canonical() },
			Save: func(p config.WorkspaceFileSearchPreferences) bool { prefs = p.Canonical(); return true },
			Find: func(ctx context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
				requests <- req
				return api.WorkspaceFileSearchResult{Incomplete: true, Matches: []api.WorkspaceFileSearchResultMatchesItem{
					{Path: "fixtures/note.txt", Type: "file"}, {Path: "fixtures", Type: "directory"},
					{Path: ".git/config", Type: "file"},
				}}, nil
			},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 380, 520)
	if err := tt.Click("Files options"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Search options…"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Include hidden entries"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Respect .gitignore"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Exclusion path"); err != nil {
		t.Fatal(err)
	}
	tt.Type("cache/generated")
	tt.Key(0, ui.KeyEnter)
	if err := tt.Click(i18n.T(i18n.KeyFilesFilter)); err != nil {
		t.Fatal(err)
	}
	tt.Type("note")
	select {
	case req := <-requests:
		if req.Query != "note" || !req.IncludeHidden || req.RespectGitignore || !slices.Contains(req.ExcludedPaths, "cache/generated") {
			t.Fatalf("wrong search request: %+v", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("native Files search was not dispatched within 5s (filter=%q prefs=%+v search=%+v)", filter, prefs, tabs.Search.View())
	}
	testwait.Until(t, testwait.Wait{
		What:   "native Files search results to arrive",
		Budget: 5 * time.Second,
		State: func() string {
			return fmt.Sprintf("search=%+v", tabs.Search.View())
		},
	}, func() bool {
		snap := tabs.Search.View()
		return !snap.Busy && snap.Total != 0
	})
	tt.Frame()
	if _, ok := tt.Find("Only partial results are available. Try a more specific search."); !ok {
		t.Fatal("search hid the host's incomplete-results warning")
	}
	if _, ok := tt.Find("File result .git/config"); ok {
		t.Fatal("a filtered result became openable")
	}
	if err := tt.Click("File result fixtures/note.txt"); err != nil || opened != "fixtures/note.txt" {
		t.Fatalf("did not open exact safe search result: %v / %q", err, opened)
	}
	if err := tt.Click("Folder result: fixtures"); err != nil || filter != "" || !expanded["fixtures"] {
		t.Fatalf("directory result did not reveal the file tree: %v / %q / %+v", err, filter, expanded)
	}
	if err := tt.Click("Restore search defaults"); err != nil {
		t.Fatal(err)
	}
	if prefs.IncludeHidden || prefs.IgnoreGitignore || prefs.Rules != nil {
		t.Fatalf("restore left current filters: %+v", prefs)
	}
}

func TestFilesSearchInvalidatedOnRefreshWatchAndSave(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "alpha.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	tabs := &Tabs{Tree: &workspacefs.DirectoryTree{}, Search: &workspacefs.Search{}}
	t.Cleanup(tabs.Dispose)

	waitSearch := func(want string) {
		t.Helper()
		testwait.Until(t, testwait.Wait{
			What:   fmt.Sprintf("workspace search to find %q", want),
			Budget: 5 * time.Second,
			State: func() string {
				return fmt.Sprintf("snapshot=%+v", tabs.Search.View())
			},
		}, func() bool {
			snap := tabs.Search.View()
			return !snap.Busy && slices.Contains(snap.Paths, want)
		})
	}

	// Initial local search builds index with alpha.txt.
	tabs.Search.EnsureHostOnly("b1", root, "txt", nil, nil, false)
	waitSearch("alpha.txt")

	// 1. RefreshExplorer invalidates index so newly created beta.txt is discovered.
	if err := os.WriteFile(filepath.Join(root, "beta.txt"), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	RefreshExplorer(Model{Tabs: tabs, WorkspaceRoot: root, BindingID: "b1"})
	tabs.Search.EnsureHostOnly("b1", root, "txt", nil, nil, false)
	waitSearch("beta.txt")

	// 2. Directory watch callback invalidates search index so gamma.txt is discovered.
	if err := os.WriteFile(filepath.Join(root, "gamma.txt"), []byte("g"), 0o600); err != nil {
		t.Fatal(err)
	}
	var watchNotified atomic.Int32
	wrapped := watchDirectoryWithSearchInvalidation(tabs, func(_ context.Context, _ string, changed func()) error {
		changed()
		return nil
	})
	if err := wrapped(context.Background(), "", func() { watchNotified.Add(1) }); err != nil {
		t.Fatal(err)
	}
	if watchNotified.Load() != 1 {
		t.Fatalf("expected underlying watch callback to run once, got %d", watchNotified.Load())
	}
	tabs.Search.EnsureHostOnly("b1", root, "txt", nil, nil, false)
	waitSearch("gamma.txt")

	// 3. saveDraft invalidates search index after writing a file.
	if err := os.WriteFile(filepath.Join(root, "delta.txt"), []byte("d"), 0o600); err != nil {
		t.Fatal(err)
	}
	selected := "alpha.txt"
	preview := "hello"
	draft := "hello updated"
	status := ""
	saveModel := Model{
		Tabs:          tabs,
		WorkspaceRoot: root,
		BindingID:     "b1",
		SelectedFile:  &selected,
		Preview:       &preview,
		EditDraft:     &draft,
		EditStatus:    &status,
		OnSaveEdit: func(rel, text string) error {
			return os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(text), 0o600)
		},
	}
	if err := saveDraft(saveModel); err != nil {
		t.Fatal(err)
	}
	tabs.Search.EnsureHostOnly("b1", root, "txt", nil, nil, false)
	waitSearch("delta.txt")
}
