//go:build windows

package previewprocess

import (
	"strings"
	"testing"
)

func TestCurrentThreadDesktopNameReturnsStationAndDesktop(t *testing.T) {
	got := currentThreadDesktopName()
	if got == "" || !strings.Contains(got, `\`) {
		t.Fatalf("currentThreadDesktopName() = %q, want <windowStation>\\<desktop>", got)
	}
}
