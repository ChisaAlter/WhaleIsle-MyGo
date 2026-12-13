package terminal

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal/internal/vt"
	"github.com/egoist/mygo/ui"
)

// BenchmarkOutput measures how fast the terminal takes a program's output:
// lines of text with some colors.
func BenchmarkOutput(b *testing.B) {
	if err := Load(); err != nil {
		b.Skip(err)
	}
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		b.Fatal(err)
	}
	defer term.Close()
	var sb strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&sb, "\x1b[32m%6d\x1b[0m  the quick brown fox jumps over the lazy dog \x1b[1;34m%x\x1b[0m\r\n", i, i*7919)
	}
	data := []byte(sb.String())
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		term.write(data)
	}
}

// BenchmarkFrame measures a frame of a 1600×1000 window whose every row
// changed, as while a program scrolls.
func BenchmarkFrame(b *testing.B) {
	if err := Load(); err != nil {
		b.Skip(err)
	}
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		b.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill() }, 1600, 1000)
	tt.SetScale(2)
	i := 0
	for b.Loop() {
		i++
		term.write([]byte(fmt.Sprintf("\x1b[32m%6d\x1b[0m  the quick brown fox jumps over the lazy dog \x1b[1;34m%x\x1b[0m %s\r\n", i, i*7919, strings.Repeat("=", i%100))))
		for range 60 {
			term.write([]byte("line " + strings.Repeat("abc ", i%40) + "\r\n"))
		}
		tt.Frame()
	}
}

func buildBenchRawLines(count int, unicodeContent bool) string {
	var sb strings.Builder
	sb.Grow(count * 112)
	for i := range count {
		if i > 0 {
			sb.WriteByte('\n')
		}
		if unicodeContent {
			if i%500 == 0 {
				fmt.Fprintf(&sb, "2026-12-12 14:00:%02d [INFO] 模块日志#%06d: 处理完成 ERR-500 耗时 12ms 请求路径=/api/v1/items/detail", i%60, i)
			} else {
				fmt.Fprintf(&sb, "2026-12-12 14:00:%02d [INFO] 模块日志#%06d: 正常处理状态=OK 耗时 3ms 请求路径=/api/v1/health/check/ping", i%60, i)
			}
		} else {
			if i%500 == 0 {
				fmt.Fprintf(&sb, "2026-12-12 14:00:%02d [INFO] worker#%06d: request failed with ERR-500 after 12ms path=/api/v1/items/detail", i%60, i)
			} else {
				fmt.Fprintf(&sb, "2026-12-12 14:00:%02d [INFO] worker#%06d: request completed status=200 latency=3ms path=/api/v1/health/check", i%60, i)
			}
		}
	}
	return sb.String()
}

func BenchmarkSearch100kLinesASCII(b *testing.B) {
	raw := buildBenchRawLines(100000, false)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	var scratch searchScratch
	b.ResetTimer()
	for b.Loop() {
		matches, uniqueRows, capped, cancelled := searchRawText(raw, "err-500", SearchOptions{}, nil, maxSearchMatches, &scratch, nil, 0)
		if cancelled || capped || len(matches) != 200 || len(uniqueRows) != 200 {
			b.Fatalf("unexpected result: matches=%d unique=%d capped=%v cancelled=%v", len(matches), len(uniqueRows), capped, cancelled)
		}
	}
}

func BenchmarkSearch100kLinesUnicode(b *testing.B) {
	raw := buildBenchRawLines(100000, true)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	var scratch searchScratch
	b.ResetTimer()
	for b.Loop() {
		matches, uniqueRows, capped, cancelled := searchRawText(raw, "err-500", SearchOptions{}, nil, maxSearchMatches, &scratch, nil, 0)
		if cancelled || capped || len(matches) != 200 || len(uniqueRows) != 200 {
			b.Fatalf("unexpected result: matches=%d unique=%d capped=%v cancelled=%v", len(matches), len(uniqueRows), capped, cancelled)
		}
	}
}

func BenchmarkCollectVisibleSearchSpans10k(b *testing.B) {
	term := &Terminal{size: gridSize{cols: 120, rows: 40, cellW: 8, cellH: 16}}
	matches := make([]SearchMatch, maxSearchMatches)
	uniqueRows := make([]int, maxSearchMatches)
	for i := range maxSearchMatches {
		matches[i] = SearchMatch{Row: i, StartCol: 4, EndCol: 10}
		uniqueRows[i] = i
	}
	term.search.matches = matches
	term.search.uniqueMarkerRows = uniqueRows
	term.search.active = 5000
	dst := make([][]searchSpan, 40)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		term.mu.Lock()
		markers, activeRow := term.collectVisibleSearchSpansLocked(5000, 40, dst)
		term.mu.Unlock()
		if len(markers) != maxSearchMatches || activeRow != 5000 {
			b.Fatalf("unexpected markers=%d activeRow=%d", len(markers), activeRow)
		}
	}
}

type noopRectFiller struct {
	fills int
}

func (n *noopRectFiller) Fill(ui.Rect, ui.Color, float32) {
	n.fills++
}

func BenchmarkDrawScrollbar10k(b *testing.B) {
	markers := make([]int, maxSearchMatches)
	for i := range markers {
		markers[i] = i
	}
	v := &view{
		theme:            DarkTheme(),
		scrollbar:        vt.Scrollbar{Total: maxSearchMatches, Offset: 5000, Len: 40},
		searchMarkerRows: markers,
		searchActiveRow:  5000,
	}
	rect := ui.Rect{X: 0, Y: 0, W: 800, H: 400}
	var filler noopRectFiller

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		filler.fills = 0
		v.drawScrollbarTo(&filler, rect)
		if filler.fills == 0 || filler.fills > 401 {
			b.Fatalf("unexpected fills=%d", filler.fills)
		}
	}
}
