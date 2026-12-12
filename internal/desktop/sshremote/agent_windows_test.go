//go:build windows

package sshremote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

var testPipeCounter atomic.Uint64

func startTestWindowsNamedPipe(t *testing.T, maxInstances uint32, onClient func(h windows.Handle)) string {
	t.Helper()
	pipePath := fmt.Sprintf(`\\.\pipe\whaleisle-sshremote-test-%d-%d`, os.Getpid(), testPipeCounter.Add(1))
	pathPtr, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		t.Fatal(err)
	}
	serverHandle, err := windows.CreateNamedPipe(
		pathPtr,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT,
		maxInstances,
		4096,
		4096,
		0,
		nil,
	)
	if err != nil {
		t.Fatalf("CreateNamedPipe(%s): %v", pipePath, err)
	}

	acceptEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(serverHandle)
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		var ov windows.Overlapped
		ov.HEvent = acceptEvent
		err := windows.ConnectNamedPipe(serverHandle, &ov)
		if err == windows.ERROR_IO_PENDING {
			_, _ = windows.WaitForSingleObject(acceptEvent, windows.INFINITE)
			var n uint32
			err = windows.GetOverlappedResult(serverHandle, &ov, &n, true)
		}
		if err != nil && err != windows.ERROR_PIPE_CONNECTED {
			return
		}
		if onClient != nil {
			onClient(serverHandle)
		}
	}()

	t.Cleanup(func() {
		_ = windows.CancelIoEx(serverHandle, nil)
		_ = windows.CloseHandle(serverHandle)
		<-done
		_ = windows.CloseHandle(acceptEvent)
	})
	return pipePath
}

func TestWindowsPipeConnReadDeadlineUnblocks(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	pipePath := startTestWindowsNamedPipe(t, 1, func(_ windows.Handle) {
		<-release
	})

	conn, err := dialWindowsNamedPipe(context.Background(), pipePath, 2*time.Second)
	if err != nil {
		t.Fatalf("dialWindowsNamedPipe: %v", err)
	}
	defer conn.Close()

	// Case 1: deadline set before Read.
	if err := conn.SetReadDeadline(time.Now().Add(80 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	buf := make([]byte, 16)
	start := time.Now()
	_, err = conn.Read(buf)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected os.ErrDeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Read with deadline took too long: %s", elapsed)
	}

	// Case 2: deadline updated concurrently while Read is blocked.
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("clear SetReadDeadline: %v", err)
	}
	readDone := make(chan error, 1)
	go func() {
		_, rerr := conn.Read(buf)
		readDone <- rerr
	}()

	time.Sleep(30 * time.Millisecond)
	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("concurrent SetReadDeadline: %v", err)
	}
	select {
	case err := <-readDone:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("expected os.ErrDeadlineExceeded after concurrent SetReadDeadline, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked Read did not unblock after concurrent SetReadDeadline")
	}
}

func TestWindowsPipeConnConcurrentCloseUnblocksRead(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	pipePath := startTestWindowsNamedPipe(t, 1, func(_ windows.Handle) {
		<-release
	})

	conn, err := dialWindowsNamedPipe(context.Background(), pipePath, 2*time.Second)
	if err != nil {
		t.Fatalf("dialWindowsNamedPipe: %v", err)
	}

	readDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, rerr := conn.Read(buf)
		readDone <- rerr
	}()

	time.Sleep(30 * time.Millisecond)
	if err := conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	select {
	case err := <-readDone:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("expected net.ErrClosed, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked Read did not unblock after Close")
	}

	// Second Close must be idempotent.
	if err := conn.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestWindowsPipeConnRoundTrip(t *testing.T) {
	pipePath := startTestWindowsNamedPipe(t, 1, func(h windows.Handle) {
		srv, err := newWindowsPipeConn(h, "server")
		if err != nil {
			return
		}
		// Do not close srv here because startTestWindowsNamedPipe owns h;
		// instead just clean up our event handles on exit.
		defer func() {
			srv.mu.Lock()
			closeEventHandles(srv.closeEvent, srv.readNotify, srv.writeNotify)
			srv.handle = windows.InvalidHandle
			srv.mu.Unlock()
		}()
		_ = srv.SetDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 4)
		if _, err := srv.Read(buf); err != nil {
			return
		}
		if string(buf) == "ping" {
			_, _ = srv.Write([]byte("pong"))
		}
	})

	conn, err := dialWindowsNamedPipe(context.Background(), pipePath, 2*time.Second)
	if err != nil {
		t.Fatalf("dialWindowsNamedPipe: %v", err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got := make([]byte, 4)
	n, err := conn.Read(got)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if string(got[:n]) != "pong" {
		t.Fatalf("got %q, want %q", string(got[:n]), "pong")
	}
}

func TestDialWindowsNamedPipeRespectsContextCancel(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	pipePath := startTestWindowsNamedPipe(t, 1, func(_ windows.Handle) {
		<-release
	})

	// Occupy the single pipe instance so the second dial gets ERROR_PIPE_BUSY.
	first, err := dialWindowsNamedPipe(context.Background(), pipePath, 2*time.Second)
	if err != nil {
		t.Fatalf("first dialWindowsNamedPipe: %v", err)
	}
	defer first.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	second, err := dialWindowsNamedPipe(ctx, pipePath, 5*time.Second)
	if err == nil {
		_ = second.Close()
		t.Fatal("expected busy pipe dial to fail on context cancellation")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("busy pipe dial did not respect context timeout: %s", elapsed)
	}
}
