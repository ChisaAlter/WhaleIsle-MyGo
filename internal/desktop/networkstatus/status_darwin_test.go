//go:build darwin

package networkstatus

import (
	"testing"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func TestHasDarwinDefaultRoute(t *testing.T) {
	active := map[int]bool{4: true}

	v4Default := &route.RouteMessage{
		Flags: unix.RTF_UP | unix.RTF_GATEWAY,
		Index: 4,
		Addrs: []route.Addr{
			unix.RTAX_DST:     &route.Inet4Addr{},
			unix.RTAX_NETMASK: &route.Inet4Addr{},
		},
	}
	if !hasDarwinDefaultRoute([]route.Message{v4Default}, active) {
		t.Fatal("expected IPv4 default route on active iface to match")
	}

	v6Default := &route.RouteMessage{
		Flags: unix.RTF_UP | unix.RTF_GATEWAY,
		Index: 4,
		Addrs: []route.Addr{
			unix.RTAX_DST:     &route.Inet6Addr{},
			unix.RTAX_NETMASK: &route.Inet6Addr{},
		},
	}
	if !hasDarwinDefaultRoute([]route.Message{v6Default}, active) {
		t.Fatal("expected IPv6 default route on active iface to match")
	}

	nonDefault := &route.RouteMessage{
		Flags: unix.RTF_UP,
		Index: 4,
		Addrs: []route.Addr{
			unix.RTAX_DST:     &route.Inet4Addr{IP: [4]byte{10, 0, 0, 0}},
			unix.RTAX_NETMASK: &route.Inet4Addr{IP: [4]byte{255, 0, 0, 0}},
		},
	}
	if hasDarwinDefaultRoute([]route.Message{nonDefault}, active) {
		t.Fatal("non-default route must not match")
	}

	blackhole := &route.RouteMessage{
		Flags: unix.RTF_UP | unix.RTF_BLACKHOLE,
		Index: 4,
		Addrs: []route.Addr{
			unix.RTAX_DST:     &route.Inet4Addr{},
			unix.RTAX_NETMASK: &route.Inet4Addr{},
		},
	}
	if hasDarwinDefaultRoute([]route.Message{blackhole}, active) {
		t.Fatal("blackhole route must not match")
	}
}
