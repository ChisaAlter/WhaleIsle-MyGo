package frame

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/diffsurface"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/i18n"
)

func TestDiffLineJumpOpensEditorAtLineAndPreservesDraft(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	runGit("init", "-q")
	var baseLines strings.Builder
	for i := 1; i <= 30; i++ {
		if i == 13 {
			baseLines.WriteString("old line 13\n")
		} else {
			baseLines.WriteString("line content\n")
		}
	}
	targetPath := filepath.Join(root, "target.go")
	if err := os.WriteFile(targetPath, []byte(baseLines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "--", "target.go")
	runGit("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgSign=false", "commit", "-qm", "init")
	modified := strings.Replace(baseLines.String(), "old line 13\n", "new line 13\n", 1)
	if err := os.WriteFile(targetPath, []byte(modified), 0o600); err != nil {
		t.Fatal(err)
	}

	w := &WorkspacePanes{}
	w.syncRoute("files")
	sizes := DefaultLayout()
	sizes.Workspace, sizes.Right, sizes.Bottom = w, 640, 0
	store := session.New()
	store.Select("jump-session")
	var adapter WorkspaceFileState
	adapter.Tabs.Preferences = &files.PreviewPreferences{}

	diffPath := ""
	diffText := ""
	diffErr := ""
	route := "files"
	gitWB := &diffsurface.Workbench{}
	defer gitWB.ClosePane()

	base := Model{
		Store:              store,
		Sizes:              &sizes,
		RightPaneOpen:      true,
		RightPaneTab:       &route,
		ExternalNavigation: true,
		WorkspaceRoot:      root,
		FileBindingID:      "jump-host/session",
		GitWorkbench:       gitWB,
		DiffPath:           &diffPath,
		DiffText:           &diffText,
		DiffErr:            &diffErr,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		snapshot := adapter
		m := snapshot.model(base)
		w.BeginContentFrame(m.FileBindingID, root)
		NavigationShell(c, m, func() { View(c, m) })
		w.EndContentFrame()
		adapter = snapshot
	}, 1180, 740)
	t.Cleanup(w.DisposeContent)

	// Open target.go first and create an unsaved draft edit.
	if handled, err := w.OpenFileResource(files.Model{
		Tabs:          &adapter.Tabs,
		BindingID:     base.FileBindingID,
		SessionID:     store.SelectedSessionID(),
		WorkspaceRoot: root,
	}, "target.go"); err != nil || !handled {
		t.Fatalf("open file failed: handled=%v err=%v", handled, err)
	}
	var filePane *WorkspacePane
	waitWorkspaceClose(t, func() bool {
		tt.Frame()
		filePane = w.Root.find(w.Active)
		return filePane != nil && filePane.Files != nil && filePane.Files.Preview != ""
	})
	unsavedDraft := "UNSAVED DRAFT\n" + filePane.Files.Preview
	ws := filePane.Files.Tabs.Workspaces[filepath.Clean(root)]
	if ws == nil || len(ws.Open) == 0 {
		t.Fatal("expected opened file tab")
	}
	ws.Open[0].Draft = unsavedDraft
	ws.Open[0].Editing = true
	filePane.Files.Draft = unsavedDraft
	filePane.Files.Editing = true
	w.PublishSessionProjection(adapter.model(base))
	tt.Frame()

	// Switch to diff pane and wait for real git diff to render line 13 gutter.
	route = "diff"
	w.syncRoute("diff")
	waitWorkspaceClose(t, func() bool {
		tt.Frame()
		_, ok := tt.Find("Jump to line 13")
		return ok
	})
	if err := tt.Click("Jump to line 13"); err != nil {
		t.Fatalf("diff gutter jump button click failed: %v", err)
	}
	tt.Frame()
	if w.Active != filePane.ID {
		t.Fatalf("expected file pane %q to activate after line jump, got %q", filePane.ID, w.Active)
	}
	if filePane.Files.Draft != unsavedDraft || ws.Open[0].Draft != unsavedDraft {
		t.Fatalf("line jump overwrote unsaved draft: state=%q tab=%q", filePane.Files.Draft, ws.Open[0].Draft)
	}
}
