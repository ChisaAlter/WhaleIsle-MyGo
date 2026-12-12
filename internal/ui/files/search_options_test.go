package files

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/dsh/api"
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
	case <-time.After(time.Second):
		t.Fatal("native Files search was not dispatched")
	}
	deadline := time.Now().Add(time.Second)
	for {
		snap := tabs.Search.View()
		if !snap.Busy && snap.Total != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no search result: %+v", snap)
		}
		time.Sleep(time.Millisecond)
	}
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
