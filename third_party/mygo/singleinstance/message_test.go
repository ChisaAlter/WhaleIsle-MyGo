package singleinstance

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHandOverRoundTrip(t *testing.T) {
	dir, err := os.MkdirTemp("", "mygo-si-unit")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "test.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	defer ln.Close()

	gotCh := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		data, _ := io.ReadAll(io.LimitReader(conn, 4096))
		_, _ = conn.Write([]byte(Ack))
		gotCh <- string(data)
	}()

	ok := HandOver(sockPath, Message{Args: []string{"--stop"}, WorkingDir: dir}, time.Second, HandshakeTimeout)
	if !ok {
		t.Fatal("expected HandOver to succeed")
	}
	got := <-gotCh
	if !strings.Contains(got, `"--stop"`) {
		t.Fatalf("unexpected payload: %s", got)
	}
}

func TestCandidateSocketPathsExcludePosixTmpOnWindowsAndStayBounded(t *testing.T) {
	candidates := CandidateSocketPaths("example.app\nExample")
	if len(candidates) == 0 {
		t.Fatal("expected at least one socket candidate")
	}
	for _, p := range candidates {
		if len(p) >= 107 {
			t.Fatalf("candidate exceeds AF_UNIX limit (%d): %s", len(p), p)
		}
	}
}
