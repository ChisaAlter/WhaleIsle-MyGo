package harness

import (
	"slices"
	"strings"
	"testing"
)

func TestSupervisorKeepsReadingAfterOversizedRecord(t *testing.T) {
	s := New(Options{})
	ready := make(chan string, 1)
	const endpoint = "http://127.0.0.1:4123/?token=fixture"
	s.scan(strings.NewReader(strings.Repeat("x", maxHostOutputLine+1)+"\n"+"dsh web: "+endpoint+"\r"+"after"), ready, "")
	select {
	case got := <-ready:
		if got != endpoint {
			t.Fatalf("ready = %q", got)
		}
	default:
		t.Fatal("lost readiness after oversized output")
	}
	logs := s.Logs()
	if !slices.Contains(logs, omittedHostOutput) || !slices.Contains(logs, "after") {
		t.Fatalf("unexpected log sequence, count=%d", len(logs))
	}
}
