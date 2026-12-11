//go:build linux

package update

import (
	"errors"
	"net/http"
	"os"
	"testing"
)

func TestLinuxGIOProxySelection(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "")

	orig := linuxGIOProxyLookup
	t.Cleanup(func() { linuxGIOProxyLookup = orig })

	cases := []struct {
		name    string
		uris    []string
		ok      bool
		err     error
		want    string
		wantErr bool
	}{
		{
			name: "direct",
			uris: []string{"direct://"},
			ok:   true,
			want: "",
		},
		{
			name: "http proxy",
			uris: []string{"http://corp-proxy.test:8080", "direct://"},
			ok:   true,
			want: "http://corp-proxy.test:8080",
		},
		{
			name: "socks normalized to socks5",
			uris: []string{"socks://socks-proxy.test:1080"},
			ok:   true,
			want: "socks5://socks-proxy.test:1080",
		},
		{
			name: "unavailable falls back cleanly to env",
			ok:   false,
			want: "",
		},
		{
			name:    "gio lookup error propagated",
			ok:      true,
			err:     errors.New("pac script syntax error"),
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			linuxGIOProxyLookup = func(string) ([]string, bool, error) {
				return tc.uris, tc.ok, tc.err
			}
			req, err := http.NewRequest(http.MethodGet, "https://release.example.test/update.json", nil)
			if err != nil {
				t.Fatal(err)
			}
			got, err := updateProxy(req)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			gotStr := ""
			if got != nil {
				gotStr = got.String()
			}
			if gotStr != tc.want {
				t.Fatalf("updateProxy = %q, want %q", gotStr, tc.want)
			}
		})
	}
}

func TestLinuxGIOProxyLiveSmoke(t *testing.T) {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if prev, ok := os.LookupEnv(name); ok {
			t.Cleanup(func() { _ = os.Setenv(name, prev) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv(name) })
		}
		_ = os.Unsetenv(name)
	}

	uris, ok, err := defaultLinuxGIOProxyLookup("https://release.example.test/update.json")
	if !ok {
		t.Log("libgio-2.0.so.0 not available in this environment; fallback path active")
		return
	}
	if err != nil {
		t.Fatalf("defaultLinuxGIOProxyLookup failed: %v", err)
	}
	if len(uris) == 0 {
		t.Fatal("expected at least one proxy URI from libgio (e.g. direct://)")
	}
}
