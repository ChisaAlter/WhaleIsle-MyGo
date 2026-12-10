//go:build windows

package update

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"syscall"
	"testing"
)

func stubWindowsProxyHooks(t *testing.T, cfg systemProxyConfig, resolve func(targetURL string, hasAutoConfigURL bool, autoConfigURL string) (string, string, error)) {
	t.Helper()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(name, "")
	}
	prevRead := readSystemProxyConfig
	prevResolve := resolveAutoProxy
	t.Cleanup(func() {
		readSystemProxyConfig = prevRead
		resolveAutoProxy = prevResolve
	})
	readSystemProxyConfig = func() (systemProxyConfig, bool, error) {
		return cfg, true, nil
	}
	resolveAutoProxy = resolve
}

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

func TestUpdateProxyWPADFallbackOnAllWinHTTPErrors(t *testing.T) {
	errCases := []struct {
		name string
		err  error
	}{
		{"autodetection_failed_12180", fmt.Errorf("resolve system proxy/PAC: %w", syscall.Errno(12180))},
		{"auto_proxy_service_error_12178", fmt.Errorf("resolve system proxy/PAC: %w", syscall.Errno(12178))},
		{"timeout_12002", fmt.Errorf("resolve system proxy/PAC: %w", syscall.Errno(12002))},
		{"name_not_resolved_12007", fmt.Errorf("resolve system proxy/PAC: %w", syscall.Errno(12007))},
		{"unable_to_download_script_12167", fmt.Errorf("resolve system proxy/PAC: %w", syscall.Errno(12167))},
		{"bad_auto_proxy_script_12166", fmt.Errorf("resolve system proxy/PAC: %w", syscall.Errno(12166))},
		{"winhttp_open_failure", fmt.Errorf("open system proxy resolver: %w", syscall.Errno(8))},
	}

	req, err := http.NewRequest("GET", "https://release.example.test/feed.json", nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range errCases {
		t.Run(tc.name+"/direct", func(t *testing.T) {
			stubWindowsProxyHooks(t, systemProxyConfig{
				autoDetect: true,
			}, func(targetURL string, hasAutoConfigURL bool, autoConfigURL string) (string, string, error) {
				if hasAutoConfigURL {
					t.Fatalf("expected WPAD-only mode, got hasAutoConfigURL=true (%q)", autoConfigURL)
				}
				return "", "", tc.err
			})
			got, err := updateProxy(req)
			if err != nil || got != nil {
				t.Fatalf("WPAD direct fallback got (%v, %v), want (nil, nil)", got, err)
			}
		})

		t.Run(tc.name+"/static_proxy", func(t *testing.T) {
			stubWindowsProxyHooks(t, systemProxyConfig{
				autoDetect: true,
				proxy:      "proxy.local:8080",
			}, func(targetURL string, hasAutoConfigURL bool, autoConfigURL string) (string, string, error) {
				return "", "", tc.err
			})
			got, err := updateProxy(req)
			if err != nil {
				t.Fatalf("WPAD static proxy fallback error = %v", err)
			}
			if got == nil || got.String() != "http://proxy.local:8080" {
				t.Fatalf("WPAD static proxy fallback = %v, want http://proxy.local:8080", got)
			}
		})
	}
}

func TestUpdateProxyWPADFallbackPreservesInvalidStaticProxyError(t *testing.T) {
	req, err := http.NewRequest("GET", "https://release.example.test/feed.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	stubWindowsProxyHooks(t, systemProxyConfig{
		autoDetect: true,
		proxy:      "http://",
	}, func(targetURL string, hasAutoConfigURL bool, autoConfigURL string) (string, string, error) {
		return "", "", fmt.Errorf("resolve system proxy/PAC: %w", syscall.Errno(12178))
	})
	got, err := updateProxy(req)
	if err == nil || got != nil {
		t.Fatalf("expected invalid static proxy error, got (%v, %v)", got, err)
	}
}

func TestUpdateProxyExplicitPACFailsClosed(t *testing.T) {
	req, err := http.NewRequest("GET", "https://release.example.test/feed.json", nil)
	if err != nil {
		t.Fatal(err)
	}

	configs := []struct {
		name       string
		autoDetect bool
	}{
		{"pac_only", false},
		{"pac_and_autodetect", true},
	}
	errCases := []struct {
		name   string
		errno  syscall.Errno
		format string
	}{
		{"autodetection_failed_12180", syscall.Errno(12180), "resolve system proxy/PAC: %w"},
		{"unable_to_download_script_12167", syscall.Errno(12167), "resolve system proxy/PAC: %w"},
		{"winhttp_open_failure", syscall.Errno(8), "open system proxy resolver: %w"},
	}

	for _, cfgCase := range configs {
		for _, errCase := range errCases {
			t.Run(cfgCase.name+"/"+errCase.name, func(t *testing.T) {
				const pacURL = "http://pac.example.test/proxy.pac"
				stubWindowsProxyHooks(t, systemProxyConfig{
					autoDetect:       cfgCase.autoDetect,
					hasAutoConfigURL: true,
					autoConfigURL:    pacURL,
					proxy:            "proxy.local:8080",
				}, func(targetURL string, hasAutoConfigURL bool, autoConfigURL string) (string, string, error) {
					if !hasAutoConfigURL || autoConfigURL != pacURL {
						t.Fatalf("expected explicit PAC %q, got (%v, %q)", pacURL, hasAutoConfigURL, autoConfigURL)
					}
					return "", "", fmt.Errorf(errCase.format, errCase.errno)
				})
				got, err := updateProxy(req)
				if got != nil {
					t.Fatalf("expected nil proxy on explicit PAC error, got %v", got)
				}
				if !errors.Is(err, errCase.errno) {
					t.Fatalf("expected error wrapping %v, got %v", errCase.errno, err)
				}
			})
		}
	}
}
