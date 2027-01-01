package diffsurface

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	gitwork "whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/widgets/diff"
)

func TestWorkspaceDiffReferencesAddSingleAndRangeToDraft(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is unavailable")
	}
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	git("config", "--local", "core.autocrlf", "false")
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "work.txt"), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("keep\nold two\nold three\n")
	git("add", "--", "work.txt")
	write("keep\nnew two\nnew three\n")
	patch, err := gitwork.DiffScope(root, "work.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	draft := &composer.DraftState{Text: "existing draft"}
	owner := "workspace-session-1"
	calls := 0
	w := &Workbench{}
	model := func() Model {
		return Model{Workbench: w, WorkspaceRoot: root, DraftReferenceOwner: owner, OnReferenceToDraft: func(fragment string) error {
			calls++
			return composer.AppendSelectionDraft(draft, fragment)
		}}
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			paintPatchFiles(c, model(), patch, diff.Style{FontSize: 11})
		})
	}, 760, 360)
	tt.Move(0, 0)
	assertVisibleButtonIcon(t, tt, "Add before line 2 to draft")
	assertVisibleButtonIcon(t, tt, "Add after line 2 to draft")
	if err := tt.Click("Add before line 2 to draft"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(draft.Text, "existing draft L2 \x60work.txt\x60 (before)") || !strings.Contains(draft.Text, "\n-old two\n") || calls != 1 {
		t.Fatalf("wrong before reference or duplicate dispatch: %q, calls=%d", draft.Text, calls)
	}

	w.View.Split, w.View.Wrap = true, true
	tt.Frame()
	tt.Move(0, 0)
	assertVisibleButtonIcon(t, tt, "Add before line 2 to draft")
	assertVisibleButtonIcon(t, tt, "Add after line 3 to draft")
	if err := tt.ClickWith(ui.Shift, "Add after line 3 to draft"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || w.View.draftReference.anchor == nil {
		t.Fatal("range start unexpectedly appended to the draft")
	}
	if err := tt.Click("Add before line 2 to draft"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !w.View.draftReference.failed {
		t.Fatal("range crossed into the other revision")
	}
	if err := tt.Click("Add after line 2 to draft"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(draft.Text, "L2–3 \x60work.txt\x60 (after)") || !strings.Contains(draft.Text, "\n+new two\n+new three\n") || calls != 2 {
		t.Fatalf("wrong after range or duplicate dispatch: %q, calls=%d", draft.Text, calls)
	}

	if err := tt.ClickWith(ui.Shift, "Add after line 2 to draft"); err != nil {
		t.Fatal(err)
	}
	stale := model()
	owner = "workspace-session-2"
	tt.Frame()
	if w.View.draftReference.anchor != nil || calls != 2 {
		t.Fatal("range survived a conversation switch")
	}
	w.View.draftReference.choose(stale, patchListItem{}, patchDraftLine{}, false)
	if calls != 2 {
		t.Fatal("stale draft owner was used")
	}

	owner = ""
	tt.Frame()
	if _, enabled := tt.Find("Add after line 2 to draft"); enabled {
		t.Fatal("line action must not be offered without an editable draft owner")
	}
}

func TestDiffReferenceKeepsRenameSidesAndMarkdownFences(t *testing.T) {
	patch := "diff --git a/old.txt b/new.txt\nrename from old.txt\nrename to new.txt\n--- a/old.txt\n+++ b/new.txt\n@@ -9 +2 @@\n-old\n+new\n"
	file := parsePatchFiles(patch)[0]
	if file.Path != "new.txt" || file.OldPath != "old.txt" {
		t.Fatalf("rename identities not preserved: %q -> %q", file.OldPath, file.Path)
	}
	if path := (patchDraftLine{before: true}).path(file); path != "old.txt" {
		t.Fatalf("before side is credited to %q", path)
	}
	fragment := formatPatchDraftReference("a\x60b.txt", []patchDraftLine{{number: 2, marker: '+', text: "\x60\x60\x60 code"}})
	if !strings.Contains(fragment, "\x60\x60a\x60b.txt\x60\x60") || !strings.HasSuffix(fragment, "\x60\x60\x60\x60diff\n+\x60\x60\x60 code\n\x60\x60\x60\x60") {
		t.Fatalf("input escaped the reference fences: %q", fragment)
	}
}

func assertVisibleButtonIcon(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	rect, ok := tt.Find(label)
	if !ok {
		t.Fatalf("button %q not found", label)
	}
	if rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("button %q has empty bounds %+v", label, rect)
	}
	img := tt.Image()
	bounds := img.Bounds()
	x0 := max(bounds.Min.X, int(rect.X))
	y0 := max(bounds.Min.Y, int(rect.Y))
	x1 := min(bounds.Max.X, int(rect.X+rect.W))
	y1 := min(bounds.Max.Y, int(rect.Y+rect.H))
	if x0 >= x1 || y0 >= y1 {
		t.Fatalf("button %q rect %+v is outside image bounds %v", label, rect, bounds)
	}
	bg := img.RGBAAt(x0, y0)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if img.RGBAAt(x, y) != bg {
				return
			}
		}
	}
	t.Fatalf("button %q rendered no visible foreground pixels in %+v (uniform %v)", label, rect, bg)
}
