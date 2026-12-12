package update

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

// EnvUpdateProxy is a dedicated updater-only HTTP CONNECT route. It does not
// change the system, browser, Git, or provider transport.
const EnvUpdateProxy = "WHALEISLE_UPDATE_PROXY"

// ErrInvalidUpdateProxy deliberately does not include the rejected text.
var ErrInvalidUpdateProxy = errors.New("use an HTTP host and port without credentials, a path, or a query")

var proxyDNSLabel = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")

func validProxyHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !proxyDNSLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func parseDedicatedUpdateProxy(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 300 {
		return nil, ErrInvalidUpdateProxy
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil ||
		u.Opaque != "" || u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") ||
		!validProxyHost(u.Hostname()) {
		return nil, ErrInvalidUpdateProxy
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, ErrInvalidUpdateProxy
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort(strings.ToLower(u.Hostname()), strconv.Itoa(port))}, nil
}

// UpdateProxyPreference stores only a validated address; empty means the
// existing system/environment route, not a manually configured blank proxy.
func UpdateProxyPreference(manual bool, value string) (string, error) {
	if !manual {
		return "", nil
	}
	proxy, err := parseDedicatedUpdateProxy(value)
	if err != nil {
		return "", err
	}
	return proxy.String(), nil
}

type proxyPlan struct {
	proxy *url.URL
	err   error
}

type proxyPlanKey struct{}

// WithUpdateProxy snapshots the desktop updater's dedicated proxy choice for
// an operation. A nonempty operator override takes precedence, including when
// invalid. Shared download helpers do not acquire a dedicated route by default.
func WithUpdateProxy(ctx context.Context, preference string) context.Context {
	dedicated := preference
	if override := strings.TrimSpace(os.Getenv(EnvUpdateProxy)); override != "" {
		dedicated = override
	}
	var plan proxyPlan
	if dedicated != "" {
		plan.proxy, plan.err = parseDedicatedUpdateProxy(dedicated)
	}
	return context.WithValue(ctx, proxyPlanKey{}, plan)
}

func defaultUpdateProxy(ctx context.Context) context.Context {
	if _, ok := ctx.Value(proxyPlanKey{}).(proxyPlan); !ok {
		return WithUpdateProxy(ctx, "")
	}
	return ctx
}

type rejectedProxyTransport struct{ err error }

func (t rejectedProxyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}

// Every updater request (catalog, blockmap and installer) uses one proxy
// policy. A dedicated proxy overrides only normal updater transport. A
// configured but invalid or unreachable proxy never falls through to direct.
// Otherwise loopback targets bypass proxies, explicit environment variables
// take precedence, and platform resolvers honor OS static proxy and PAC
// settings.
func updateTransport(ctx context.Context) http.RoundTripper {
	plan, _ := ctx.Value(proxyPlanKey{}).(proxyPlan)
	if plan.err != nil {
		return rejectedProxyTransport{plan.err}
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		if plan.proxy != nil {
			return rejectedProxyTransport{errors.New("cannot apply a dedicated update proxy to the default custom transport")}
		}
		return http.DefaultTransport
	}
	t := base.Clone()
	t.Proxy = updateProxy
	if plan.proxy != nil {
		t.Proxy = func(*http.Request) (*url.URL, error) { return plan.proxy, nil }
	}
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
