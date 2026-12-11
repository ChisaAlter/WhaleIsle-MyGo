//go:build linux

package networkstatus

import (
	"encoding/binary"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func buildTestRouteMsg(family, dstLen, scope, routeType uint8, rtaType uint16, rtaPayload []byte) []byte {
	attrLen := unix.SizeofRtAttr + len(rtaPayload)
	paddedAttrLen := rtaAlign(attrLen)
	msgLen := unix.SizeofNlMsghdr + unix.SizeofRtMsg + paddedAttrLen
	buf := make([]byte, nlmsgAlign(msgLen))

	// NlMsghdr
	binary.NativeEndian.PutUint32(buf[0:4], uint32(msgLen))
	binary.NativeEndian.PutUint16(buf[4:6], unix.RTM_NEWROUTE)

	// RtMsg (use the real struct layout so field offsets match the kernel ABI).
	rtm := (*unix.RtMsg)(unsafe.Pointer(&buf[unix.SizeofNlMsghdr]))
	rtm.Family = family
	rtm.Dst_len = dstLen
	rtm.Scope = scope
	rtm.Type = routeType

	// RtAttr
	rta := buf[unix.SizeofNlMsghdr+unix.SizeofRtMsg:]
	binary.NativeEndian.PutUint16(rta[0:2], uint16(attrLen))
	binary.NativeEndian.PutUint16(rta[2:4], rtaType)
	copy(rta[unix.SizeofRtAttr:], rtaPayload)
	return buf
}

func TestHasLinuxDefaultRoute(t *testing.T) {
	active := map[int]bool{2: true}
	oif2 := make([]byte, 4)
	binary.NativeEndian.PutUint32(oif2, 2)
	oif9 := make([]byte, 4)
	binary.NativeEndian.PutUint32(oif9, 9)

	// IPv4 default route on active iface -> Online.
	msgV4 := buildTestRouteMsg(unix.AF_INET, 0, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, unix.RTA_OIF, oif2)
	if !hasLinuxDefaultRoute(msgV4, active) {
		t.Fatal("expected IPv4 default route on active iface to match")
	}

	// IPv6 default route on active iface -> Online.
	msgV6 := buildTestRouteMsg(unix.AF_INET6, 0, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, unix.RTA_OIF, oif2)
	if !hasLinuxDefaultRoute(msgV6, active) {
		t.Fatal("expected IPv6 default route on active iface to match")
	}

	// Non-unicast route with non-zero Scope must not match (guards against Scope/Type offset confusion).
	msgBlackhole := buildTestRouteMsg(unix.AF_INET, 0, unix.RTN_UNICAST, unix.RTN_BLACKHOLE, unix.RTA_OIF, oif2)
	if hasLinuxDefaultRoute(msgBlackhole, active) {
		t.Fatal("blackhole route must not match as unicast default route")
	}

	// Non-default route (/24) -> Offline.
	msgSubnet := buildTestRouteMsg(unix.AF_INET, 24, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, unix.RTA_OIF, oif2)
	if hasLinuxDefaultRoute(msgSubnet, active) {
		t.Fatal("non-default /24 route must not match as default route")
	}

	// Default route on inactive/loopback iface -> Offline.
	msgInactive := buildTestRouteMsg(unix.AF_INET, 0, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, unix.RTA_OIF, oif9)
	if hasLinuxDefaultRoute(msgInactive, active) {
		t.Fatal("default route on inactive interface must not match")
	}

	// Multipath default route containing active iface -> Online.
	mp := make([]byte, unix.SizeofRtNexthop)
	binary.NativeEndian.PutUint16(mp[0:2], uint16(unix.SizeofRtNexthop))
	binary.NativeEndian.PutUint32(mp[4:8], 2)
	msgMP := buildTestRouteMsg(unix.AF_INET, 0, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST, unix.RTA_MULTIPATH, mp)
	if !hasLinuxDefaultRoute(msgMP, active) {
		t.Fatal("expected multipath default route on active iface to match")
	}
}
