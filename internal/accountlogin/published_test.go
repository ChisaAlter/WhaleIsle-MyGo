package accountlogin

import "testing"

func TestFlowPublishedMirrorsTransitions(t *testing.T) {
	var f Flow
	if s := f.Published(); s.Busy || s.Visible || s.URL != "" || s.Error != "" {
		t.Fatalf("initial Published = %+v, want zero", s)
	}
	if !f.Begin() {
		t.Fatal("Begin returned false")
	}
	if s := f.Published(); !s.Busy || !s.Visible {
		t.Fatalf("Published after Begin = %+v, want Busy=true Visible=true", s)
	}
	f.CancelFailed("failed")
	if s := f.Published(); s.Busy || s.Error != "failed" {
		t.Fatalf("Published after CancelFailed = %+v", s)
	}
	f.Finish()
	if s := f.Published(); s.Busy || s.Visible || s.Error != "" {
		t.Fatalf("Published after Finish = %+v, want zero", s)
	}
}
