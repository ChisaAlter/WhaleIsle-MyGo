package diffsurface

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/widgets/diff"
)

func buildKeyboardNavigationPatch() string {
	var b strings.Builder
	for f := 0; f < 3; f++ {
		name := fmt.Sprintf("pkg/nav_%d.go", f)
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", name, name, name, name)
		for h := 0; h < 2; h++ {
			fmt.Fprintf(&b, "@@ -%d,2 +%d,2 @@\n", h*10+1, h*10+1)
			fmt.Fprintf(&b, " context f%dh%d\n+added f%dh%d\n", f, h, f, h)
			for i := 0; i < 12; i++ {
				fmt.Fprintf(&b, " filler f%dh%d_%02d\n", f, h, i)
			}
		}
	}
	return b.String()
}

func keyboardNavTestStyle() diff.Style {
	return diff.Style{FontSize: 12, FG: ui.RGB(20, 20, 20), Add: ui.RGB(0, 140, 0), Muted: ui.RGB(100, 100, 100)}
}

func keyboardNavRowIndexes(items []patchListItem, kind patchItemKind) []int {
	var out []int
	for i, item := range items {
		if item.key.kind == kind {
			out = append(out, i)
		}
	}
	return out
}

func TestPatchKeyboardHunkAndFileNavigation(t *testing.T) {
	for _, wrap := range []bool{true, false} {
		t.Run(fmt.Sprintf("wrap-%v", wrap), func(t *testing.T) {
			patch := buildKeyboardNavigationPatch()
			view := &patchViewState{Wrap: wrap}
			st := keyboardNavTestStyle()
			focusList := true
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					ui.TextInput(c, new(string)).Label("Outside input")
					paintVirtualizedPatchList(c, Model{}, view, patch, st)
					if focusList {
						view.ensureList().Focus(c)
						focusList = false
					}
				})
			}, 520, 180)
			tt.Frame()
			items, _ := buildPatchListItemsForFontSize(view, patch, st.FontSize)
			hunks := keyboardNavRowIndexes(items, patchItemHunkHeader)
			files := keyboardNavRowIndexes(items, patchItemFileHeader)
			if len(hunks) != 6 || len(files) != 3 {
				t.Fatalf("unexpected rows: hunks=%v files=%v", hunks, files)
			}

			tt.Key(0, ui.KeyJ)
			if view.navRow != hunks[0] || items[view.navRow].key.kind != patchItemHunkHeader {
				t.Fatalf("J navRow=%d kind=%v, want first hunk %d", view.navRow, items[view.navRow].key.kind, hunks[0])
			}
			tt.Key(0, ui.KeyJ)
			if view.navRow != hunks[1] {
				t.Fatalf("second J navRow=%d, want %d", view.navRow, hunks[1])
			}
			tt.Key(0, ui.KeyK)
			if view.navRow != hunks[0] {
				t.Fatalf("K navRow=%d, want %d", view.navRow, hunks[0])
			}
			tt.Key(0, ui.KeyK)
			if view.navRow != hunks[0] {
				t.Fatalf("K at first hunk wrapped/moved to %d", view.navRow)
			}
			tt.Key(0, ui.KeyBracketRight)
			if view.navRow != files[1] {
				t.Fatalf("] navRow=%d, want next file header %d", view.navRow, files[1])
			}
			tt.Key(0, ui.KeyBracketRight)
			if view.navRow != files[2] {
				t.Fatalf("second ] navRow=%d, want %d", view.navRow, files[2])
			}
			tt.Key(0, ui.KeyBracketRight)
			if view.navRow != files[2] {
				t.Fatalf("] at last file wrapped/moved to %d", view.navRow)
			}
			tt.Key(0, ui.KeyBracketLeft)
			if view.navRow != files[1] {
				t.Fatalf("[ navRow=%d, want %d", view.navRow, files[1])
			}

			first, _ := view.ensureList().Visible()
			if first > view.navRow {
				t.Fatalf("navigation target %d not scrolled into visible window starting at %d", view.navRow, first)
			}

			if err := tt.Click("Outside input"); err != nil {
				t.Fatal(err)
			}
			before := view.navRow
			tt.Key(0, ui.KeyJ)
			tt.Key(0, ui.KeyBracketRight)
			if view.navRow != before {
				t.Fatalf("keys moved while outside input was focused: %d -> %d", before, view.navRow)
			}

			patch += "\n"
			tt.Frame()
			if view.navActive {
				t.Fatal("navigation cursor did not reset when the patch layout changed")
			}
		})
	}
}
