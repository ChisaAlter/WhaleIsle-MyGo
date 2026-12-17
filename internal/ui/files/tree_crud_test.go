package files

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestTreeCRUDCreateRenameDeleteAndTabSync(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	root := t.TempDir()
	tabs := &Tabs{}
	expanded := map[string]bool{}
	selected := ""
	filter := ""
	preview := ""
	draft := ""
	editStatus := ""
	editing := false

	var opened []string
	var renamed [2]string
	var deleted string

	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		BindingID:     "local-binding",
		WorkspaceRoot: root,
		Expanded:      &expanded,
		SelectedFile:  &selected,
		Filter:        &filter,
		Preview:       &preview,
		EditDraft:     &draft,
		EditStatus:    &editStatus,
		Editing:       &editing,
		WorkspaceFS:   tabs.LocalWorkspaceFS("local-binding", root),
		OnOpenResource: func(path string) error {
			opened = append(opened, path)
			return nil
		},
		OnPathRenamed: func(oldRel, newRel string) {
			renamed = [2]string{oldRel, newRel}
		},
		OnPathDeleted: func(rel string) {
			deleted = rel
		},
	}

	// 1. Create nested file notes/todo.md via inline edit state machine.
	beginTreeCreate(m, "", false)
	if tabs.treeEdit == nil || tabs.treeEdit.kind != treeEditCreateFile {
		t.Fatalf("expected inline create file state")
	}
	tabs.treeEdit.draft = "notes/todo.md"
	if !commitTreeEdit(m) {
		t.Fatalf("commitTreeEdit(create file) failed: %q", tabs.treeEdit.errMsg)
	}
	if _, err := os.Stat(filepath.Join(root, "notes", "todo.md")); err != nil {
		t.Fatalf("created file missing on disk: %v", err)
	}
	if !expanded["notes"] {
		t.Fatalf("parent directory notes was not expanded")
	}
	if !slices.Contains(opened, "notes/todo.md") {
		t.Fatalf("newly created file was not opened: %v", opened)
	}

	// 2. Create directory.
	beginTreeCreate(m, "notes", true)
	tabs.treeEdit.draft = "archive"
	if !commitTreeEdit(m) {
		t.Fatalf("commitTreeEdit(create dir) failed: %q", tabs.treeEdit.errMsg)
	}
	if st, err := os.Stat(filepath.Join(root, "notes", "archive")); err != nil || !st.IsDir() {
		t.Fatalf("created dir missing: %v", err)
	}
	if !expanded["notes/archive"] {
		t.Fatalf("created dir was not expanded")
	}

	// 3. Invalid names must be rejected without modifying disk.
	for _, bad := range []string{"", "../escape.txt", ".git/config", "notes/todo.md"} {
		beginTreeCreate(m, "", false)
		tabs.treeEdit.draft = bad
		if commitTreeEdit(m) {
			t.Fatalf("commitTreeEdit unexpectedly accepted %q", bad)
		}
		if tabs.treeEdit.errMsg == "" {
			t.Fatalf("missing localized error for %q", bad)
		}
		if strings.Contains(tabs.treeEdit.errMsg, "workspacefs:") {
			t.Fatalf("raw internal error leaked to UI: %q", tabs.treeEdit.errMsg)
		}
		cancelTreeEdit(m)
	}

	// 4. Rename file while an unsaved draft is open in Tabs.
	w := tabsFor(m)
	w.Open = []*FileTab{{Path: "notes/todo.md", Preview: "old", Draft: "unsaved edit", Editing: true}}
	w.Active = "notes/todo.md"
	selected = "notes/todo.md"

	beginTreeRename(m, "notes/todo.md", false)
	if tabs.treeEdit == nil || tabs.treeEdit.draft != "todo.md" || !tabs.treeEdit.selectStem {
		t.Fatalf("unexpected rename init state: %+v", tabs.treeEdit)
	}
	if got := stemSelectionEnd("todo.md", false); got != 4 {
		t.Fatalf("stemSelectionEnd(todo.md) = %d, want 4", got)
	}
	tabs.treeEdit.draft = "tasks.md"
	if !commitTreeEdit(m) {
		t.Fatalf("commitTreeEdit(rename) failed: %q", tabs.treeEdit.errMsg)
	}
	if renamed != [2]string{"notes/todo.md", "notes/tasks.md"} {
		t.Fatalf("OnPathRenamed = %v", renamed)
	}
	if w.Active != "notes/tasks.md" || w.Open[0].Path != "notes/tasks.md" || w.Open[0].Draft != "unsaved edit" {
		t.Fatalf("tab did not migrate draft cleanly: active=%q tab=%+v", w.Active, w.Open[0])
	}
	if selected != "notes/tasks.md" {
		t.Fatalf("selected = %q, want notes/tasks.md", selected)
	}

	// 5. Delete file with confirmation state (clean tab closes automatically).
	w.Open[0].Draft = w.Open[0].Preview
	beginTreeDelete(m, "notes/tasks.md", false)
	if tabs.treeDelete == nil || !tabs.treeDelete.open || tabs.treeDelete.hasUnsaved {
		t.Fatalf("unexpected delete confirm state: %+v", tabs.treeDelete)
	}
	if !commitTreeDelete(m) {
		t.Fatalf("commitTreeDelete failed: %q", tabs.treeDelete.errMsg)
	}
	if deleted != "notes/tasks.md" {
		t.Fatalf("OnPathDeleted = %q, want notes/tasks.md", deleted)
	}
	if _, err := os.Stat(filepath.Join(root, "notes", "tasks.md")); !os.IsNotExist(err) {
		t.Fatalf("deleted file still exists on disk: %v", err)
	}
	if len(w.Open) != 0 {
		t.Fatalf("clean open tab was not closed on delete: %+v", w.Open)
	}
}

func TestTreeCRUDHostOnlyDisablesMutationsAndContextMenus(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })
	oldPrefs := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(oldPrefs) })

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "app.go"), []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tabs := &Tabs{}
	expanded := map[string]bool{"src": true}
	selected := ""
	filter := ""

	// Local mode with WorkspaceFS exposes CRUD items in context menus.
	localModel := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		BindingID:     "local",
		WorkspaceRoot: root,
		Expanded:      &expanded,
		SelectedFile:  &selected,
		Filter:        &filter,
		WorkspaceFS:   tabs.LocalWorkspaceFS("local", root),
	}
	ttLocal := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			rowDir(c, localModel, "src", "src", 0, ui.RGB(0, 0, 0), ui.RGB(80, 80, 80), ui.RGB(65, 118, 230))
			rowFile(c, localModel, "src/app.go", "app.go", 1, ui.RGB(0, 0, 0), ui.RGB(80, 80, 80), ui.RGB(65, 118, 230))
		})
	}, 420, 200)
	if err := ttLocal.RightClick("Folder src"); err != nil {
		t.Fatal(err)
	}
	dirMenu := ttLocal.Menu()
	for _, want := range []string{"New file…", "New folder…", "Rename", "Delete"} {
		if !slices.Contains(dirMenu, want) {
			t.Fatalf("local directory menu missing %q: %v", want, dirMenu)
		}
	}
	if err := ttLocal.RightClick("File src/app.go"); err != nil {
		t.Fatal(err)
	}
	fileMenu := ttLocal.Menu()
	for _, want := range []string{"Rename", "Delete"} {
		if !slices.Contains(fileMenu, want) {
			t.Fatalf("local file menu missing %q: %v", want, fileMenu)
		}
	}

	// HostOnly mode hides CRUD menu items and blocks mutations.
	remoteModel := localModel
	remoteModel.HostOnly = true
	if canMutateWorkspace(remoteModel) {
		t.Fatal("HostOnly model must not allow mutations")
	}
	ttRemote := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			rowDir(c, remoteModel, "src", "src", 0, ui.RGB(0, 0, 0), ui.RGB(80, 80, 80), ui.RGB(65, 118, 230))
		})
	}, 420, 200)
	if err := ttRemote.RightClick("Folder src"); err != nil {
		t.Fatal(err)
	}
	for _, item := range ttRemote.Menu() {
		if item == "New file…" || item == "New folder…" || item == "Rename" || item == "Delete" {
			t.Fatalf("HostOnly menu unexpectedly exposed %q: %v", item, ttRemote.Menu())
		}
	}

	// Delete confirmation AlertDialog renders and cancel leaves file untouched.
	beginTreeDelete(localModel, "src/app.go", false)
	ttDialog := ui.NewTester(func(c *ui.Context) {
		viewExplorer(c, localModel)
	}, 600, 480)
	ttDialog.SetPreferences(ui.Preferences{ReduceMotion: true})
	// AlertDialog enters with a wall-clock position transition; jump the test
	// clock past it so press and release hit the same button position.
	ttDialog.SetTime(time.Now().Add(2 * time.Second))
	// Advance bounded frames until AlertDialog layout and Cancel bounds stabilize.
	var prevCancel ui.Rect
	cancelStable := false
	for range 8 {
		ttDialog.Frame()
		rect, ok := ttDialog.Find("Cancel")
		if ok && rect.W > 0 && rect.H > 0 && rect == prevCancel {
			cancelStable = true
			break
		}
		prevCancel = rect
	}
	if !cancelStable {
		t.Fatalf("delete confirmation dialog Cancel button did not stabilize: rect=%+v texts=%v", prevCancel, ttDialog.Texts())
	}
	if !ttDialog.HasText("Delete file?") || !ttDialog.HasText("src/app.go") {
		t.Fatalf("delete confirmation dialog missing expected copy: %v", ttDialog.Texts())
	}
	if err := ttDialog.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel: %v", err)
	}
	for range 6 {
		if tabs.treeDelete == nil {
			break
		}
		ttDialog.Frame()
	}
	if tabs.treeDelete != nil {
		t.Fatal("delete dialog stayed open after Cancel")
	}
	if _, err := os.Stat(filepath.Join(root, "src", "app.go")); err != nil {
		t.Fatalf("file was removed despite Cancel: %v", err)
	}
	_ = workspacefs.ErrInvalidPath
}
