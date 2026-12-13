package imgcache

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsHTTPURLRejectsUserinfo(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://example.com/a.png", true},
		{"http://example.com/a.png", true},
		{"https://user@example.com/a.png", false},
		{"http://user:pass@example.com/a.png", false},
		{"file:///C:/temp/a.png", false},
	}
	for _, tc := range cases {
		if got := IsHTTPURL(tc.raw); got != tc.want {
			t.Errorf("IsHTTPURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestCheckRedirectSafety(t *testing.T) {
	mustURL := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	publicOrigin := &http.Request{URL: mustURL("https://example.com/start.png")}
	loopbackOrigin := &http.Request{URL: mustURL("http://127.0.0.1:8080/start.png")}

	if err := checkRedirectSafety(&http.Request{URL: mustURL("https://cdn.example.com/next.png")}, []*http.Request{publicOrigin}); err != nil {
		t.Fatalf("public -> public redirect rejected: %v", err)
	}
	if err := checkRedirectSafety(&http.Request{URL: mustURL("http://127.0.0.1:8080/next.png")}, []*http.Request{loopbackOrigin}); err != nil {
		t.Fatalf("loopback -> loopback redirect rejected: %v", err)
	}

	blocked := []struct {
		name string
		req  *http.Request
		via  []*http.Request
	}{
		{"too many redirects", &http.Request{URL: mustURL("https://example.com/6.png")}, make([]*http.Request, 5)},
		{"userinfo in redirect", &http.Request{URL: mustURL("https://user:pass@example.com/x.png")}, []*http.Request{publicOrigin}},
		{"non-http scheme", &http.Request{URL: mustURL("file:///etc/passwd")}, []*http.Request{publicOrigin}},
		{"link-local metadata", &http.Request{URL: mustURL("http://169.254.169.254/latest")}, []*http.Request{loopbackOrigin}},
		{"public to loopback", &http.Request{URL: mustURL("http://127.0.0.1/admin")}, []*http.Request{publicOrigin}},
		{"public to private", &http.Request{URL: mustURL("http://10.0.0.1/secret")}, []*http.Request{publicOrigin}},
		{"cgnat cloud metadata", &http.Request{URL: mustURL("http://100.100.100.200/latest/meta-data/")}, []*http.Request{publicOrigin}},
		{"cgnat from loopback", &http.Request{URL: mustURL("http://100.64.0.1/internal")}, []*http.Request{loopbackOrigin}},
		{"zero network non-zero", &http.Request{URL: mustURL("http://0.0.0.1/probe.png")}, []*http.Request{publicOrigin}},
		{"benchmarking reserved", &http.Request{URL: mustURL("http://198.18.0.1/probe.png")}, []*http.Request{publicOrigin}},
		{"class e reserved", &http.Request{URL: mustURL("http://240.0.0.1/probe.png")}, []*http.Request{publicOrigin}},
		{"nat64 transition", &http.Request{URL: mustURL("http://[64:ff9b::7f00:1]/probe.png")}, []*http.Request{publicOrigin}},
		{"6to4 transition", &http.Request{URL: mustURL("http://[2002:7f00:1::]/probe.png")}, []*http.Request{publicOrigin}},
		{"ipv4 mapped cgnat", &http.Request{URL: mustURL("http://[::ffff:100.64.0.1]/probe.png")}, []*http.Request{publicOrigin}},
		{"ipv6 with zone id", &http.Request{URL: mustURL("http://[2606:4700:4700::1111%25eth0]/probe.png")}, []*http.Request{publicOrigin}},
		{"subdomain localhost", &http.Request{URL: mustURL("http://app.localhost/probe.png")}, []*http.Request{publicOrigin}},
		{"dot local host", &http.Request{URL: mustURL("http://printer.local/probe.png")}, []*http.Request{publicOrigin}},
		{"dot internal host", &http.Request{URL: mustURL("http://metadata.google.internal/probe.png")}, []*http.Request{publicOrigin}},
		{"home arpa host", &http.Request{URL: mustURL("http://router.home.arpa/probe.png")}, []*http.Request{publicOrigin}},
	}
	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkRedirectSafety(tc.req, tc.via); err == nil {
				t.Fatalf("checkRedirectSafety(%s) = nil, want block", tc.name)
			}
		})
	}
}

func TestIsBlockedIPAndAddr(t *testing.T) {
	if !isBlockedIP(nil) {
		t.Fatal("expected nil IP to be blocked")
	}
	if !isBlockedAddr(netip.Addr{}) {
		t.Fatal("expected invalid netip.Addr to be blocked")
	}

	blockedIPs := []string{
		"0.0.0.0",
		"0.0.0.1",
		"10.0.0.1",
		"100.64.0.1",
		"100.100.100.200",
		"127.0.0.1",
		"169.254.169.254",
		"172.16.0.1",
		"192.0.0.1",
		"192.0.2.1",
		"192.88.99.1",
		"192.168.1.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"240.0.0.1",
		"255.255.255.255",
		"::1",
		"fc00::1",
		"fe80::1",
		"64:ff9b::7f00:1",
		"2001::1",
		"2001:db8::1",
		"2002:7f00:1::",
		"3fff::1",
		"::ffff:100.64.0.1",
		"::ffff:100.100.100.200",
		"::ffff:0.0.0.1",
		"::ffff:127.0.0.1",
	}
	for _, rawIP := range blockedIPs {
		ip := net.ParseIP(rawIP)
		if ip == nil {
			t.Fatalf("net.ParseIP(%q) returned nil", rawIP)
		}
		if !isBlockedIP(ip) {
			t.Errorf("isBlockedIP(%s) = false, want true", rawIP)
		}
		addr := netip.MustParseAddr(rawIP)
		if !isBlockedAddr(addr) {
			t.Errorf("isBlockedAddr(%s) = false, want true", rawIP)
		}
	}

	zonedAddr := netip.MustParseAddr("2606:4700:4700::1111%eth0")
	if !isBlockedAddr(zonedAddr) {
		t.Errorf("isBlockedAddr(%s) = false, want true", zonedAddr)
	}

	allowedIPs := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:4700:4700::1111",
		"2001:4860:4860::8888",
		"::ffff:93.184.216.34",
	}
	for _, rawIP := range allowedIPs {
		ip := net.ParseIP(rawIP)
		if ip == nil {
			t.Fatalf("net.ParseIP(%q) returned nil", rawIP)
		}
		if isBlockedIP(ip) {
			t.Errorf("isBlockedIP(%s) = true, want false", rawIP)
		}
		addr := netip.MustParseAddr(rawIP)
		if isBlockedAddr(addr) {
			t.Errorf("isBlockedAddr(%s) = true, want false", rawIP)
		}
	}
}

func TestFetchBlocksNonPublicAddresses(t *testing.T) {
	c := New(t.TempDir())
	targets := []string{
		"http://0.0.0.1:1/probe.png",
		"http://100.100.100.200:80/latest/meta-data/",
		"http://100.64.0.1:80/probe.png",
		"http://198.18.0.1:80/probe.png",
		"http://240.0.0.1:80/probe.png",
		"http://[64:ff9b::7f00:1]:80/probe.png",
		"http://[2002:7f00:1::]:80/probe.png",
		"http://[::ffff:100.64.0.1]:80/probe.png",
	}
	for _, rawURL := range targets {
		t.Run(rawURL, func(t *testing.T) {
			_, err := c.Fetch(context.Background(), rawURL)
			if err == nil {
				t.Fatalf("Fetch(%q) succeeded, want non-public block error", rawURL)
			}
			if !strings.Contains(err.Error(), "blocked non-public address") {
				t.Fatalf("Fetch(%q) error = %v, want substring %q", rawURL, err, "blocked non-public address")
			}
		})
	}
}

func TestFetchBlocksUnsafeRedirectWithoutTempLeak(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()

	dir := t.TempDir()
	c := New(dir)
	c.client = srv.Client()

	if _, err := c.Fetch(context.Background(), srv.URL+"/avatar.png"); err == nil {
		t.Fatal("Fetch succeeded across unsafe metadata redirect, want error")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") || filepath.Ext(entry.Name()) == ".tmp" {
			t.Fatalf("unexpected temp artifact left behind: %s", entry.Name())
		}
	}
}
