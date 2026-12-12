package markdown

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/theme"
)

func sampleToolCode(lineCount int) string {
	var b strings.Builder
	b.WriteString("package sample\n\n")
	for i := 0; i < lineCount; i++ {
		fmt.Fprintf(&b, "func compute_%04d(input int, label string) int { return input*%d + len(label) } // line %d\n", i, (i%7)+1, i+1)
	}
	return b.String()
}

func sampleReadLines(lineCount int) []ReadLine {
	lines := make([]ReadLine, lineCount)
	for i := 0; i < lineCount; i++ {
		lines[i] = ReadLine{
			Number: i + 1,
			Text:   fmt.Sprintf("func compute_%04d(input int, label string) int { return input*%d + len(label) } // line %d", i, (i%7)+1, i+1),
		}
	}
	return lines
}

func BenchmarkToolCardRehighlight(b *testing.B) {
	before := theme.CurrentPreferences()
	theme.SetPreferences(theme.Defaults())
	b.Cleanup(func() { theme.SetPreferences(before) })

	st := Style{
		FontSize: 14,
		FG:       ui.RGB(20, 20, 20),
		Muted:    ui.RGB(100, 100, 100),
		CodeBG:   ui.RGB(249, 250, 251),
	}
	labels := readTestLabels()
	prefs := theme.RenderPreferences()
	size := max(float32(1), prefs.Code.Size-2)

	for _, lineCount := range []int{50, 200, 1000} {
		code := sampleToolCode(lineCount)
		b.Run(fmt.Sprintf("ToolCodeBlock_HighlightCache_%dlines", lineCount), func(b *testing.B) {
			cache := codeHighlightCache{trimSingleNewline: true, tokenize: toolCodeSpans}
			cache.update("go", code, st)

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = cache.update("go", code, st)
			}
		})

		lines := sampleReadLines(lineCount)
		b.Run(fmt.Sprintf("ToolReadBlock_Collapsed8_HighlightCache_%dlines", lineCount), func(b *testing.B) {
			var cache toolReadHighlightCache
			cache.prepare("go", lines, 8, true, 4, 4, st, prefs.Code.Family, size)

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = cache.prepare("go", lines, 8, true, 4, 4, st, prefs.Code.Family, size)
			}
		})

		b.Run(fmt.Sprintf("ToolCodeBlock_%dlines", lineCount), func(b *testing.B) {
			scrollY := float32(0)
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					ToolCodeBlock(c, "go", code, st, scrollY)
				})
			}, 720, 500)
			tt.SetTime(time.Unix(12000, 0))
			tt.Frame()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				scrollY = float32(i % 120)
				tt.Frame()
			}
		})

		b.Run(fmt.Sprintf("ToolReadBlock_Collapsed8_%dlines", lineCount), func(b *testing.B) {
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					ToolReadBlock(c, "src/sample.go", "go", lines, lineCount, 8, st, labels)
				})
			}, 720, 500)
			tt.SetTime(time.Unix(12000, 0))
			tt.Frame()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tt.Frame()
			}
		})
	}
}
