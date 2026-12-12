package webview

import (
	"net"
	"strings"

	"github.com/egoist/mygo"
	browserurl "github.com/nlnwa/whatwg-url/url"
)

// BrowserURLAllowed admits public browsing and local development previews,
// never an application control address. Compare local aliases by real port,
// not by exact origin: a different scheme or loopback spelling is not a
// different control service.
func BrowserURLAllowed(raw, controlOrigin string) bool {
	if validateHTTPURL(raw) != nil {
		return false
	}
	// Use the engine's URL model before comparing aliases or default ports.
	target, err := browserurl.Parse(raw)
	if err != nil || target.Hostname() == "" || target.Username() != "" || target.Password() != "" {
		return false
	}
	control, err := browserurl.Parse(controlOrigin)
	if err != nil || control.Hostname() == "" {
		return true
	}
	targetHost, controlHost := browserHostName(target), browserHostName(control)
	sameHost := targetHost == controlHost || (localBrowserHost(targetHost) && localBrowserHost(controlHost))
	return !sameHost || target.DecodedPort() != control.DecodedPort()
}

func browserHostName(u *browserurl.Url) string {
	return strings.Trim(strings.TrimRight(strings.ToLower(u.Hostname()), "."), "[]")
}

func localBrowserHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func dispatchBrowserPopup(opts HostOptions, source *Host, raw string) {
	if opts.OnBrowserWindow != nil && validateHTTPURL(raw) == nil && (opts.AllowNavigation == nil || opts.AllowNavigation(raw)) {
		opts.OnBrowserWindow(source, raw)
	}
}

func hostDownloadPolicy(opts HostOptions) func(*mygo.DownloadEvent) {
	if opts.BrowserProfile || opts.TransientProfile {
		return func(e *mygo.DownloadEvent) { e.PreventDefault() }
	}
	// Authenticated product pages keep their existing sanitized downloads.
	return saveDownload
}
