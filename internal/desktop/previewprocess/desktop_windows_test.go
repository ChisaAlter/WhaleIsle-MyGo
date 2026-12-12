//go:build windows

package previewprocess

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCurrentThreadDesktopNameReturnsStationAndDesktop(t *testing.T) {
	got := currentThreadDesktopName()
	if got == "" || !strings.Contains(got, `\`) {
		t.Fatalf("currentThreadDesktopName() = %q, want <windowStation>\\<desktop>", got)
	}
}

func TestSplitUTF8ChunksPreservesRuneBoundaries(t *testing.T) {
	input := strings.Repeat("a中文🙂", 50)
	chunks := splitUTF8Chunks(input, 7)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if !utf8.ValidString(chunk) {
			t.Fatalf("chunk %d is invalid UTF-8: %q", i, chunk)
		}
		if len(chunk) > 7 {
			t.Fatalf("chunk %d exceeds limit: %d > 7", i, len(chunk))
		}
	}
	if strings.Join(chunks, "") != input {
		t.Fatal("reassembled chunks differ from input")
	}
}
