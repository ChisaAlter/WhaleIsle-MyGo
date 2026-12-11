package update

import (
	"net/http"
	"net/url"
	"testing"
)

func TestProxyAddressSelectionAndBypass(t *testing.T) {
	cases := []struct {
		name    string
		target  string
		proxy   string
		bypass  string
		want    string
		wantErr bool
	}{
		{
			name:   "scheme specific https",
			target: "https://release.example.test/file",
			proxy:  "http=proxy.local:80;https=secure.local:8443",
			want:   "http://secure.local:8443",
		},
		{
			name:   "scheme specific http",
			target: "http://release.example.test/file",
			proxy:  "http=proxy.local:8080;https=secure.local:8443",
			want:   "http://proxy.local:8080",
		},
		{
			name:   "default host port",
			target: "https://release.example.test/file",
			proxy:  "proxy.local:80",
			want:   "http://proxy.local:80",
		},
		{
			name:   "explicit socks5 scheme preserved",
			target: "https://release.example.test/file",
			proxy:  "socks5://socks.local:1080",
			want:   "socks5://socks.local:1080",
		},
		{
			name:   "bypass wildcard",
			target: "https://release.example.test/file",
			proxy:  "proxy.local:80",
			bypass: "*.example.test",
			want:   "",
		},
		{
			name:   "bypass local short host",
			target: "http://intranet/file",
			proxy:  "proxy.local:80",
			bypass: "<local>",
			want:   "",
		},
		{
			name:   "direct keyword",
			target: "https://release.example.test/file",
			proxy:  "DIRECT",
			want:   "",
		},
		{
			name:    "invalid proxy url",
			target:  "https://release.example.test/file",
			proxy:   "http://:bad",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			got, err := proxyAddress(u, tc.proxy, tc.bypass)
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
				t.Fatalf("proxyAddress = %q, want %q", gotStr, tc.want)
			}
		})
	}
}

func TestUpdateProxyLoopbackBypass(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://env-proxy.test:8080")
	t.Setenv("HTTPS_PROXY", "http://env-proxy.test:8443")
	for _, raw := range []string{
		"http://localhost:12345/feed",
		"http://LOCALHOST:12345/feed",
		"http://127.0.0.1:12345/feed",
		"https://[::1]:12345/feed",
	} {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := updateProxy(req)
		if err != nil || got != nil {
			t.Fatalf("updateProxy(%s) = (%v, %v), want (nil, nil)", raw, got, err)
		}
	}
}

func TestUpdateProxyEnvPrecedence(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://env-http.test:3128")
	t.Setenv("HTTPS_PROXY", "http://env-https.test:3129")
	t.Setenv("NO_PROXY", "")

	req, err := http.NewRequest(http.MethodGet, "https://release.example.test/manifest.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := updateProxy(req)
	if err != nil {
		t.Fatalf("updateProxy returned error: %v", err)
	}
	if got == nil || got.String() != "http://env-https.test:3129" {
		t.Fatalf("updateProxy = %v, want http://env-https.test:3129", got)
	}
}
