//go:build linux

package networkstatus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Watch subscribes to Linux AF_NETLINK (NETLINK_ROUTE) link, address, and route
// change notifications before reading the initial local connectivity snapshot.
// Subsequent reads happen only on kernel events, emitting deduplicated Online
// and Offline transitions. stop unblocks the watcher, closes descriptors, and
// waits for the goroutine to exit.
func Watch(ctx context.Context, emit func(Availability)) (func() error, error) {
	return watchRouteSocket(ctx, emit, openLinuxNetlinkSocket, readLinuxAvailability)
}

func openLinuxNetlinkSocket() (int, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return -1, fmt.Errorf("network availability: open AF_NETLINK socket: %w", err)
	}
	sa := &unix.SockaddrNetlink{
		Family: unix.AF_NETLINK,
		Groups: unix.RTMGRP_LINK |
			unix.RTMGRP_IPV4_IFADDR |
			unix.RTMGRP_IPV6_IFADDR |
			unix.RTMGRP_IPV4_ROUTE |
			unix.RTMGRP_IPV6_ROUTE,
	}
	if err := unix.Bind(fd, sa); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("network availability: bind AF_NETLINK socket: %w", err)
	}
	return fd, nil
}

func readLinuxAvailability() (Availability, error) {
	activeIfaces, err := activeNonLoopbackInterfaces()
	if err != nil {
		return Unknown, err
	}
	if len(activeIfaces) == 0 {
		return Offline, nil
	}
	raw, err := netlinkDumpRoutes()
	if err != nil {
		return Unknown, err
	}
	if hasLinuxDefaultRoute(raw, activeIfaces) {
		return Online, nil
	}
	return Offline, nil
}

func netlinkDumpRoutes() ([]byte, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return nil, fmt.Errorf("network availability: open route dump socket: %w", err)
	}
	defer unix.Close(fd)

	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, fmt.Errorf("network availability: bind route dump socket: %w", err)
	}

	reqLen := uint32(unix.SizeofNlMsghdr + unix.SizeofRtMsg)
	req := make([]byte, reqLen)
	hdr := (*unix.NlMsghdr)(unsafe.Pointer(&req[0]))
	hdr.Len = reqLen
	hdr.Type = unix.RTM_GETROUTE
	hdr.Flags = unix.NLM_F_REQUEST | unix.NLM_F_DUMP
	hdr.Seq = 1
	rtm := (*unix.RtMsg)(unsafe.Pointer(&req[unix.SizeofNlMsghdr]))
	rtm.Family = unix.AF_UNSPEC

	if err := unix.Sendto(fd, req, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, fmt.Errorf("network availability: send RTM_GETROUTE: %w", err)
	}

	buf := make([]byte, 32768)
	var out []byte
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return nil, fmt.Errorf("network availability: read RTM_GETROUTE: %w", err)
		}
		if n == 0 {
			break
		}
		chunk := buf[:n]
		out = append(out, chunk...)
		if containsNetlinkDoneOrError(chunk) {
			break
		}
	}
	return out, nil
}

func nlmsgAlign(n int) int {
	return (n + unix.NLMSG_ALIGNTO - 1) &^ (unix.NLMSG_ALIGNTO - 1)
}

func rtaAlign(n int) int {
	return (n + unix.RTA_ALIGNTO - 1) &^ (unix.RTA_ALIGNTO - 1)
}

func containsNetlinkDoneOrError(b []byte) bool {
	for len(b) >= unix.SizeofNlMsghdr {
		msgLen := int(binary.NativeEndian.Uint32(b[0:4]))
		msgType := binary.NativeEndian.Uint16(b[4:6])
		if msgLen < unix.SizeofNlMsghdr || msgLen > len(b) {
			return true
		}
		if msgType == unix.NLMSG_DONE || msgType == unix.NLMSG_ERROR {
			return true
		}
		step := nlmsgAlign(msgLen)
		if step <= 0 || step >= len(b) {
			break
		}
		b = b[step:]
	}
	return false
}

const (
	rtmFamilyOffset = unsafe.Offsetof(unix.RtMsg{}.Family)
	rtmDstLenOffset = unsafe.Offsetof(unix.RtMsg{}.Dst_len)
	rtmTypeOffset   = unsafe.Offsetof(unix.RtMsg{}.Type)
)

// hasLinuxDefaultRoute inspects raw RTM_NEWROUTE netlink messages and reports
// whether at least one IPv4 or IPv6 unicast default route (Dst_len == 0) points
// to an interface in activeIfaces.
func hasLinuxDefaultRoute(b []byte, activeIfaces map[int]bool) bool {
	for len(b) >= unix.SizeofNlMsghdr {
		msgLen := int(binary.NativeEndian.Uint32(b[0:4]))
		msgType := binary.NativeEndian.Uint16(b[4:6])
		if msgLen < unix.SizeofNlMsghdr || msgLen > len(b) {
			break
		}
		if msgType == unix.NLMSG_DONE {
			break
		}
		if msgType == unix.RTM_NEWROUTE && msgLen >= unix.SizeofNlMsghdr+unix.SizeofRtMsg {
			payload := b[unix.SizeofNlMsghdr:msgLen]
			family := payload[rtmFamilyOffset]
			dstLen := payload[rtmDstLenOffset]
			routeType := payload[rtmTypeOffset]
			if (family == unix.AF_INET || family == unix.AF_INET6) &&
				dstLen == 0 &&
				routeType == unix.RTN_UNICAST {
				attrs := payload[unix.SizeofRtMsg:]
				if routeAttrsMatchActiveIface(attrs, activeIfaces) {
					return true
				}
			}
		}
		step := nlmsgAlign(msgLen)
		if step <= 0 || step >= len(b) {
			break
		}
		b = b[step:]
	}
	return false
}

func routeAttrsMatchActiveIface(attrs []byte, activeIfaces map[int]bool) bool {
	for len(attrs) >= unix.SizeofRtAttr {
		rtaLen := int(binary.NativeEndian.Uint16(attrs[0:2]))
		rtaType := binary.NativeEndian.Uint16(attrs[2:4])
		if rtaLen < unix.SizeofRtAttr || rtaLen > len(attrs) {
			break
		}
		val := attrs[unix.SizeofRtAttr:rtaLen]
		switch rtaType {
		case unix.RTA_OIF:
			if len(val) >= 4 {
				oif := int(int32(binary.NativeEndian.Uint32(val[0:4])))
				if activeIfaces[oif] {
					return true
				}
			}
		case unix.RTA_MULTIPATH:
			if multipathMatchesActiveIface(val, activeIfaces) {
				return true
			}
		}
		step := rtaAlign(rtaLen)
		if step <= 0 || step >= len(attrs) {
			break
		}
		attrs = attrs[step:]
	}
	return false
}

func multipathMatchesActiveIface(b []byte, activeIfaces map[int]bool) bool {
	for len(b) >= unix.SizeofRtNexthop {
		nhLen := int(binary.NativeEndian.Uint16(b[0:2]))
		if nhLen < unix.SizeofRtNexthop || nhLen > len(b) {
			break
		}
		ifIndex := int(int32(binary.NativeEndian.Uint32(b[4:8])))
		if activeIfaces[ifIndex] {
			return true
		}
		step := rtaAlign(nhLen)
		if step <= 0 || step >= len(b) {
			break
		}
		b = b[step:]
	}
	return false
}
