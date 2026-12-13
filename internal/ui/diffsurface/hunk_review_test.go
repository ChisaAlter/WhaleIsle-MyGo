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

func TestHunkDiscardDialogCancelConfirmAndScopeGating(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	root := captionFixtureRepo(t)
	var base strings.Builder
	for i := 1; i <= 40; i++ {
		base.WriteString("line ")
		base.WriteString(strings.Repeat("0", 2-len(string(rune('0'+i/10)))))
		base.WriteByte(byte('0' + i/10))
		base.WriteByte(byte('0' + i%10))
		base.WriteByte('\n')
	}
	baseText := base.String()
	tracked := filepath.Join(root, "tracked.txt")
	if err := os.WriteFile(tracked, []byte(baseText), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	runGit("add", "--", "tracked.txt")
	runGit("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgSign=false", "commit", "-qm", "base")

	// Stage one hunk on line 02, then add two unstaged hunks on lines 12 and 35.
	stagedText := strings.Replace(baseText, "line 002\n", "line 002\nstaged keep\n", 1)
	if err := os.WriteFile(tracked, []byte(stagedText), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "--", "tracked.txt")
	workText := strings.Replace(stagedText, "line 012\n", "unstaged keep one\n", 1)
	workText = strings.Replace(workText, "line 035\n", "unstaged drop two\n", 1)
	if err := os.WriteFile(tracked, []byte(workText), 0o600); err != nil {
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
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 900, 600)

	const reviewDiscard2 = "Review discard hunk: tracked.txt #2"
	if _, found := tt.Find(reviewDiscard2); found {
		t.Fatal("AgainstHEAD view must not show single-hunk discard")
	}
	w.AgainstHEAD = false
	w.Staged = true
	tt.Frame()
	if _, found := tt.Find(reviewDiscard2); found {
		t.Fatal("Staged view must not show single-hunk discard")
	}
	w.Staged = false
	w.BaseRef = "main"
	tt.Frame()
	if _, found := tt.Find(reviewDiscard2); found {
		t.Fatal("Branch comparison view must not show single-hunk discard")
	}
	w.BaseRef = ""
	w.CommitRef = "HEAD"
	tt.Frame()
	if _, found := tt.Find(reviewDiscard2); found {
		t.Fatal("Commit history view must not show single-hunk discard")
	}
	if _, found := tt.Find("Review stage hunk: tracked.txt #2"); found {
		t.Fatal("Commit history view must not show single-hunk stage")
	}
	w.CommitRef = ""
	w.StashRef = "stash@{0}"
	tt.Frame()
	if _, found := tt.Find(reviewDiscard2); found {
		t.Fatal("Stash view must not show single-hunk discard")
	}
	if _, found := tt.Find("Review stage hunk: tracked.txt #2"); found {
		t.Fatal("Stash view must not show single-hunk stage")
	}
	w.StashRef = ""
	tt.Frame()

	// Click discard on hunk #2, then cancel — file must remain untouched.
	if err := tt.Click(reviewDiscard2); err != nil {
		t.Fatalf("%v; controls=%v", err, tt.Interactives())
	}
	const confirmDiscard = "Confirm discard hunk"
	awaitCaptionFixture(t, tt, func() bool {
		_, found := tt.Find(confirmDiscard)
		return found
	})
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if w.hunkDiscard != nil {
		t.Fatal("cancel did not clear hunkDiscard state")
	}
	gotAfterCancel, err := os.ReadFile(tracked)
	if err != nil || string(gotAfterCancel) != workText {
		t.Fatalf("cancel modified file: %v", err)
	}

	// Click discard on hunk #2 again and confirm — only hunk #2 should revert.
	if err := tt.Click(reviewDiscard2); err != nil {
		t.Fatal(err)
	}
	awaitCaptionFixture(t, tt, func() bool {
		_, found := tt.Find(confirmDiscard)
		return found
	})
	if err := tt.Click(confirmDiscard); err != nil {
		t.Fatal(err)
	}
	awaitCaptionFixture(t, tt, func() bool {
		return w.Operation == nil && strings.Contains(w.Status, "Discarded hunk: tracked.txt #2")
	})
	gotAfterConfirm, err := os.ReadFile(tracked)
	if err != nil {
		t.Fatal(err)
	}
	gotStr := string(gotAfterConfirm)
	if !strings.Contains(gotStr, "staged keep") || !strings.Contains(gotStr, "unstaged keep one") {
		t.Fatalf("discard lost staged or other unstaged hunk: %q", gotStr)
	}
	if strings.Contains(gotStr, "unstaged drop two") || !strings.Contains(gotStr, "line 035\n") {
		t.Fatalf("hunk #2 was not reverted: %q", gotStr)
	}

	// Now open discard dialog on remaining hunk #1, externally mutate file, confirm -> must reject.
	patch, err = git.DiffScope(root, "", false)
	if err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	const reviewDiscard1 = "Review discard hunk: tracked.txt #1"
	if err := tt.Click(reviewDiscard1); err != nil {
		t.Fatal(err)
	}
	awaitCaptionFixture(t, tt, func() bool {
		_, found := tt.Find(confirmDiscard)
		return found
	})
	externalEdit := gotStr + "external concurrent write\n"
	if err := os.WriteFile(tracked, []byte(externalEdit), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(confirmDiscard); err != nil {
		t.Fatal(err)
	}
	awaitCaptionFixture(t, tt, func() bool {
		return w.Operation == nil && strings.Contains(w.Status, "Refresh the diff and review again")
	})
	gotAfterDrift, err := os.ReadFile(tracked)
	if err != nil || string(gotAfterDrift) != externalEdit {
		t.Fatalf("stale discard overwrote external edit: %q", string(gotAfterDrift))
	}
}
