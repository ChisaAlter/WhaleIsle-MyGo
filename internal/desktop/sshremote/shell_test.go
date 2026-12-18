package sshremote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type shellTestServer struct {
	listener net.Listener
	done     chan struct{}

	mu        sync.Mutex
	signer    ssh.Signer
	ptys      []ptyRequest
	resizes   []windowChange
	execs     []string
	shells    int
	connected map[net.Conn]bool
}

type ptyRequest struct {
	Term string
	Cols uint32
	Rows uint32
}

type windowChange struct {
	Cols uint32
	Rows uint32
}

func newShellTestServer(t *testing.T) *shellTestServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	s := &shellTestServer{listener: listener, signer: signer, connected: map[net.Conn]bool{}, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.connected[conn] = true
			signer := s.signer
			s.mu.Unlock()
			go s.serve(conn, signer)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-s.done
		s.mu.Lock()
		for conn := range s.connected {
			_ = conn.Close()
		}
		s.mu.Unlock()
	})
	return s
}

func (s *shellTestServer) addr() string { return s.listener.Addr().String() }
func (s *shellTestServer) port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}
func (s *shellTestServer) hostKey() ssh.PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signer.PublicKey()
}
func (s *shellTestServer) rotateHostKey(t *testing.T) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.signer = signer
	s.mu.Unlock()
}
func (s *shellTestServer) snapshot() ([]ptyRequest, []windowChange, []string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ptyRequest(nil), s.ptys...), append([]windowChange(nil), s.resizes...), append([]string(nil), s.execs...), s.shells
}

func (s *shellTestServer) serve(raw net.Conn, signer ssh.Signer) {
	defer raw.Close()
	defer func() { s.mu.Lock(); delete(s.connected, raw); s.mu.Unlock() }()
	config := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if meta.User() == "mirror" && len(password) > 0 {
			return nil, nil
		}
		return nil, fmt.Errorf("bad credentials")
	}}
	config.AddHostKey(signer)
	conn, channels, requests, err := ssh.NewServerConn(raw, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	defer conn.Close()
	for next := range channels {
		if next.ChannelType() != "session" {
			_ = next.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		channel, reqs, err := next.Accept()
		if err != nil {
			continue
		}
		go s.serveSession(channel, reqs)
	}
}

func (s *shellTestServer) serveSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer channel.Close()
	started := make(chan struct{})
	go func() {
		buf := make([]byte, 512)
		<-started
		for {
			n, err := channel.Read(buf)
			if n > 0 {
				input := string(buf[:n])
				_, _ = channel.Write(buf[:n])
				if strings.Contains(input, "exit-now") {
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{7}))
					_ = channel.CloseWrite()
					_ = channel.Close()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for req := range requests {
		switch req.Type {
		case "pty-req":
			var payload struct {
				Term   string
				Width  uint32
				Height uint32
				PixelW uint32
				PixelH uint32
				Modes  string
			}
			if ssh.Unmarshal(req.Payload, &payload) != nil {
				_ = req.Reply(false, nil)
				continue
			}
			s.mu.Lock()
			s.ptys = append(s.ptys, ptyRequest{Term: payload.Term, Cols: payload.Width, Rows: payload.Height})
			s.mu.Unlock()
			_ = req.Reply(true, nil)
		case "window-change":
			var payload struct {
				Width  uint32
				Height uint32
				PixelW uint32
				PixelH uint32
			}
			if ssh.Unmarshal(req.Payload, &payload) == nil {
				s.mu.Lock()
				s.resizes = append(s.resizes, windowChange{Cols: payload.Width, Rows: payload.Height})
				s.mu.Unlock()
			}
			_ = req.Reply(false, nil)
		case "exec":
			var payload struct{ Command string }
			if ssh.Unmarshal(req.Payload, &payload) != nil {
				_ = req.Reply(false, nil)
				continue
			}
			s.mu.Lock()
			s.execs = append(s.execs, payload.Command)
			s.mu.Unlock()
			close(started)
			_ = req.Reply(true, nil)
		case "shell":
			s.mu.Lock()
			s.shells++
			s.mu.Unlock()
			close(started)
			_ = req.Reply(true, nil)
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func shellClientConfig(t *testing.T, server *shellTestServer, userData string) (TunnelConfig, DialOptions) {
	t.Helper()
	return TunnelConfig{
			Host:     "127.0.0.1",
			Port:     server.port(),
			User:     "mirror",
			Password: "test-password",
		}, DialOptions{
			KnownHostsFile:  filepath.Join(userData, "known_hosts"),
			TrustOnFirstUse: true,
			HostKeyMode:     HostKeyAcceptNew,
		}
}

func TestRemoteShellIOResizeStartAndClose(t *testing.T) {
	server := newShellTestServer(t)
	userData := t.TempDir()
	cfg, opts := shellClientConfig(t, server, userData)
	client, err := DialClient(context.Background(), cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	remoteDir := "/opt/dir with space/it's-here"
	shell, err := OpenShell(context.Background(), client, remoteDir, 91, 27)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shell.Write([]byte("round-trip")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	type readResult struct {
		n   int
		err error
	}
	readCh := make(chan readResult, 1)
	go func() {
		n, err := shell.Read(buf)
		readCh <- readResult{n: n, err: err}
	}()
	var out bytes.Buffer
	select {
	case got := <-readCh:
		if got.err != nil {
			t.Fatal(got.err)
		}
		out.Write(buf[:got.n])
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for echo")
	}
	deadline := time.Now().Add(2 * time.Second)
	if !strings.Contains(out.String(), "round-trip") {
		t.Fatalf("missing echo output: %q", out.String())
	}
	if err := shell.Resize(113, 41); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, resizes, _, _ := server.snapshot()
		if len(resizes) > 0 {
			if resizes[0].Cols != 113 || resizes[0].Rows != 41 {
				t.Fatalf("resize = %+v", resizes[0])
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	ptys, resizes, execs, shells := server.snapshot()
	if len(ptys) != 1 || ptys[0].Term != "xterm-256color" || ptys[0].Cols != 91 || ptys[0].Rows != 27 {
		t.Fatalf("pty = %+v", ptys)
	}
	if len(resizes) == 0 {
		t.Fatal("window-change was not received")
	}
	if shells != 0 || len(execs) != 1 {
		t.Fatalf("execs=%v shells=%d", execs, shells)
	}
	want := `cd -- '/opt/dir with space/it'\''s-here' 2>/dev/null; exec "${SHELL:-/bin/sh}" -l`
	if execs[0] != want {
		t.Fatalf("start command\n got: %q\nwant: %q", execs[0], want)
	}
	if err := shell.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-shell.done:
	case <-time.After(2 * time.Second):
		t.Fatal("session did not end after Close")
	}
}

func TestRemoteShellExitStatus(t *testing.T) {
	server := newShellTestServer(t)
	cfg, opts := shellClientConfig(t, server, t.TempDir())
	client, err := DialClient(context.Background(), cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	shell, err := OpenShell(context.Background(), client, "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shell.Write([]byte("exit-now\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-shell.done:
	case <-time.After(2 * time.Second):
		t.Fatal("session did not exit")
	}
	status, ok := shell.ExitStatus()
	if !ok || status != 7 {
		t.Fatalf("exit status = %d,%v", status, ok)
	}
	_, _, execs, shells := server.snapshot()
	if len(execs) != 0 || shells != 1 {
		t.Fatalf("execs=%v shells=%d", execs, shells)
	}
}

func TestDialClientHostKeyPolicies(t *testing.T) {
	server := newShellTestServer(t)
	userData := t.TempDir()
	cfg, opts := shellClientConfig(t, server, userData)
	client, err := DialClient(context.Background(), cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()

	server.rotateHostKey(t)
	client, err = DialClient(context.Background(), cfg, opts)
	if err == nil {
		_ = client.Close()
		t.Fatal("changed host key was accepted")
	}
	var changed *HostKeyChanged
	if !errors.As(err, &changed) {
		t.Fatalf("changed host key error = %T %v", err, err)
	}

	verifyOpts := opts
	verifyOpts.KnownHostsFile = filepath.Join(userData, "verify_known_hosts")
	verifyOpts.TrustOnFirstUse = false
	verifyOpts.HostKeyMode = HostKeyVerify
	client, err = DialClient(context.Background(), cfg, verifyOpts)
	if err == nil {
		_ = client.Close()
		t.Fatal("unknown host key was accepted in verify mode")
	}
	var unknown *UnknownHostKey
	if !errors.As(err, &unknown) {
		t.Fatalf("unknown host key error = %T %v", err, err)
	}
	if err := AcceptHostKey(verifyOpts.KnownHostsFile, server.addr(), server.hostKey()); err != nil {
		t.Fatal(err)
	}
	client, err = DialClient(context.Background(), cfg, verifyOpts)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
}

func TestDialClientDoesNotWriteSecrets(t *testing.T) {
	server := newShellTestServer(t)
	cfg, opts := shellClientConfig(t, server, t.TempDir())
	cfg.Password = "secret-never-logged"
	client, err := DialClient(context.Background(), cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	entries, err := os.ReadDir(filepath.Dir(opts.KnownHostsFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(opts.KnownHostsFile), entry.Name()))
		if err == nil && bytes.Contains(data, []byte(cfg.Password)) {
			t.Fatalf("secret persisted in %s", entry.Name())
		}
	}
}
