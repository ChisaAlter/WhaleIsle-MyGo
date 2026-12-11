package update

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

// Every updater request (catalog, blockmap and installer) uses one proxy
// policy. Loopback targets bypass proxies, explicit environment variables take
// precedence, and platform resolvers honor OS static proxy and PAC settings.
func updateTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	} // An explicit custom transport keeps its existing contract.
	t := base.Clone()
	t.Proxy = updateProxy
	return t
}

func updateProxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if isLoopbackHost(req.URL.Hostname()) {
		return nil, nil
	}
	if u, ok, err := envProxyOverride(req); ok {
		return u, err
	}
	return systemUpdateProxy(req)
}

func envProxyOverride(req *http.Request) (*url.URL, bool, error) {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		if os.Getenv(name) != "" {
			u, err := httpproxy.FromEnvironment().ProxyFunc()(req.URL)
			return u, true, err
		}
	}
	return nil, false, nil
}

func proxyAddress(target *url.URL, proxies, bypass string) (*url.URL, error) {
	host := strings.ToLower(target.Hostname())
	for _, pattern := range strings.FieldsFunc(strings.ToLower(bypass), func(r rune) bool { return r == ';' || r == ',' || r == ' ' }) {
		if pattern == "<local>" && !strings.Contains(host, ".") {
			return nil, nil
		}
		if matched, _ := filepath.Match(pattern, host); matched {
			return nil, nil
		}
	}
	selected := ""
	for _, entry := range strings.FieldsFunc(proxies, func(r rune) bool { return r == ';' || r == ' ' }) {
		if pair := strings.SplitN(entry, "=", 2); len(pair) == 2 {
			if strings.EqualFold(pair[0], target.Scheme) {
				selected = pair[1]
				break
			}
		} else if selected == "" {
			selected = entry
		}
	}
	if selected == "" || strings.EqualFold(selected, "DIRECT") {
		return nil, nil
	}
	if !strings.Contains(selected, "://") {
		selected = "http://" + selected
	}
	u, err := url.Parse(selected)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid system update proxy")
	}
	return u, nil
}
