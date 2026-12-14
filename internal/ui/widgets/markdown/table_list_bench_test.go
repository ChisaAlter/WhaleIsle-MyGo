package markdown

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func buildBenchmarkTable(rows int) []string {
	chunks := make([]string, 0, rows+1)
	var b strings.Builder
	b.WriteString("| Column A | Column B | Column C | Column D |\n| :--- | :---: | ---: | --- |\n")
	chunks = append(chunks, b.String())
	for i := 1; i <= rows; i++ {
		fmt.Fprintf(&b, "| Row %03d item | `code_%03d` | **bold %d** | value %d |\n", i, i, i, i*10)
		chunks = append(chunks, b.String())
	}
	return chunks
}

func buildBenchmarkOrderedList(items int) []string {
	chunks := make([]string, 0, items)
	var b strings.Builder
	for i := 1; i <= items; i++ {
		fmt.Fprintf(&b, "%d. List item %03d with **bold** and `inline_%d` content\n", i, i, i)
		chunks = append(chunks, b.String())
	}
	return chunks
}

func BenchmarkMarkdownStreamingTable120Rows(b *testing.B) {
	chunks := buildBenchmarkTable(120)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var state streamDocument
		for _, src := range chunks {
			blocks := state.update(src, true)
			cacheInlinesLikeRendering(&state, blocks)
		}
	}
}

func BenchmarkMarkdownStreamingOrderedList200Items(b *testing.B) {
	chunks := buildBenchmarkOrderedList(200)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var state streamDocument
		for _, src := range chunks {
			blocks := state.update(src, true)
			cacheInlinesLikeRendering(&state, blocks)
		}
	}
}

func BenchmarkMarkdownTableSteadyFrame80Rows(b *testing.B) {
	chunks := buildBenchmarkTable(80)
	source := chunks[len(chunks)-1]
	st := Style{
		DocumentLayout: true,
		FontSize:       14,
		FG:             ui.RGB(20, 20, 20),
		Muted:          ui.RGB(100, 100, 100),
		AvailableWidth: 748,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, st)
		})
	}, 760, 4000)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}

func BenchmarkMarkdownOrderedListSteadyFrame120Items(b *testing.B) {
	chunks := buildBenchmarkOrderedList(120)
	source := chunks[len(chunks)-1]
	st := Style{
		DocumentLayout: true,
		FontSize:       14,
		FG:             ui.RGB(20, 20, 20),
		Muted:          ui.RGB(100, 100, 100),
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, source, st)
		})
	}, 520, 4000)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}
