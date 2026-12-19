package state

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

type testConn struct{ closed atomic.Bool }

func (c *testConn) Read([]byte) (int, error)    { return 0, io.EOF }
func (c *testConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *testConn) Close() error                { c.closed.Store(true); return nil }

func TestAsyncConnStartPollCancel(t *testing.T) {
	a := &AsyncConn{}
	if a.Pending() {
		t.Fatal("new AsyncConn must not be pending")
	}
	conn := &testConn{}
	release := make(chan struct{})
	done := make(chan struct{})
	a.Start(func(ctx context.Context) (io.ReadWriteCloser, error) {
		<-release
		return conn, nil
	}, func() { close(done) })
	if !a.Pending() {
		t.Fatal("attempt not pending after Start")
	}
	if _, ok := a.Poll(); ok {
		t.Fatal("Poll finished before open returned")
	}
	close(release)
	<-done
	result, ok := a.Poll()
	if !ok || result.Conn != conn || result.Err != nil {
		t.Fatalf("Poll = %+v, %v", result, ok)
	}
	if a.Pending() {
		t.Fatal("still pending after consumed result")
	}
}

func TestAsyncConnCancelClosesLateConn(t *testing.T) {
	a := &AsyncConn{}
	conn := &testConn{}
	started := make(chan struct{})
	a.Start(func(ctx context.Context) (io.ReadWriteCloser, error) {
		close(started)
		<-ctx.Done()
		return conn, nil
	}, nil)
	<-started
	a.Cancel()
	deadline := time.Now().Add(2 * time.Second)
	for !conn.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !conn.closed.Load() {
		t.Fatal("cancelled attempt leaked its late connection")
	}
}

func TestAsyncConnPropagatesError(t *testing.T) {
	a := &AsyncConn{}
	want := errors.New("dial failed")
	done := make(chan struct{})
	a.Start(func(ctx context.Context) (io.ReadWriteCloser, error) {
		return nil, want
	}, func() { close(done) })
	<-done
	result, ok := a.Poll()
	if !ok || !errors.Is(result.Err, want) || result.Conn != nil {
		t.Fatalf("Poll = %+v, %v", result, ok)
	}
}
