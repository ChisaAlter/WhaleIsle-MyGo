package usage

import "testing"

func TestAccountSignedInRequiresARealAccountSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		view   ViewState
		signed bool
	}{
		{name: "stored credential", view: ViewState{AccountStatus: "credential-stored"}, signed: true},
		{name: "signed out", view: ViewState{AccountStatus: "signed-out"}},
		{name: "empty snapshot", view: ViewState{}},
		{name: "unknown status", view: ViewState{AccountStatus: "unknown", Name: "Ada", Email: "ada@example.invalid"}},
		{name: "profile without credential status", view: ViewState{Name: "Ada", Email: "ada@example.invalid"}},
		{name: "provider key only leaves account empty", view: ViewState{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AccountSignedIn(tc.view); got != tc.signed {
				t.Fatalf("AccountSignedIn(%+v)=%v, want %v", tc.view, got, tc.signed)
			}
		})
	}
}
