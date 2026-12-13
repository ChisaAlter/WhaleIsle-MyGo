package accountlogout

import "testing"

func TestFlowPublishedMirrorsBindAndZeroState(t *testing.T) {
	var f Flow
	if s := f.Published(); s.Open || s.Busy || s.Completed {
		t.Fatalf("initial Published = %+v, want zero", s)
	}
	f.Bind(nil)
	if s := f.Published(); s.Open || s.Busy || s.Completed {
		t.Fatalf("Published after Bind(nil) = %+v, want zero", s)
	}
}
