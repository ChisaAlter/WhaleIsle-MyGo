//go:build windows

package update

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
)

func TestSystemProxySelectionAndBypass(t *testing.T) {
	for _, tc := range []struct{ target, proxy, bypass, want string }{
		{"https://release.example.test/file", "http=proxy.local:80;https=secure.local:81", "", "http://secure.local:81"},
		{"https://release.example.test/file", "proxy.local:80", "", "http://proxy.local:80"},
		{"https://release.example.test/file", "proxy.local:80", "*.example.test", ""},
		{"http://localhost/file", "proxy.local:80", "<local>", ""},
		{"https://release.example.test/file", "DIRECT", "", ""},
	} {
		u, _ := url.Parse(tc.target)
		got, err := proxyAddress(u, tc.proxy, tc.bypass)
		if err != nil {
			t.Fatal(err)
		}
		value := ""
		if got != nil {
			value = got.String()
		}
		if value != tc.want {
			t.Errorf("%s = %q want %q", tc.target, value, tc.want)
		}
	}
	// Existing route-selection test also covers the updater-only override,
	// without contacting either the system or a network proxy.
	req, _ := http.NewRequest(http.MethodGet, "https://release.example.test/file", nil)
	t.Setenv(EnvUpdateProxy, "")
	saved := WithUpdateProxy(context.Background(), "saved.example.test:8118")
	t.Setenv(EnvUpdateProxy, "override.example.test:9118")
	current := WithUpdateProxy(context.Background(), "saved.example.test:8118")
	for ctx, want := range map[context.Context]string{
		saved: "http://saved.example.test:8118", current: "http://override.example.test:9118",
	} {
		got, err := updateTransport(ctx).(*http.Transport).Proxy(req)
		if err != nil || got == nil || got.String() != want {
			t.Fatalf("dedicated route = %v, %v; want %s", got, err, want)
		}
	}
	// Shared transfers must not inherit the dedicated update override. Loopback
	// exercises the preexisting generic proxy bypass without system queries.
	loopback, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/file", nil)
	if got, err := hardenDownloadClient(context.Background(), nil, 0).Transport.(*http.Transport).Proxy(loopback); got != nil || err != nil {
		t.Fatalf("shared transfer inherited a dedicated route: %v, %v", got, err)
	}
	t.Setenv(EnvUpdateProxy, "http://name:password@proxy.example.test:8118")
	bad := WithUpdateProxy(context.Background(), "saved.example.test:8118")
	if response, err := updateTransport(bad).RoundTrip(req); response != nil || !errors.Is(err, ErrInvalidUpdateProxy) {
		t.Fatalf("bad override did not fail closed: %v", err)
	}
}

func TestUpdaterLoopbackFeedDoesNotReadSystemProxy(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "[::1]"} {
		req, _ := http.NewRequest("GET", "http://"+host+":12345/feed", nil)
		got, err := updateProxy(req)
		if err != nil || got != nil {
			t.Fatalf("loopback %s = %v %v", host, got, err)
		}
	}
}
