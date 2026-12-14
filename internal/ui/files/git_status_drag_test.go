package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/filelink"
	"whaleisle/internal/ui/i18n"
)

func TestGitStatusMapProjectionAndAncestorDirtyDirs(t *testing.T) {
	var empty *GitStatusMap
	if empty.File("a.go") != GitStatusNone || empty.DirDirty("src") || empty.Len() != 0 {
		t.Fatalf("nil GitStatusMap should report clean zero values")
	}
	if got := NewGitStatusMap(nil); got != nil {
		t.Fatalf("NewGitStatusMap(nil) = %+v, want nil", got)
	}

	m := NewGitStatusMap(map[string]byte{
		"README.md":          'M',
		"./src/a/b/new.go":   'A',
		`src\a\untracked.md`: 'U',
		"src/del.go":         'D',
		"pkg/ren.go":         'R',
		"pkg/copy.go":        'C',
		"pkg/conflict.go":    '!',
	})
	if m == nil || m.Len() != 7 {
		t.Fatalf("unexpected GitStatusMap len: %d", m.Len())
	}
	if m.File("README.md") != GitStatusModified || m.File("README.md").Letter() != "M" {
		t.Fatalf("README.md status = %v", m.File("README.md"))
	}
	if m.File("src/a/b/new.go") != GitStatusAdded || m.File("src/a/b/new.go").Letter() != "A" {
		t.Fatalf("src/a/b/new.go status = %v", m.File("src/a/b/new.go"))
	}
	if m.File("src/a/untracked.md") != GitStatusUntracked || m.File("src/a/untracked.md").Letter() != "U" {
		t.Fatalf("src/a/untracked.md status = %v", m.File("src/a/untracked.md"))
	}
	if m.File("src/del.go") != GitStatusDeleted || m.File("src/del.go").Letter() != "D" {
		t.Fatalf("src/del.go status = %v", m.File("src/del.go"))
	}
	if m.File("pkg/ren.go") != GitStatusRenamed || m.File("pkg/ren.go").Letter() != "R" {
		t.Fatalf("pkg/ren.go status = %v", m.File("pkg/ren.go"))
	}
	if m.File("pkg/copy.go") != GitStatusCopied || m.File("pkg/copy.go").Letter() != "C" {
		t.Fatalf("pkg/copy.go status = %v", m.File("pkg/copy.go"))
	}
	if m.File("pkg/conflict.go") != GitStatusConflict || m.File("pkg/conflict.go").Letter() != "C" {
		t.Fatalf("pkg/conflict.go status = %v", m.File("pkg/conflict.go"))
	}

	// Ancestor dirty directories (including collapsed multi-level ancestors).
	for _, dir := range []string{"src", "src/a", "src/a/b", "pkg"} {
		if !m.DirDirty(dir) {
			t.Errorf("expected directory %q to be dirty", dir)
		}
	}
	if m.DirDirty("clean") || m.DirDirty("src/clean") {
		t.Errorf("unexpected dirty flag on clean directory")
	}
	// Highest priority propagates to ancestors: Conflict > Deleted > Modified > Added > Untracked.
	if m.DirStatus("pkg") != GitStatusConflict {
		t.Errorf("DirStatus(pkg) = %v, want GitStatusConflict", m.DirStatus("pkg"))
	}
	if m.DirStatus("src") != GitStatusDeleted {
		t.Errorf("DirStatus(src) = %v, want GitStatusDeleted", m.DirStatus("src"))
	}
}

func waitTreeText(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText(text) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for tree text %q", text)
}

func TestFileTreeRendersGitStatusBadgesAndDirtyFolderDot(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkg", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "nested", "sub.go"), []byte("package nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tabs := &Tabs{}
	t.Cleanup(func() {
		if tabs.Tree != nil {
			tabs.Tree.Cancel()
		}
		if tabs.Search != nil {
			tabs.Search.Cancel()
		}
	})
	expanded := map[string]bool{}
	selected := ""
	filter := ""

	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		BindingID:     "local-binding",
		WorkspaceRoot: root,
		ThemeID:       "deepseek.light",
		Expanded:      &expanded,
		SelectedFile:  &selected,
		Filter:        &filter,
		WorkspaceFS:   tabs.LocalWorkspaceFS("local-binding", root),
		GitStatus: NewGitStatusMap(map[string]byte{
			"main.go":           'M',
			"new.go":            'U',
			"pkg/nested/sub.go": 'A',
		}),
	}

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 420)
	waitTreeText(t, tt, "main.go")

	if !tt.HasText("M") {
		t.Errorf("expected Modified badge 'M' in file tree")
	}
	if !tt.HasText("U") {
		t.Errorf("expected Untracked badge 'U' in file tree")
	}
	if _, ok := tt.Find(FilesLocale("git.dirDirty")); !ok {
		t.Errorf("expected collapsed folder 'pkg' to display dirty directory indicator")
	}

	// HostOnly remote workspace must suppress Git status badges and dirty folder dot.
	m.HostOnly = true
	tt.Frame()
	if tt.HasText("M") || tt.HasText("U") {
		t.Errorf("HostOnly workspace must not render Git status badges")
	}
	if _, ok := tt.Find(FilesLocale("git.dirDirty")); ok {
		t.Errorf("HostOnly workspace must not render dirty directory indicator")
	}
}

func dragBetween(tt *ui.Tester, src, dst ui.Rect) {
	sx, sy := src.X+src.W/2, src.Y+src.H/2
	dx, dy := dst.X+dst.W/2, dst.Y+dst.H/2
	tt.Press(sx, sy)
	tt.Move(sx+10, sy+10)
	tt.Move(dx, dy)
	tt.Release(dx, dy)
	tt.Frame()
}

func TestFileTreeDragDropMoveMigrationAndSafety(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	root := t.TempDir()
	for _, dir := range []string{"target", "folder/inner", "conflict"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for rel, body := range map[string]string{
		"a.txt":                 "hello",
		"folder/inner/leaf.txt": "leaf",
		"conflict/a.txt":        "existing",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	tabs := &Tabs{}
	t.Cleanup(func() {
		if tabs.Tree != nil {
			tabs.Tree.Cancel()
		}
		if tabs.Search != nil {
			tabs.Search.Cancel()
		}
	})
	expanded := map[string]bool{
		"folder":       true,
		"folder/inner": true,
	}
	selected := "a.txt"
	filter := ""
	var renamed [][2]string
	gitRefreshes := 0

	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		BindingID:     "local-binding",
		WorkspaceRoot: root,
		ThemeID:       "deepseek.light",
		Expanded:      &expanded,
		SelectedFile:  &selected,
		Filter:        &filter,
		WorkspaceFS:   tabs.LocalWorkspaceFS("local-binding", root),
		OnPathRenamed: func(oldRel, newRel string) {
			renamed = append(renamed, [2]string{oldRel, newRel})
		},
		OnGitStatusMutated: func() {
			gitRefreshes++
		},
	}

	// Open a.txt in Tabs to verify tab migration.
	w := tabsFor(m)
	w.Open = []*FileTab{{Path: "a.txt", Preview: "hello"}}
	w.Active = "a.txt"

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 480)
	waitTreeText(t, tt, "a.txt")
	waitTreeText(t, tt, "target")
	waitTreeText(t, tt, "leaf.txt")

	// 1. Drag file a.txt into folder target.
	fileRect, ok := tt.Find("File a.txt")
	if !ok {
		t.Fatal("File a.txt not found")
	}
	targetRect, ok := tt.Find("Folder target")
	if !ok {
		t.Fatal("Folder target not found")
	}
	dragBetween(tt, fileRect, targetRect)

	if _, err := os.Stat(filepath.Join(root, "target", "a.txt")); err != nil {
		t.Fatalf("expected target/a.txt after drag move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected old a.txt to be removed")
	}
	if selected != "target/a.txt" {
		t.Fatalf("SelectedFile = %q, want target/a.txt", selected)
	}
	if w.Active != "target/a.txt" || w.Open[0].Path != "target/a.txt" {
		t.Fatalf("Tabs not migrated: active=%q open=%q", w.Active, w.Open[0].Path)
	}
	if len(renamed) == 0 || renamed[len(renamed)-1] != [2]string{"a.txt", "target/a.txt"} {
		t.Fatalf("OnPathRenamed = %+v", renamed)
	}
	if gitRefreshes == 0 {
		t.Fatalf("expected OnGitStatusMutated to fire after drag move")
	}

	// 2. Drag folder (with expanded subtree) into target.
	waitTreeText(t, tt, "folder")
	folderRect, ok := tt.Find("Folder folder")
	if !ok {
		t.Fatal("Folder folder not found")
	}
	targetRect, ok = tt.Find("Folder target")
	if !ok {
		t.Fatal("Folder target not found")
	}
	dragBetween(tt, folderRect, targetRect)

	if _, err := os.Stat(filepath.Join(root, "target", "folder", "inner", "leaf.txt")); err != nil {
		t.Fatalf("expected target/folder/inner/leaf.txt after dir drag: %v", err)
	}
	if !expanded["target/folder"] || !expanded["target/folder/inner"] {
		t.Fatalf("expanded subtree not migrated: %+v", expanded)
	}

	// 3. Pre-validation rejects moving into self, descendant, or same parent.
	if canMoveTreeEntry("target/folder", "target/folder") {
		t.Errorf("canMoveTreeEntry should reject moving folder into itself")
	}
	if canMoveTreeEntry("target/folder", "target/folder/inner") {
		t.Errorf("canMoveTreeEntry should reject moving folder into descendant")
	}
	if canMoveTreeEntry("target/a.txt", "target") {
		t.Errorf("canMoveTreeEntry should reject moving into same parent")
	}

	// 4. Name conflict fails safely with localized explorerError and preserves disk.
	if moveTreeEntry(m, "target/a.txt", "conflict") {
		t.Fatalf("expected moveTreeEntry to reject name conflict")
	}
	if tabs.explorerError == "" || strings.Contains(tabs.explorerError, "workspacefs:") {
		t.Fatalf("unexpected explorerError on conflict: %q", tabs.explorerError)
	}
	if _, err := os.Stat(filepath.Join(root, "target", "a.txt")); err != nil {
		t.Fatalf("source file should remain intact after conflict: %v", err)
	}

	// 5. Move target/a.txt back to workspace root ("").
	if !moveTreeEntry(m, "target/a.txt", "") {
		t.Fatalf("expected moveTreeEntry to workspace root to succeed, err=%q", tabs.explorerError)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); err != nil {
		t.Fatalf("expected a.txt back at root: %v", err)
	}

	// 6. HostOnly mode refuses moves and does not call OnGitStatusMutated.
	beforeRefreshes := gitRefreshes
	m.HostOnly = true
	if moveTreeEntry(m, "a.txt", "target") {
		t.Fatalf("HostOnly workspace must reject moveTreeEntry")
	}
	if gitRefreshes != beforeRefreshes {
		t.Fatalf("HostOnly workspace must not invoke OnGitStatusMutated")
	}
}

func TestFileTreeDragHoverAutoExpandsCollapsedDirectory(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "dest"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	tabs := &Tabs{}
	t.Cleanup(func() {
		if tabs.Tree != nil {
			tabs.Tree.Cancel()
		}
		if tabs.Search != nil {
			tabs.Search.Cancel()
		}
	})
	expanded := map[string]bool{}
	selected := ""
	filter := ""

	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		BindingID:     "local-binding",
		WorkspaceRoot: root,
		ThemeID:       "deepseek.light",
		Expanded:      &expanded,
		SelectedFile:  &selected,
		Filter:        &filter,
		WorkspaceFS:   tabs.LocalWorkspaceFS("local-binding", root),
	}

	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 400)
	tt.SetTime(t0)
	waitTreeText(t, tt, "note.txt")
	waitTreeText(t, tt, "dest")

	fileRect, ok := tt.Find("File note.txt")
	if !ok {
		t.Fatal("File note.txt not found")
	}
	destRect, ok := tt.Find("Folder dest")
	if !ok {
		t.Fatal("Folder dest not found")
	}

	sx, sy := fileRect.X+fileRect.W/2, fileRect.Y+fileRect.H/2
	dx, dy := destRect.X+destRect.W/2, destRect.Y+destRect.H/2
	tt.Press(sx, sy)
	tt.Move(sx+10, sy+10)
	tt.Move(dx, dy)
	tt.Frame()
	if expanded["dest"] {
		t.Fatalf("dest should not auto-expand immediately on drag-over")
	}

	tt.SetTime(t0.Add(400 * time.Millisecond))
	tt.Frame()
	if expanded["dest"] {
		t.Fatalf("dest should not auto-expand before 600ms")
	}

	tt.SetTime(t0.Add(650 * time.Millisecond))
	tt.Frame()
	if !expanded["dest"] {
		t.Fatalf("expected collapsed folder dest to auto-expand after >=600ms hover")
	}
	tt.Release(dx, dy)
}

func TestFileTreeDualPayloadComposerCompatibility(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "doc.md"), []byte("# doc"), 0o644); err != nil {
		t.Fatal(err)
	}

	tabs := &Tabs{}
	t.Cleanup(func() {
		if tabs.Tree != nil {
			tabs.Tree.Cancel()
		}
		if tabs.Search != nil {
			tabs.Search.Cancel()
		}
	})
	expanded := map[string]bool{}
	selected := ""
	filter := ""

	m := Model{
		TreeOnly:      true,
		Tabs:          tabs,
		BindingID:     "local-binding",
		SessionID:     "sess-1",
		WorkspaceRoot: root,
		ThemeID:       "deepseek.light",
		Expanded:      &expanded,
		SelectedFile:  &selected,
		Filter:        &filter,
		WorkspaceFS:   tabs.LocalWorkspaceFS("local-binding", root),
	}

	var droppedRefs []filelink.Reference
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Width(240).FillHeight().Children(func() {
				View(c, m)
			})
			composerTarget := ui.Box(c).Grow(1).FillHeight().Label("Composer Drop Target")
			if ref, ok := ui.Drop[filelink.Reference](composerTarget); ok {
				droppedRefs = append(droppedRefs, ref)
			}
			_, _ = ui.DragOver[filelink.Reference](composerTarget)
		})
	}, 520, 400)
	waitTreeText(t, tt, "doc.md")
	waitTreeText(t, tt, "sub")

	composerRect, ok := tt.Find("Composer Drop Target")
	if !ok {
		t.Fatal("Composer Drop Target not found")
	}

	// Dragging a directory onto composer must NOT trigger filelink.Reference drop.
	dirRect, ok := tt.Find("Folder sub")
	if !ok {
		t.Fatal("Folder sub not found")
	}
	dragBetween(tt, dirRect, composerRect)
	if len(droppedRefs) != 0 {
		t.Fatalf("directory drag unexpectedly dropped into composer: %+v", droppedRefs)
	}

	// Dragging a file onto composer MUST still trigger filelink.Reference drop.
	fileRect, ok := tt.Find("File doc.md")
	if !ok {
		t.Fatal("File doc.md not found")
	}
	dragBetween(tt, fileRect, composerRect)
	if len(droppedRefs) != 1 || droppedRefs[0].Path != "doc.md" {
		t.Fatalf("file drag onto composer = %+v, want [doc.md]", droppedRefs)
	}
}
