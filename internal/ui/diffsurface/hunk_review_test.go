package diffsurface

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
)

func TestHunkControlsRequireExactScopeAndExplicitConfirmation(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })
	root := captionFixtureRepo(t)
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("edited in the worktree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	patch, err := git.DiffScope(root, "", false)
	if err != nil {
		t.Fatal(err)
	}
	w := &Workbench{Root: root, Loaded: true, Repository: true, AgainstHEAD: true}
	defer w.ClosePane()
	path := ""
	m := Model{Workbench: w, WorkspaceRoot: root, Text: &patch, PathFilter: &path}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 800, 440)
	const reviewStage = "Review stage hunk: tracked.txt #1"
	if _, found := tt.Find(reviewStage); found {
		t.Fatal("aggregate HEAD view must not offer a single-side hunk write")
	}
	w.AgainstHEAD = false
	tt.Frame()
	if err := tt.Click(reviewStage); err != nil {
		t.Fatalf("%v; scope=%v diff=%q, controls=%v, files=%v", err, hunkScopeActive(m), patch, tt.Interactives(), parsePatchFiles(patch))
	}
	const confirmStage = "Confirm stage hunk"
	awaitCaptionFixture(t, tt, func() bool {
		_, found := tt.Find(confirmStage)
		return found
	})
	if got, err := git.DiffScope(root, "", true); err != nil || got != "" {
		t.Fatalf("review changed the index: %q, %v", got, err)
	}
	if err := tt.Click(confirmStage); err != nil {
		t.Fatal(err)
	}
	awaitCaptionFixture(t, tt, func() bool { return w.Operation == nil && strings.Contains(w.Status, "Staged hunk: tracked.txt") })
	patch, err = git.DiffScope(root, "", true)
	if err != nil || !strings.Contains(patch, "edited in the worktree") {
		t.Fatalf("confirmed hunk did not reach the real index: %q, %v", patch, err)
	}
	w.Staged = true
	tt.Frame()
	const reviewUnstage = "Review unstage hunk: tracked.txt #1"
	if err := tt.Click(reviewUnstage); err != nil {
		t.Fatal(err)
	}
	const confirmUnstage = "Confirm unstage hunk"
	awaitCaptionFixture(t, tt, func() bool {
		_, found := tt.Find(confirmUnstage)
		return found
	})
	w.Staged = false
	tt.Frame()
	if _, found := tt.Find(confirmUnstage); found || w.hunkReview != nil {
		t.Fatal("review was retained after leaving its exact staged scope")
	}
}
