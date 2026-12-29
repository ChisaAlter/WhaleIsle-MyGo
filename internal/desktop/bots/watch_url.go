package bots

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

// blockedWatchIPPrefixes excludes special-use, CGNAT, documentation, reserved,
// and IPv6 transition ranges that netip.Addr.IsGlobalUnicast alone does not
// reject (mirroring internal/desktop/imgcache).
var blockedWatchIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

// publicWatchIPv6Prefix restricts IPv6 targets to the global unicast
// allocation so transition ranges such as 64:ff9b::/96 are rejected.
var publicWatchIPv6Prefix = netip.MustParsePrefix("2000::/3")

// IsBlockedWatchAddr reports whether ip is non-public or otherwise restricted
// for outbound routine URL watch requests.
func IsBlockedWatchAddr(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return true
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() ||
		ip.IsPrivate() ||
		ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		(ip.Is6() && !publicWatchIPv6Prefix.Contains(ip)) {
		return true
	}
	for _, prefix := range blockedWatchIPPrefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

// NormalizeWatchHost returns a canonical lowercase host without trailing dots.
// IP literals without zones are unmapped to their canonical form.
func NormalizeWatchHost(host string) string {
	norm := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if norm == "" || strings.Contains(norm, "%") {
		return norm
	}
	if ip, err := netip.ParseAddr(norm); err == nil && ip.Zone() == "" {
		return ip.Unmap().String()
	}
	return norm
}

// IsLoopbackWatchHost reports whether host is localhost or a loopback IP literal.
func IsLoopbackWatchHost(host string) bool {
	norm := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if norm == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(norm)
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

// IsBlockedInternalWatchHost reports whether a normalized hostname belongs to
// a reserved internal namespace.
func IsBlockedInternalWatchHost(normHost string) bool {
	return normHost == "" ||
		strings.Contains(normHost, "%") ||
		strings.HasSuffix(normHost, ".localhost") ||
		normHost == "local" ||
		strings.HasSuffix(normHost, ".local") ||
		normHost == "internal" ||
		strings.HasSuffix(normHost, ".internal") ||
		normHost == "home.arpa" ||
		strings.HasSuffix(normHost, ".home.arpa")
}

// ValidateRoutineWatchURL checks that raw is an http/https URL without
// embedded credentials, zone identifiers, reserved internal hostnames, or
// non-public/link-local/private IP literals. Explicit loopback targets are
// permitted here and strictly bounded to same-host/same-port at fetch time.
func ValidateRoutineWatchURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("Invalid routine watch URL.")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return nil, errors.New("Routine watch URL must use http or https.")
	}
	if u.User != nil {
		return nil, errors.New("Routine watch URL must not include embedded credentials.")
	}
	host := u.Hostname()
	if host == "" || strings.Contains(u.Host, "%") || strings.Contains(host, "%") {
		return nil, errors.New("Invalid routine watch URL host.")
	}
	normHost := strings.TrimSuffix(strings.ToLower(host), ".")
	if IsBlockedInternalWatchHost(normHost) {
		return nil, errors.New("Routine watch URL host is not allowed.")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return nil, errors.New("Invalid routine watch URL host.")
		}
		if !ip.Unmap().IsLoopback() && IsBlockedWatchAddr(ip) {
			return nil, errors.New("Routine watch URL address is not allowed.")
		}
	}
	return u, nil
}
