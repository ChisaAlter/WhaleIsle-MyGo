package sshremote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// RemoteShell is one interactive shell session. It implements the terminal
// plugin's Conn contract, including Resize(cols, rows).
type RemoteShell struct {
	session *ssh.Session
	stdin   io.WriteCloser
	output  *shellOutput
	done    chan struct{}

	mu         sync.Mutex
	closeOnce  sync.Once
	exitStatus int
	exitValid  bool
	exitErr    error
}

type shellOutput struct {
	mu     sync.Mutex
	cond   *sync.Cond
	data   []byte
	closed bool
}

func newShellOutput() *shellOutput {
	out := &shellOutput{}
	out.cond = sync.NewCond(&out.mu)
	return out
}

func (out *shellOutput) Write(p []byte) (int, error) {
	out.mu.Lock()
	if out.closed {
		out.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	out.data = append(out.data, p...)
	out.cond.Signal()
	out.mu.Unlock()
	return len(p), nil
}

func (out *shellOutput) Read(p []byte) (int, error) {
	out.mu.Lock()
	for len(out.data) == 0 && !out.closed {
		out.cond.Wait()
	}
	if len(out.data) == 0 && out.closed {
		out.mu.Unlock()
		return 0, io.EOF
	}
	n := copy(p, out.data)
	copy(out.data, out.data[n:])
	out.data = out.data[:len(out.data)-n]
	out.mu.Unlock()
	return n, nil
}

func (out *shellOutput) Close() {
	out.mu.Lock()
	out.closed = true
	out.cond.Broadcast()
	out.mu.Unlock()
}

func posixShellQuote(s string) string {
	quoteEscape := string([]byte{'\'', '\\', '\'', '\''})
	return "'" + strings.ReplaceAll(s, "'", quoteEscape) + "'"
}

// OpenShell starts an interactive shell on client. The caller retains ownership
// of client; Close closes only this session.
func OpenShell(ctx context.Context, client *ssh.Client, remoteDir string, cols, rows int) (*RemoteShell, error) {
	if client == nil {
		return nil, fmt.Errorf("ssh client required")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	fail := func(err error) error {
		_ = session.Close()
		return err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := session.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		return nil, fail(err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return nil, fail(err)
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return nil, fail(err)
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return nil, fail(err)
	}
	if remoteDir = strings.TrimSpace(remoteDir); remoteDir != "" {
		err = session.Start("cd -- " + posixShellQuote(remoteDir) + " 2>/dev/null; exec \"${SHELL:-/bin/sh}\" -l")
	} else {
		err = session.Shell()
	}
	if err != nil {
		return nil, fail(err)
	}
	output := newShellOutput()
	sh := &RemoteShell{session: session, stdin: stdin, output: output, done: make(chan struct{})}
	var copies sync.WaitGroup
	copies.Add(2)
	go func() { defer copies.Done(); _, _ = io.Copy(output, stdout) }()
	go func() { defer copies.Done(); _, _ = io.Copy(output, stderr) }()
	go func() {
		err := session.Wait()
		copies.Wait()
		if err != nil {
			var exit *ssh.ExitError
			if errors.As(err, &exit) {
				sh.mu.Lock()
				sh.exitStatus = exit.ExitStatus()
				sh.exitValid = true
				sh.exitErr = err
				sh.mu.Unlock()
			} else if !errors.Is(err, io.EOF) {
				sh.mu.Lock()
				sh.exitErr = err
				sh.mu.Unlock()
			}
		} else {
			sh.mu.Lock()
			sh.exitStatus = 0
			sh.exitValid = true
			sh.mu.Unlock()
		}
		output.Close()
		close(sh.done)
	}()
	if ctx != nil {
		stop := context.AfterFunc(ctx, func() { _ = sh.Close() })
		go func() {
			<-sh.done
			stop()
		}()
	}
	return sh, nil
}

// ClientShell owns both one SSH client and its shell session.
type ClientShell struct {
	*RemoteShell
	client *ssh.Client
}

// OpenClientShell dials client and opens its shell as one owned Conn.
func OpenClientShell(ctx context.Context, cfg TunnelConfig, opts DialOptions, remoteDir string, cols, rows int) (*ClientShell, error) {
	client, err := DialClient(ctx, cfg, opts)
	if err != nil {
		return nil, err
	}
	shell, err := OpenShell(ctx, client, remoteDir, cols, rows)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return &ClientShell{RemoteShell: shell, client: client}, nil
}

// Close ends the shell session and its SSH client.
func (s *ClientShell) Close() error {
	if s == nil {
		return nil
	}
	err := s.RemoteShell.Close()
	if s.client != nil {
		if clientErr := s.client.Close(); err == nil {
			err = clientErr
		}
	}
	return err
}

// Read reads the shell's merged output stream.
func (s *RemoteShell) Read(p []byte) (int, error) {
	if s == nil || s.output == nil {
		return 0, io.EOF
	}
	return s.output.Read(p)
}

// Write writes terminal input to the shell.
func (s *RemoteShell) Write(p []byte) (int, error) {
	if s == nil || s.stdin == nil {
		return 0, io.ErrClosedPipe
	}
	return s.stdin.Write(p)
}

// Resize forwards a terminal size change as an SSH window-change request.
func (s *RemoteShell) Resize(cols, rows int) error {
	if s == nil || s.session == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	return s.session.WindowChange(rows, cols)
}

// Close ends the session. It does not close the shared SSH client.
func (s *RemoteShell) Close() error {
	if s == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		err = s.session.Close()
		_ = s.stdin.Close()
	})
	return err
}

// ExitStatus reports the remote shell status after the session has ended.
func (s *RemoteShell) ExitStatus() (int, bool) {
	if s == nil {
		return 0, false
	}
	select {
	case <-s.done:
	default:
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitStatus, s.exitValid
}

// ExitError reports a non-exit session error after the session has ended.
func (s *RemoteShell) ExitError() error {
	if s == nil {
		return nil
	}
	select {
	case <-s.done:
	default:
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitErr
}
