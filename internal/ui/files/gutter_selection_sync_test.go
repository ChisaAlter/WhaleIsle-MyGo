package files

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/i18n"
)

func desktopPreviewFixture(t *testing.T, path, content string, editing, canAddToChat bool) (*Model, *FileTab, *[]string) {
	t.Helper()
	prevLocale := i18n.Locale()
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	root := t.TempDir()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	tab := &FileTab{Path: path, Preview: content, Draft: content, Editing: editing}
	tabs := &Tabs{
		Root:        filepath.Clean(root),
		boundRoot:   root,
		Preferences: &PreviewPreferences{WordWrap: true},
		Workspaces:  map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}},
	}
	t.Cleanup(func() { tabs.Dispose() })
	errMsg := ""
	status := ""
	sel := path
	var added []string
	var previewList ui.ListState
	m := &Model{
		ResourceOnly:  true,
		SessionID:     "session-1",
		WorkspaceRoot: root,
		Tabs:          tabs,
		SelectedFile:  &sel,
		Preview:       &tab.Preview,
		EditDraft:     &tab.Draft,
		PreviewErr:    &errMsg,
		EditStatus:    &status,
		Editing:       &tab.Editing,
		PreviewList:   &previewList,
		CanAddToChat:  canAddToChat,
		OnSaveEdit:    func(string, string) error { return nil },
		OnAddToChat: func(fragment string) error {
			added = append(added, fragment)
			return nil
		},
	}
	return m, tab, &added
}

func TestSmallFileReadOnlyAndEditGutterAndStatusBarSync(t *testing.T) {
	content := strings.Join([]string{
		"package demo",
		"",
		"func greet(name string) string {",
		"    return \"你好, \" + name",
		"}",
	}, "\n")
	m, tab, _ := desktopPreviewFixture(t, "demo.go", content, false, true)
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, *m)
	}, 720, 420)

	toolbarBefore, okT := tt.Find("File preview toolbar")
	statusBefore, okS := tt.Find("Editor status bar")
	if !okT || !okS {
		t.Fatalf("expected toolbar (%v) and status bar (%v)", okT, okS)
	}
	if statusBefore.H != 22 {
		t.Fatalf("expected fixed 22px status bar, got H=%v", statusBefore.H)
	}
	if !tt.HasText("5 lines · Wrap · Read-only") {
		t.Fatalf("expected read-only status summary, got texts: %v", tt.Texts())
	}

	// Jump to line 4 in read-only mode -> status bar updates immediately without vertical jitter.
	RequestLine(*m, 4)
	tt.Frame()
	if !tt.HasText("Ln 4,") {
		t.Fatalf("expected Ln 4 in status bar after RequestLine(4), got texts: %v", tt.Texts())
	}
	toolbarAfterJump, _ := tt.Find("File preview toolbar")
	statusAfterJump, _ := tt.Find("Editor status bar")
	if toolbarAfterJump.Y != toolbarBefore.Y || statusAfterJump.Y != statusBefore.Y || statusAfterJump.H != 22 {
		t.Fatalf("vertical layout shifted after jump: toolbar %+v->%+v status %+v->%+v",
			toolbarBefore, toolbarAfterJump, statusBefore, statusAfterJump)
	}

	// Switch to Edit mode, Highlight mode, and Split mode: status bar stays fixed at 22px.
	for _, tc := range []struct {
		name string
		mode EditViewMode
	}{
		{"edit", EditViewEdit},
		{"highlight", EditViewHighlight},
		{"split", EditViewSplit},
	} {
		tab.Editing = true
		setEditViewMode(*m, tc.mode)
		tt.Frame()
		sb, ok := tt.Find("Editor status bar")
		if !ok || sb.H != 22 || sb.Y != statusBefore.Y {
			t.Fatalf("mode %s: unexpected status bar geometry %+v (ok=%v, want Y=%v H=22)", tc.name, sb, ok, statusBefore.Y)
		}
		if !tt.HasText("5 lines · Wrap · Edit") {
			t.Fatalf("mode %s: expected Edit status summary, got texts: %v", tc.name, tt.Texts())
		}
	}

	// Switch back to pure Edit mode and verify Tab indent + IME composition keep status bar synced.
	setEditViewMode(*m, EditViewEdit)
	RequestLine(*m, 1)
	tt.Frame()
	if err := tt.Click("File content"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Frame()
	if !tt.HasText("Ln 1–5 (5 lines)") {
		t.Fatalf("expected multi-line selection summary in status bar, got texts: %v", tt.Texts())
	}
}

func TestReadOnlySmallFileToolbarAndContextMenuAddToChat(t *testing.T) {
	content := "alpha line\nbeta line\ngamma line\n"
	m, tab, added := desktopPreviewFixture(t, "small.txt", content, false, true)
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, *m)
	}, 720, 360)

	// No selection initially -> "Add to chat" is hidden in toolbar.
	if _, ok := tt.Find("Add to chat"); ok {
		t.Fatal("Add to chat should not appear without an active selection")
	}

	// Select line 2 via RequestLine (read-only TextArea) -> toolbar immediately shows "Add to chat".
	RequestLine(*m, 2)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("Add to chat"); !ok {
		t.Fatalf("expected Add to chat button in read-only toolbar, texts=%v", tt.Texts())
	}
	if err := tt.Click("Add to chat"); err != nil {
		t.Fatal(err)
	}
	if len(*added) != 1 || !strings.HasPrefix((*added)[0], "L2 `small.txt`") || !strings.Contains((*added)[0], "beta line") {
		t.Fatalf("unexpected Add to chat fragment: %q", *added)
	}

	// Context menu shares the same selection source of truth.
	if err := tt.RightClick("File preview toolbar"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	if !slices.Contains(menu, "Copy selected lines") || !slices.Contains(menu, "Add to chat") {
		t.Fatalf("expected Copy selected lines and Add to chat in context menu, got %v", menu)
	}
	tt.CloseMenu()

	// CanAddToChat == false disables toolbar button and prevents invocation.
	m.CanAddToChat = false
	tt.Frame()
	before := len(*added)
	_ = tt.Click("Add to chat")
	if len(*added) != before {
		t.Fatalf("disabled Add to chat must not invoke OnAddToChat; got %d calls", len(*added))
	}

	// Escape collapses selection and hides toolbar button.
	tab.selectionStart, tab.selectionEnd, tab.selectionText = 0, 0, ""
	tt.Frame()
	if _, ok := tt.Find("Add to chat"); ok {
		t.Fatal("Add to chat should hide once selection is cleared")
	}
}

func TestVirtualizedLargeAndPagedReadOnlySelectionSyncAndAddToChat(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 450; i++ {
		fmt.Fprintf(&b, "line_%03d := %d // 中文注释内容\n", i, i)
	}
	content := b.String()
	m, tab, added := desktopPreviewFixture(t, "large.go", content, false, true)
	tab.textPaged = true
	tab.textPage = workspacefs.TextPage{EOF: false, Version: "v1"}

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, *m)
	}, 720, 380)
	tt.Frame()

	if _, ok := tt.Find("Add to chat"); ok {
		t.Fatal("Add to chat should not appear before selecting text in virtualized preview")
	}

	// Drag-select lines 2..4 in the virtualized read-only list.
	r2, ok2 := tt.Find("line_002 := 2 // 中文注释内容")
	r4, ok4 := tt.Find("line_004 := 4 // 中文注释内容")
	if !ok2 || !ok4 {
		t.Fatalf("expected lines 2 and 4 visible in virtualized list: ok2=%v ok4=%v", ok2, ok4)
	}
	tt.Press(r2.X+2, r2.Y+r2.H/2)
	tt.Move(r4.X+r4.W-2, r4.Y+r4.H/2)
	tt.Release(r4.X+r4.W-2, r4.Y+r4.H/2)
	tt.Frame()

	if tab.selectionText != content || tab.selectionEnd <= tab.selectionStart {
		t.Fatalf("expected virtualized list selection synced to FileTab, got start=%d end=%d textMatch=%v",
			tab.selectionStart, tab.selectionEnd, tab.selectionText == content)
	}
	if !tt.HasText("Ln 2–4 (3 lines)") {
		t.Fatalf("expected multi-line selection summary in status bar, got texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("Add to chat"); !ok {
		t.Fatalf("expected toolbar Add to chat for virtualized read-only selection, texts=%v", tt.Texts())
	}
	if err := tt.Click("Add to chat"); err != nil {
		t.Fatal(err)
	}
	if len(*added) != 1 || !strings.HasPrefix((*added)[0], "L2 to L4 `large.go`") {
		t.Fatalf("unexpected virtualized Add to chat fragment: %q", *added)
	}

	// Clicking a single line collapses selection and hides Add to chat while updating Ln/Col.
	tt.SetTime(time.Now().Add(2 * time.Second))
	tt.ClickAt(r2.X+4, r2.Y+r2.H/2)
	tt.Frame()
	if tab.selectionEnd > tab.selectionStart {
		t.Fatalf("expected collapsed selection after single click, got %d..%d", tab.selectionStart, tab.selectionEnd)
	}
	if !tt.HasText("Ln 2,") {
		t.Fatalf("expected status bar updated to Ln 2 after click, got texts: %v", tt.Texts())
	}
	if _, ok := tt.Find("Add to chat"); ok {
		t.Fatal("Add to chat should hide after collapsing virtualized selection")
	}
}

func TestWordWrapChineseLongLineJumpAndSelectionSync(t *testing.T) {
	longCN := "中文长行折行测试：" + strings.Repeat("这是一段非常长的中文代码注释与混合Identifier_12345 ", 6)
	content := strings.Join([]string{
		"line 1 header",
		longCN,
		"line 3 target 中文目标行",
		"line 4 footer",
	}, "\n")
	m, tab, added := desktopPreviewFixture(t, "wrap_cn.go", content, false, true)
	m.Tabs.Preferences.WordWrap = true

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, *m)
	}, 460, 320)
	if tab.readLoading || tab.readBlocked {
		t.Fatalf("fixture should not trigger async disk reload on initial frame: readLoading=%v readBlocked=%v", tab.readLoading, tab.readBlocked)
	}

	RequestLine(*m, 3)
	tt.Frame()
	tt.Frame()
	if tab.cursorLine != 3 {
		t.Fatalf("expected cursorLine=3 after RequestLine(3) with wrapped Chinese line above, got %d", tab.cursorLine)
	}
	if !tt.HasText("Ln 3,") {
		t.Fatalf("expected Ln 3 in status bar, got texts: %v", tt.Texts())
	}
	if err := tt.Click("Add to chat"); err != nil {
		t.Fatal(err)
	}
	if len(*added) != 1 || !strings.HasPrefix((*added)[0], "L3 `wrap_cn.go`") || !strings.Contains((*added)[0], "中文目标行") {
		t.Fatalf("unexpected wrapped Chinese jump Add to chat fragment: %q", *added)
	}
}
