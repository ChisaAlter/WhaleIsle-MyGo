package files

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Warm frames retain the parsed line model while the viewport stays fixed.
// This covers the real file View and headless engine layout, not native input,
// the OS clipboard, disk-read latency or GPU presentation.
func BenchmarkReadOnlyPreviewViewport(b *testing.B) {
	for _, count := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprintf("lines_%d", count), func(b *testing.B) {
			var builder strings.Builder
			for i := 0; i < count; i++ {
				fmt.Fprintf(&builder, "Line %06d unchanged text\n", i)
			}
			text := builder.String()
			root, path := b.TempDir(), "long.txt"
			if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
				b.Fatal(err)
			}
			tab := &FileTab{Path: path, Preview: text, Draft: text}
			tabs := &Tabs{Preferences: &PreviewPreferences{WordWrap: true},
				Workspaces: map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}}}
			var list ui.ListState
			editing, message := false, ""
			m := Model{ResourceOnly: true, Tabs: tabs, WorkspaceRoot: root, SelectedFile: &path,
				Preview: &tab.Preview, EditDraft: &tab.Draft, PreviewErr: &message, Editing: &editing, PreviewList: &list}
			tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 720, 360)
			tt.Frame()
			first, last := list.Visible()
			if first != 0 || last <= first || last-first >= 100 {
				b.Fatalf("fixed viewport did not virtualize source: %d..%d", first, last)
			}
			if tt.HasText(fmt.Sprintf("Line %06d unchanged text", count-1)) {
				b.Fatal("offscreen final line was rendered")
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				tt.Frame()
			}
			b.StopTimer()
			b.ReportMetric(float64(last-first), "visible-rows")
		})
	}
}

func BenchmarkReadOnlyPreviewViewportWithFind(b *testing.B) {
	cases := []struct {
		name  string
		query string
	}{
		{name: "sparse", query: "Line 005000"},
		{name: "dense", query: "unchanged"},
	}
	for _, count := range []int{10000, 100000} {
		var builder strings.Builder
		for i := 0; i < count; i++ {
			fmt.Fprintf(&builder, "Line %06d unchanged text\n", i)
		}
		text := builder.String()
		for _, tc := range cases {
			b.Run(fmt.Sprintf("lines_%d_%s", count, tc.name), func(b *testing.B) {
				root, path := b.TempDir(), "long.txt"
				if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
					b.Fatal(err)
				}
				tab := &FileTab{
					Path:          path,
					Preview:       text,
					Draft:         text,
					findOpen:      true,
					findQuery:     tc.query,
					findLastQuery: tc.query,
				}
				tabs := &Tabs{
					Preferences: &PreviewPreferences{WordWrap: true},
					Workspaces:  map[string]*WorkspaceTabs{filepath.Clean(root): {Open: []*FileTab{tab}, Active: path}},
				}
				var list ui.ListState
				editing, message := false, ""
				m := Model{
					ResourceOnly:  true,
					Tabs:          tabs,
					WorkspaceRoot: root,
					SelectedFile:  &path,
					Preview:       &tab.Preview,
					EditDraft:     &tab.Draft,
					PreviewErr:    &message,
					Editing:       &editing,
					PreviewList:   &list,
				}
				tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 720, 360)
				tt.Frame()
				first, last := list.Visible()
				if last <= first || last-first >= 100 {
					b.Fatalf("fixed viewport did not virtualize source: %d..%d", first, last)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					tt.Frame()
				}
				b.StopTimer()
				b.ReportMetric(float64(last-first), "visible-rows")
			})
		}
	}
}

const oneMiBPreviewSampleBytes = (1 << 20) - 1 // 1,048,575 bytes (workspacefs preview limit)

func buildOneMiBGoSourceSample() string {
	var b strings.Builder
	b.Grow(oneMiBPreviewSampleBytes + 256)
	b.WriteString("package sample\n\nimport \"fmt\"\n\n")
	for i := 0; b.Len() < oneMiBPreviewSampleBytes; i++ {
		if i == 3000 {
			fmt.Fprintf(&b, "func handleRare_%05d(count int) string {\n\treturn fmt.Sprintf(\"rareNeedleToken:%%d\", count)\n}\n\n", i)
			continue
		}
		fmt.Fprintf(&b,
			"func processRecord_%05d(input int, offset int) int {\n"+
				"\tsum := input + offset + %d\n"+
				"\tif sum > 1000 {\n"+
				"\t\tmyValue := sum - 500\n"+
				"\t\treturn myValue\n"+
				"\t}\n"+
				"\tvalue := sum * 2\n"+
				"\tvalue_extra := value + 1\n"+
				"\treturn value_extra\n"+
				"}\n\n",
			i, i,
		)
	}
	s := b.String()
	if len(s) > oneMiBPreviewSampleBytes {
		s = s[:oneMiBPreviewSampleBytes]
	}
	return s
}

func BenchmarkInFileFind1MiB(b *testing.B) {
	text := buildOneMiBGoSourceSample()
	lines := sourceLines([]rune(text))

	cases := []struct {
		name  string
		query string
		opts  findMatchOptions
	}{
		{
			name:  "CaseInsensitiveLiteral_Rare",
			query: "rareNeedleToken",
			opts:  findMatchOptions{},
		},
		{
			name:  "CaseInsensitiveLiteral_Common",
			query: "value",
			opts:  findMatchOptions{},
		},
		{
			name:  "CaseSensitiveLiteral_Common",
			query: "value",
			opts:  findMatchOptions{caseSensitive: true},
		},
		{
			name:  "WholeWord",
			query: "value",
			opts:  findMatchOptions{wholeWord: true},
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			b.ResetTimer()
			var count int
			for range b.N {
				matches, invalid := findSourceMatchesWithOptions(text, tc.query, lines, tc.opts)
				if invalid {
					b.Fatal("unexpected invalid regex result")
				}
				count = len(matches)
			}
			b.StopTimer()
			if count == 0 {
				b.Fatalf("expected non-zero matches for %s", tc.name)
			}
			b.ReportMetric(float64(count), "matches")
		})
	}
}
