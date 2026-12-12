package provideroauth

import "testing"

func TestAuthorizationRequiresHTTPS(t *testing.T) {
	if !validHTTPURL("https://login.example/authorize") {
		t.Fatal("normal HTTPS provider login should be accepted")
	}
	for _, raw := range []string{"http://login.example/authorize", "https://name@login.example/", "https:///missing-host"} {
		if validHTTPURL(raw) {
			t.Errorf("unexpected login transport: %q", raw)
		}
	}
}
