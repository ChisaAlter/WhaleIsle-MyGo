//go:build darwin

package networkstatus

import (
	"context"
	"fmt"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// Watch subscribes to macOS AF_ROUTE routing socket messages before reading the
// initial local connectivity snapshot. Subsequent reads happen only on kernel
// routing messages, emitting deduplicated Online and Offline transitions. stop
// unblocks the watcher, closes descriptors, and waits for the goroutine to exit.
func Watch(ctx context.Context, emit func(Availability)) (func() error, error) {
	return watchRouteSocket(ctx, emit, openDarwinRouteSocket, readDarwinAvailability)
}

func openDarwinRouteSocket() (int, error) {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err != nil {
		return -1, fmt.Errorf("network availability: open AF_ROUTE socket: %w", err)
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("network availability: configure AF_ROUTE socket: %w", err)
	}
	return fd, nil
}

func readDarwinAvailability() (Availability, error) {
	activeIfaces, err := activeNonLoopbackInterfaces()
	if err != nil {
		return Unknown, err
	}
	if len(activeIfaces) == 0 {
		return Offline, nil
	}
	rib, err := route.FetchRIB(unix.AF_UNSPEC, route.RIBTypeRoute, 0)
	if err != nil {
		return Unknown, fmt.Errorf("network availability: fetch routing table: %w", err)
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return Unknown, fmt.Errorf("network availability: parse routing table: %w", err)
	}
	if hasDarwinDefaultRoute(msgs, activeIfaces) {
		return Online, nil
	}
	return Offline, nil
}

func hasDarwinDefaultRoute(msgs []route.Message, activeIfaces map[int]bool) bool {
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok {
			continue
		}
		if rm.Flags&unix.RTF_UP == 0 {
			continue
		}
		if rm.Flags&(unix.RTF_HOST|unix.RTF_REJECT|unix.RTF_BLACKHOLE) != 0 {
			continue
		}
		if !isDarwinDefaultDest(rm.Addrs) {
			continue
		}
		if activeIfaces[rm.Index] {
			return true
		}
		if unix.RTAX_IFP < len(rm.Addrs) {
			if link, ok := rm.Addrs[unix.RTAX_IFP].(*route.LinkAddr); ok && activeIfaces[link.Index] {
				return true
			}
		}
	}
	return false
}

func isDarwinDefaultDest(addrs []route.Addr) bool {
	if unix.RTAX_DST >= len(addrs) || addrs[unix.RTAX_DST] == nil {
		return false
	}
	switch dst := addrs[unix.RTAX_DST].(type) {
	case *route.Inet4Addr:
		if dst.IP != ([4]byte{}) {
			return false
		}
		if unix.RTAX_NETMASK < len(addrs) && addrs[unix.RTAX_NETMASK] != nil {
			mask, ok := addrs[unix.RTAX_NETMASK].(*route.Inet4Addr)
			if !ok || mask.IP != ([4]byte{}) {
				return false
			}
		}
		return true
	case *route.Inet6Addr:
		if dst.IP != ([16]byte{}) {
			return false
		}
		if unix.RTAX_NETMASK < len(addrs) && addrs[unix.RTAX_NETMASK] != nil {
			mask, ok := addrs[unix.RTAX_NETMASK].(*route.Inet6Addr)
			if !ok || mask.IP != ([16]byte{}) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
