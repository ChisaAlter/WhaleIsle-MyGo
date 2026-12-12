//go:build linux || darwin

package networkstatus

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"golang.org/x/sys/unix"
)

func activeNonLoopbackInterfaces() (map[int]bool, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("network availability: list interfaces: %w", err)
	}
	active := make(map[int]bool, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagRunning != 0 {
			active[iface.Index] = true
		}
	}
	return active, nil
}

// watchRouteSocket subscribes to an already-open non-blocking route socket
// before reading the initial snapshot, emits the initial availability
// synchronously, and then emits deduplicated transitions on kernel events until
// ctx is canceled or stop is called.
func watchRouteSocket(
	ctx context.Context,
	emit func(Availability),
	openSocket func() (int, error),
	readState func() (Availability, error),
) (func() error, error) {
	noop := func() error { return nil }
	if ctx.Err() != nil {
		return noop, ctx.Err()
	}
	safeEmit := func(a Availability) {
		if emit != nil {
			emit(a)
		}
	}

	sockFD, err := openSocket()
	if err != nil {
		safeEmit(Unknown)
		return noop, err
	}

	var pipeFDs [2]int
	if err := unix.Pipe(pipeFDs[:]); err != nil {
		_ = unix.Close(sockFD)
		safeEmit(Unknown)
		return noop, fmt.Errorf("network availability: create wake pipe: %w", err)
	}
	pipeR, pipeW := pipeFDs[0], pipeFDs[1]
	unix.CloseOnExec(pipeR)
	unix.CloseOnExec(pipeW)
	if err := unix.SetNonblock(pipeR, true); err != nil {
		_ = unix.Close(pipeR)
		_ = unix.Close(pipeW)
		_ = unix.Close(sockFD)
		safeEmit(Unknown)
		return noop, fmt.Errorf("network availability: configure wake pipe: %w", err)
	}
	if err := unix.SetNonblock(pipeW, true); err != nil {
		_ = unix.Close(pipeR)
		_ = unix.Close(pipeW)
		_ = unix.Close(sockFD)
		safeEmit(Unknown)
		return noop, fmt.Errorf("network availability: configure wake pipe: %w", err)
	}

	state, readErr := readState()
	safeEmit(state)

	watchCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	wakeClosed := make(chan struct{})
	var closeErr error

	// Bridge context cancellation to the self-pipe so unix.Poll unblocks immediately.
	go func() {
		defer close(wakeClosed)
		<-watchCtx.Done()
		var b [1]byte
		_, _ = unix.Write(pipeW, b[:])
	}()

	go func() {
		defer close(done)
		defer func() {
			cancel()
			<-wakeClosed
			if err := unix.Close(sockFD); err != nil && !errors.Is(err, unix.EBADF) {
				closeErr = fmt.Errorf("network availability: close route socket: %w", err)
			}
			_ = unix.Close(pipeR)
			_ = unix.Close(pipeW)
		}()

		buf := make([]byte, 8192)
		fds := []unix.PollFd{
			{Fd: int32(sockFD), Events: unix.POLLIN},
			{Fd: int32(pipeR), Events: unix.POLLIN},
		}
		for {
			fds[0].Revents = 0
			fds[1].Revents = 0
			_, err := unix.Poll(fds, -1)
			if err != nil {
				if errors.Is(err, unix.EINTR) {
					continue
				}
				return
			}
			if watchCtx.Err() != nil || fds[1].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0 {
				return
			}
			if fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
				// Drain any remaining error/data before checking if socket is dead.
				if fds[0].Revents&unix.POLLIN == 0 {
					return
				}
			}
			if fds[0].Revents&unix.POLLIN != 0 {
				if !drainSocket(sockFD, buf) {
					return
				}
				if watchCtx.Err() != nil {
					return
				}
				next, err := readState()
				if err == nil && next != state {
					state = next
					safeEmit(state)
				}
			}
		}
	}()

	var stopOnce sync.Once
	stop := func() error {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
		return closeErr
	}
	return stop, readErr
}

// drainSocket consumes all currently queued packets/bytes on a non-blocking fd.
// Returns false only if the fd reached EOF or a fatal read error.
func drainSocket(fd int, buf []byte) bool {
	for {
		n, err := unix.Read(fd, buf)
		if n > 0 {
			continue
		}
		if err == nil {
			return false // EOF on stream/pipe
		}
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
			return true
		}
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.ENOBUFS) {
			// ENOBUFS indicates netlink queue overrun; caller will re-read full state.
			return true
		}
		return false
	}
}
