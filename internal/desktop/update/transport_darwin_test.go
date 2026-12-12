//go:build darwin

package update

import (
	"net/http"
	"net/url"
	"testing"
)

func TestMacProxySelectEntries(t *testing.T) {
	api := &macProxyAPI{}
	target, _ := url.Parse("https://release.example.test/update.json")

	got, err := api.selectProxy(target, 0, []macProxyEntry{{proxyType: "none"}}, false)
	if err != nil || got != nil {
		t.Fatalf("none entry = (%v, %v), want (nil, nil)", got, err)
	}

	got, err = api.selectProxy(target, 0, []macProxyEntry{{proxyType: "https", host: "proxy.corp.test", port: 8443}}, false)
	if err != nil || got == nil || got.String() != "http://proxy.corp.test:8443" {
		t.Fatalf("https entry = (%v, %v), want http://proxy.corp.test:8443", got, err)
	}

	got, err = api.selectProxy(target, 0, []macProxyEntry{{proxyType: "socks", host: "socks.corp.test", port: 1080}}, false)
	if err != nil || got == nil || got.String() != "socks5://socks.corp.test:1080" {
		t.Fatalf("socks entry = (%v, %v), want socks5://socks.corp.test:1080", got, err)
	}
}

func TestMacSystemProxyFallback(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")

	orig := macSystemProxyResolver
	t.Cleanup(func() { macSystemProxyResolver = orig })
	macSystemProxyResolver = func(req *http.Request) (*url.URL, error) {
		return http.ProxyFromEnvironment(req)
	}

	req, err := http.NewRequest(http.MethodGet, "https://release.example.test/update.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := updateProxy(req)
	if err != nil || got != nil {
		t.Fatalf("fallback = (%v, %v), want (nil, nil)", got, err)
	}
}
