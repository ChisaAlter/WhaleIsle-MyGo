package main

import (
	"testing"
	"whaleisle/internal/harness"
)

func TestConnectionRetryActionDoesNotCancelActiveDial(t *testing.T) {
	for _, tc := range []struct {
		name        string
		st          harness.State
		ready, lost bool
		failure     string
		want        bool
	}{
		{"host starting", harness.Starting, false, true, "", false},
		{"host failed", harness.Failed, false, true, "failed", false},
		{"initial or manual dial", harness.Ready, false, false, "", false},
		{"connected", harness.Ready, true, false, "", false},
		{"connection lost", harness.Ready, false, true, "", true},
		{"bootstrap failed", harness.Ready, false, false, "failed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			retry := connectionRetryAction(harness.Status{State: tc.st}, tc.ready, tc.lost, tc.failure, func() { calls++ })
			if (retry != nil) != tc.want {
				t.Fatalf("retry offered=%v, want %v", retry != nil, tc.want)
			}
			if retry != nil {
				retry()
				if calls != 1 {
					t.Fatalf("callback invoked %d times", calls)
				}
			}
		})
	}
}
