//go:build windows

package sshremote

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	defaultWindowsSSHAgentPipe  = `\\.\pipe\openssh-ssh-agent`
	windowsPipeWaitSliceTimeout = 50 * time.Millisecond
)

var (
	kernel32DLL       = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = kernel32DLL.NewProc("WaitNamedPipeW")
)

func waitNamedPipe(name *uint16, timeoutMS uint32) error {
	r, _, err := procWaitNamedPipe.Call(uintptr(unsafe.Pointer(name)), uintptr(timeoutMS))
	if r == 0 {
		return err
	}
	return nil
}

func dialSSHAgent(ctx context.Context, timeout time.Duration) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sock := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	if sock != "" {
		if strings.HasPrefix(sock, `\\.\pipe\`) || strings.HasPrefix(sock, `\\?\pipe\`) {
			return dialWindowsNamedPipe(ctx, sock, timeout)
		}
		dialer := net.Dialer{Timeout: timeout}
		return dialer.DialContext(ctx, "unix", sock)
	}
	return dialWindowsNamedPipe(ctx, defaultWindowsSSHAgentPipe, timeout)
}

func dialWindowsNamedPipe(ctx context.Context, pipePath string, timeout time.Duration) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pathPtr, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	usedCtxDeadline := false
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
		usedCtxDeadline = true
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err == nil {
			return newWindowsPipeConn(h, pipePath)
		}
		if err != windows.ERROR_PIPE_BUSY {
			return nil, fmt.Errorf("windows openssh agent (%s): %w", pipePath, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// time.Until(ctxDeadline) can cross zero microseconds before ctx's timer
			// goroutine marks ctx.Err() == context.DeadlineExceeded.
			if usedCtxDeadline {
				return nil, context.DeadlineExceeded
			}
			return nil, fmt.Errorf("windows openssh agent (%s): %w", pipePath, os.ErrDeadlineExceeded)
		}
		slice := remaining
		if slice > windowsPipeWaitSliceTimeout {
			slice = windowsPipeWaitSliceTimeout
		}
		waitMS := uint32(slice.Milliseconds())
		if waitMS == 0 {
			waitMS = 1
		}
		if werr := waitNamedPipe(pathPtr, waitMS); werr != nil && werr != windows.ERROR_SEM_TIMEOUT {
			return nil, fmt.Errorf("windows openssh agent (%s): %w", pipePath, werr)
		}
	}
}

type windowsPipeAddr string

func (a windowsPipeAddr) Network() string { return "pipe" }
func (a windowsPipeAddr) String() string  { return string(a) }

type windowsPipeConn struct {
	path string

	mu            sync.Mutex
	handle        windows.Handle
	closed        bool
	activeOps     int
	readDeadline  time.Time
	writeDeadline time.Time
	closeEvent    windows.Handle // manual-reset event signaled when Close starts
	readNotify    windows.Handle // auto-reset event signaled on read deadline changes
	writeNotify   windows.Handle // auto-reset event signaled on write deadline changes
	drainCh       chan struct{}  // closed once closed==true and activeOps==0
}

func newWindowsPipeConn(h windows.Handle, pipePath string) (*windowsPipeConn, error) {
	closeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	readNotify, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(closeEv)
		_ = windows.CloseHandle(h)
		return nil, err
	}
	writeNotify, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(readNotify)
		_ = windows.CloseHandle(closeEv)
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return &windowsPipeConn{
		path:        pipePath,
		handle:      h,
		closeEvent:  closeEv,
		readNotify:  readNotify,
		writeNotify: writeNotify,
		drainCh:     make(chan struct{}),
	}, nil
}

func (c *windowsPipeConn) beginOp() (windows.Handle, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.handle == windows.InvalidHandle {
		return windows.InvalidHandle, net.ErrClosed
	}
	c.activeOps++
	return c.handle, nil
}

func (c *windowsPipeConn) endOp() {
	c.mu.Lock()
	c.activeOps--
	shouldClose := c.closed && c.activeOps == 0
	var h, closeEv, readNotify, writeNotify windows.Handle
	if shouldClose {
		h = c.handle
		c.handle = windows.InvalidHandle
		closeEv = c.closeEvent
		c.closeEvent = 0
		readNotify = c.readNotify
		c.readNotify = 0
		writeNotify = c.writeNotify
		c.writeNotify = 0
	}
	drainCh := c.drainCh
	c.mu.Unlock()

	if shouldClose {
		if h != windows.InvalidHandle {
			_ = windows.CloseHandle(h)
		}
		closeEventHandles(closeEv, readNotify, writeNotify)
		close(drainCh)
	}
}

func closeEventHandles(handles ...windows.Handle) {
	for _, ev := range handles {
		if ev != 0 {
			_ = windows.CloseHandle(ev)
		}
	}
}

func (c *windowsPipeConn) isClosed() bool {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}

func (c *windowsPipeConn) deadlineFor(isWrite bool) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if isWrite {
		return c.writeDeadline
	}
	return c.readDeadline
}

func (c *windowsPipeConn) Read(p []byte) (int, error) {
	return c.doIO(p, false)
}

func (c *windowsPipeConn) Write(p []byte) (int, error) {
	return c.doIO(p, true)
}

func (c *windowsPipeConn) doIO(p []byte, isWrite bool) (int, error) {
	h, err := c.beginOp()
	if err != nil {
		return 0, err
	}
	defer c.endOp()

	if dl := c.deadlineFor(isWrite); !dl.IsZero() && !time.Now().Before(dl) {
		return 0, os.ErrDeadlineExceeded
	}
	if len(p) == 0 {
		return 0, nil
	}

	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ioEvent)

	var ov windows.Overlapped
	ov.HEvent = ioEvent

	var n uint32
	if isWrite {
		err = windows.WriteFile(h, p, &n, &ov)
	} else {
		err = windows.ReadFile(h, p, &n, &ov)
	}
	if err == nil {
		return int(n), nil
	}
	if !isWrite && err == windows.ERROR_MORE_DATA {
		return int(n), nil
	}
	if err != windows.ERROR_IO_PENDING {
		if c.isClosed() {
			return 0, net.ErrClosed
		}
		if !isWrite && (err == windows.ERROR_BROKEN_PIPE || err == windows.ERROR_HANDLE_EOF) {
			return 0, io.EOF
		}
		return 0, err
	}

	notifyEv := c.readNotify
	if isWrite {
		notifyEv = c.writeNotify
	}
	handles := []windows.Handle{ioEvent, c.closeEvent, notifyEv}
	var waitErr error
	for {
		waitMS := uint32(windows.INFINITE)
		if dl := c.deadlineFor(isWrite); !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				waitErr = os.ErrDeadlineExceeded
				break
			}
			ms := rem.Milliseconds()
			if ms <= 0 {
				ms = 1
			}
			if ms > math.MaxUint32-1 {
				waitMS = math.MaxUint32 - 1
			} else {
				waitMS = uint32(ms)
			}
		}

		res, werr := windows.WaitForMultipleObjects(handles, false, waitMS)
		switch res {
		case windows.WAIT_OBJECT_0:
			// Overlapped I/O completed.
			if gerr := windows.GetOverlappedResult(h, &ov, &n, true); gerr != nil {
				if !isWrite && gerr == windows.ERROR_MORE_DATA {
					return int(n), nil
				}
				if gerr == windows.ERROR_OPERATION_ABORTED && c.isClosed() {
					return 0, net.ErrClosed
				}
				if !isWrite && (gerr == windows.ERROR_BROKEN_PIPE || gerr == windows.ERROR_HANDLE_EOF) {
					if n > 0 {
						return int(n), nil
					}
					return 0, io.EOF
				}
				return int(n), gerr
			}
			return int(n), nil
		case windows.WAIT_OBJECT_0 + 1:
			waitErr = net.ErrClosed
			goto cancel
		case windows.WAIT_OBJECT_0 + 2:
			// Deadline changed; recompute remaining wait time.
			continue
		case uint32(windows.WAIT_TIMEOUT):
			if dl := c.deadlineFor(isWrite); !dl.IsZero() && !time.Now().Before(dl) {
				waitErr = os.ErrDeadlineExceeded
				goto cancel
			}
			continue
		default:
			if werr != nil {
				waitErr = werr
			} else {
				waitErr = fmt.Errorf("windows pipe wait returned %d", res)
			}
			goto cancel
		}
	}

cancel:
	// Cancel this overlapped operation and always wait for GetOverlappedResult
	// to drain before returning so the kernel cannot touch p or &ov after return.
	_ = windows.CancelIoEx(h, &ov)
	gerr := windows.GetOverlappedResult(h, &ov, &n, true)
	if gerr == nil || (!isWrite && gerr == windows.ERROR_MORE_DATA) {
		return int(n), nil
	}
	if gerr == windows.ERROR_OPERATION_ABORTED {
		return 0, waitErr
	}
	if !isWrite && (gerr == windows.ERROR_BROKEN_PIPE || gerr == windows.ERROR_HANDLE_EOF) {
		if n > 0 {
			return int(n), nil
		}
		if waitErr == net.ErrClosed {
			return 0, net.ErrClosed
		}
		return 0, io.EOF
	}
	if waitErr != nil {
		return 0, waitErr
	}
	return 0, gerr
}

func (c *windowsPipeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		drainCh := c.drainCh
		c.mu.Unlock()
		<-drainCh
		return nil
	}
	c.closed = true
	h := c.handle
	if c.closeEvent != 0 {
		_ = windows.SetEvent(c.closeEvent)
	}
	active := c.activeOps
	var closeEv, readNotify, writeNotify windows.Handle
	if active == 0 {
		c.handle = windows.InvalidHandle
		closeEv = c.closeEvent
		c.closeEvent = 0
		readNotify = c.readNotify
		c.readNotify = 0
		writeNotify = c.writeNotify
		c.writeNotify = 0
	}
	drainCh := c.drainCh
	c.mu.Unlock()

	if h != windows.InvalidHandle && active > 0 {
		_ = windows.CancelIoEx(h, nil)
	}
	if active == 0 {
		var closeErr error
		if h != windows.InvalidHandle {
			closeErr = windows.CloseHandle(h)
		}
		closeEventHandles(closeEv, readNotify, writeNotify)
		close(drainCh)
		return closeErr
	}
	<-drainCh
	return nil
}

func (c *windowsPipeConn) LocalAddr() net.Addr  { return windowsPipeAddr(c.path) }
func (c *windowsPipeConn) RemoteAddr() net.Addr { return windowsPipeAddr(c.path) }

func (c *windowsPipeConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.readDeadline = t
	c.writeDeadline = t
	if c.readNotify != 0 {
		_ = windows.SetEvent(c.readNotify)
	}
	if c.writeNotify != 0 {
		_ = windows.SetEvent(c.writeNotify)
	}
	return nil
}

func (c *windowsPipeConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.readDeadline = t
	if c.readNotify != 0 {
		_ = windows.SetEvent(c.readNotify)
	}
	return nil
}

func (c *windowsPipeConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.writeDeadline = t
	if c.writeNotify != 0 {
		_ = windows.SetEvent(c.writeNotify)
	}
	return nil
}
