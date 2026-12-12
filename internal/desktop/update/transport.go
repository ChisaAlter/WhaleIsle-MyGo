package update

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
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
