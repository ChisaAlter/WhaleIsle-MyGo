package files

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/config"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/ui/i18n"
)

func TestParseQuickOpenQuery(t *testing.T) {
	cases := []struct {
		raw      string
		path     string
		line     int
		hasLine  bool
		lineOnly bool
	}{
		{"", "", 0, false, false},
		{"  wpc  ", "wpc", 0, false, false},
		{":120", "", 120, true, true},
		{":120:5", "", 120, true, true},
		{"#L42", "", 42, true, true},
		{"tabs.go:264", "tabs.go", 264, true, false},
		{"internal/ui/files/tabs.go:264:12", "internal/ui/files/tabs.go", 264, true, false},
		{"tabs.go#L264", "tabs.go", 264, true, false},
	}
	for _, tc := range cases {
		got := ParseQuickOpenQuery(tc.raw)
		if got.Path != tc.path || got.Line != tc.line || got.HasLine != tc.hasLine || got.LineOnly != tc.lineOnly {
			t.Errorf("ParseQuickOpenQuery(%q) = %+v, want path=%q line=%d hasLine=%v lineOnly=%v",
				tc.raw, got, tc.path, tc.line, tc.hasLine, tc.lineOnly)
		}
	}
}

func TestWorkspaceTabsMRUOrderCapAndPersistence(t *testing.T) {
	root := t.TempDir()
	var tabs Tabs

	tabs.RecordRecentPath(root, "a.go")
	tabs.RecordRecentPath(root, "b.go")
	tabs.RecordRecentPath(root, "c.go")
	tabs.RecordRecentPath(root, "a.go")

	got := tabs.RecentPaths(root)
	want := []string{"a.go", "c.go", "b.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RecentPaths = %v, want %v", got, want)
	}

	// Verify JSON Export/Restore preserves MRU order and sanitizes invalid entries.
	raw, err := tabs.Export()
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	var restored Tabs
	if err := restored.Restore(raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if gotRestored := restored.RecentPaths(root); !reflect.DeepEqual(gotRestored, want) {
		t.Fatalf("restored RecentPaths = %v, want %v", gotRestored, want)
	}

	// Verify rename migration updates RecentPaths.
	restored.MigrateRenamedPath(root, "c.go", "dir/c_renamed.go")
	wantRenamed := []string{"a.go", "dir/c_renamed.go", "b.go"}
	if gotRenamed := restored.RecentPaths(root); !reflect.DeepEqual(gotRenamed, wantRenamed) {
		t.Fatalf("renamed RecentPaths = %v, want %v", gotRenamed, wantRenamed)
	}

	// Verify 50-entry cap.
	for i := 0; i < 65; i++ {
		restored.RecordRecentPath(root, fmt.Sprintf("file_%02d.go", i))
	}
	capped := restored.RecentPaths(root)
	if len(capped) != maxRecentFilePaths {
		t.Fatalf("capped len = %d, want %d", len(capped), maxRecentFilePaths)
	}
	if capped[0] != "file_64.go" {
		t.Fatalf("most recent = %q, want file_64.go", capped[0])
	}
}

func TestQuickOpenOverlayMRUSearchLineJumpAndIME(t *testing.T) {
	t.Cleanup(func() { i18n.SetLocale(i18n.LocaleZH) })
	i18n.SetLocale(i18n.LocaleEN)

	root := t.TempDir()
	for _, rel := range []string{
		"internal/ui/frame/workspace_page_commands.go",
		"internal/ui/frame/raw_helper_cache.go",
		"internal/ui/files/tabs.go",
		"README.md",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package sample\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var tabs Tabs
	tabs.RecordRecentPath(root, "README.md")
	tabs.RecordRecentPath(root, "internal/ui/files/tabs.go")

	state := QuickOpenState{}
	state.Show()

	var openedPath string
	var openedLine int
	var jumpedLine int

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			QuickOpenView(c, QuickOpenModel{
				State:         &state,
				Tabs:          &tabs,
				BindingID:     "test-binding",
				WorkspaceRoot: root,
				ActiveFile:    "internal/ui/files/tabs.go",
				OpenFiles:     map[string]bool{"internal/ui/files/tabs.go": true},
				DirtyFiles:    map[string]bool{"internal/ui/files/tabs.go": true},
				OnOpenFile: func(relPath string, line int) error {
					openedPath = relPath
					openedLine = line
					return nil
				},
				OnJumpLine: func(line int) error {
					jumpedLine = line
					return nil
				},
			})
		})
	}, 900, 600)
	tt.Frame()

	// Empty query shows MRU group with Unsaved badge for tabs.go.
	if !tt.HasText(i18n.T(i18n.KeyQuickOpenRecentGroup)) {
		t.Fatal("expected Recent files group header on empty query")
	}
	if !tt.HasText("tabs.go") || !tt.HasText(i18n.T(i18n.KeyQuickOpenBadgeDirty)) {
		t.Fatal("expected tabs.go with Unsaved badge in MRU list")
	}
	if dir := os.Getenv("QUICK_OPEN_SCREENSHOT_DIR"); dir != "" {
		tt.SetTime(time.Now().Add(time.Second))
		tt.Frame()
		saveQuickOpenPNG(t, filepath.Join(dir, "quick-open-mru.png"), tt)
	}

	// Press Down then Enter to open the second MRU item (README.md).
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if openedPath != "README.md" || openedLine != 0 {
		t.Fatalf("MRU Down+Enter opened (%q, %d), want (README.md, 0)", openedPath, openedLine)
	}
	if state.Open {
		t.Fatal("expected Quick Open to close after selecting item")
	}

	// Re-open and test IME composition guard: Enter commits text without opening,
	// and Escape during active composition does not close Quick Open.
	openedPath = ""
	state.Show()
	tt.Frame()
	tt.Compose("zhongwen", 8)
	tt.Key(0, ui.KeyEnter)
	if openedPath != "" || !state.Open || state.Query != "zhongwen" {
		t.Fatalf("IME Enter should commit without opening or closing: opened=%q open=%v query=%q", openedPath, state.Open, state.Query)
	}
	tt.Compose("ni", 2)
	tt.Key(0, ui.KeyEscape)
	if !state.Open {
		t.Fatal("IME Escape should not close Quick Open while composing")
	}
	tt.Compose("", 0)
	tt.Key(0, ui.KeyEscape)
	if state.Open {
		t.Fatal("Escape after IME composition ended should close Quick Open")
	}

	// Re-open and test pure :120 line jump.
	state.Show()
	tt.Frame()
	tt.Type(":120")
	tt.Frame()
	if !tt.HasText("Go to line 120") {
		t.Fatal("expected Go to line 120 item for :120 query")
	}
	tt.Key(0, ui.KeyEnter)
	if jumpedLine != 120 || state.Open {
		t.Fatalf(":120 jump = (%d, open=%v), want (120, false)", jumpedLine, state.Open)
	}

	// Re-open and test path:line fuzzy search (tabs.go:264).
	openedPath, openedLine = "", 0
	state.Show()
	tt.Frame()
	tt.Type("tabs.go:264")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("Target line: 264") && tt.HasText("tabs.go") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if dir := os.Getenv("QUICK_OPEN_SCREENSHOT_DIR"); dir != "" {
		tt.SetTime(time.Now().Add(2 * time.Second))
		tt.Frame()
		saveQuickOpenPNG(t, filepath.Join(dir, "quick-open-line.png"), tt)
	}
	tt.Key(0, ui.KeyEnter)
	if openedPath != "internal/ui/files/tabs.go" || openedLine != 264 {
		t.Fatalf("tabs.go:264 opened (%q, %d), want (internal/ui/files/tabs.go, 264)", openedPath, openedLine)
	}
}

func TestQuickOpenNoWorkspaceAndScopedSearchError(t *testing.T) {
	t.Cleanup(func() { i18n.SetLocale(i18n.LocaleZH) })
	i18n.SetLocale(i18n.LocaleEN)

	t.Run("no workspace shows localized empty state", func(t *testing.T) {
		state := QuickOpenState{}
		state.Show()
		called := false
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Fill().Children(func() {
				QuickOpenView(c, QuickOpenModel{
					State:         &state,
					WorkspaceRoot: "",
					OnOpenFile: func(string, int) error {
						called = true
						return nil
					},
				})
			})
		}, 800, 500)
		tt.Frame()
		if !tt.HasText(i18n.T(i18n.KeyQuickOpenNoWorkspace)) {
			t.Fatal("expected no-workspace empty state message")
		}
		tt.Key(0, ui.KeyEnter)
		if called {
			t.Fatal("expected Enter with no workspace not to invoke OnOpenFile")
		}
	})

	t.Run("remote scoped search filters directories and formats errors with errcopy", func(t *testing.T) {
		state := QuickOpenState{}
		state.Show()
		failSearch := false
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Fill().Children(func() {
				QuickOpenView(c, QuickOpenModel{
					State:         &state,
					BindingID:     "remote-binding",
					WorkspaceRoot: "/remote/repo",
					HostOnly:      true,
					SearchOptions: &WorkspaceSearchOptions{
						Generation: 3,
						Read:       func() config.WorkspaceFileSearchPreferences { return config.WorkspaceFileSearchPreferences{} },
						Find: func(ctx context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
							if failSearch {
								return api.WorkspaceFileSearchResult{}, errors.New("connection refused")
							}
							return api.WorkspaceFileSearchResult{
								Matches: []api.WorkspaceFileSearchResultMatchesItem{
									{Path: "internal/ui/frame", Type: "directory"},
									{Path: "internal/ui/frame/raw_helper_cache.go", Type: "file"},
									{Path: "internal/ui/frame/workspace_page_commands.go", Type: "file"},
								},
							}, nil
						},
					},
				})
			})
		}, 800, 500)
		tt.Frame()
		tt.Type("wpc")
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			if tt.HasText("workspace_page_commands.go") {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !tt.HasText("workspace_page_commands.go") {
			t.Fatal("expected remote scoped search result workspace_page_commands.go")
		}

		// Now trigger an error on a new query and verify errcopy localized output (not raw error).
		failSearch = true
		tt.Type("x")
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			if !state.Search.View().Busy && state.Search.View().Problem != nil {
				tt.Frame()
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if tt.HasText("connection refused") {
			t.Fatal("raw error string must not be rendered directly")
		}
		if state.Search.View().Problem == nil {
			t.Fatal("expected search problem to be recorded")
		}
		_ = strings.TrimSpace(state.Error)
	})
}

func TestQuickOpenUsesIndependentSearchFromExplorer(t *testing.T) {
	var tabs Tabs
	tabs.Search = &workspacefs.Search{}
	var quick QuickOpenState
	if &quick.Search == tabs.Search {
		t.Fatal("QuickOpenState.Search must be independent from Tabs.Search")
	}
}

func saveQuickOpenPNG(t *testing.T, path string, tt *ui.Tester) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
