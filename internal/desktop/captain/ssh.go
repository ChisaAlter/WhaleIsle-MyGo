package captain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"whaleisle/internal/desktop/sshremote"
)

// SSH execution layer for the ssh carrier. Every remote command is built by
// POSIX single-quoting each argument (paths.js shq) — no shell string is ever
// built from unquoted input. Exec errors are transport-class only; a non-zero
// exit status is data for the caller, never an error.

// shq single-quotes one shell argument verbatim (dsh-remote paths.js shq).
func shq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellJoin renders argv as one shell command with every word quoted.
func shellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = shq(a)
	}
	return strings.Join(out, " ")
}

// shellInDir prefixes the command with a quoted cd so the remote cwd cannot
// inject shell syntax either.
func shellInDir(cwd string, argv []string) string {
	return "cd " + shq(cwd) + " && " + shellJoin(argv)
}

// SSHExecutor runs remote shell commands over one SSH connection.
type SSHExecutor interface {
	// Exec runs one shell command line remotely. err is non-nil only for
	// transport-class failures (dial, channel setup, io) — never for a
	// non-zero remote exit status, which is reported as exitCode.
	Exec(ctx context.Context, command string) (stdout, stderr string, exitCode int, err error)
	Close() error
}

// sshTransportError marks transport-class failures so the parking logic can
// tell an unreachable machine from a failing remote command.
type sshTransportError struct{ err error }

// Error forwards the wrapped transport failure's text.
func (e *sshTransportError) Error() string { return e.err.Error() } // detail-ok: the error type's own text wrapping, never stored into view state
func (e *sshTransportError) Unwrap() error { return e.err }

// IsTransportError reports whether err means the machine could not be
// reached or the connection dropped — Wisle execution-parking.js's offline
// signal class. Remote command failures (non-zero exits, missing files) are
// never transport errors.
func IsTransportError(err error) bool {
	var transport *sshTransportError
	return errors.As(err, &transport)
}

func asTransport(err error) error {
	if err == nil {
		return nil
	}
	return &sshTransportError{err: err}
}

const sshOutputCap = 64 * 1024

// sshClientExecutor executes over one dialed client, serializing sessions.
type sshClientExecutor struct {
	mu     sync.Mutex
	client *ssh.Client
}

// DialSSHExecutor opens one SSH connection for a batch of remote operations.
func DialSSHExecutor(ctx context.Context, cfg sshremote.TunnelConfig, opts sshremote.DialOptions) (SSHExecutor, error) {
	client, err := sshremote.DialClient(ctx, cfg, opts)
	if err != nil {
		return nil, asTransport(err)
	}
	return &sshClientExecutor{client: client}, nil
}

func (x *sshClientExecutor) Close() error { return x.client.Close() }

func (x *sshClientExecutor) Exec(ctx context.Context, command string) (string, string, int, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	session, err := x.client.NewSession()
	if err != nil {
		return "", "", -1, asTransport(err)
	}
	defer session.Close()
	var outBuf, errBuf cappedBuffer
	outBuf.cap = sshOutputCap
	errBuf.cap = sshOutputCap
	session.Stdout = &outBuf
	session.Stderr = &errBuf
	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case <-ctx.Done():
		_ = session.Close()
		return "", "", -1, asTransport(ctx.Err())
	case runErr := <-done:
		if runErr == nil {
			return outBuf.String(), errBuf.String(), 0, nil
		}
		var exitErr *ssh.ExitError
		if errors.As(runErr, &exitErr) {
			return outBuf.String(), errBuf.String(), exitErr.ExitStatus(), nil
		}
		if errors.Is(runErr, io.EOF) {
			return outBuf.String(), errBuf.String(), -1, asTransport(runErr)
		}
		var missing *ssh.ExitMissingError
		if errors.As(runErr, &missing) {
			return outBuf.String(), errBuf.String(), -1, asTransport(runErr)
		}
		return outBuf.String(), errBuf.String(), -1, asTransport(runErr)
	}
}

// cappedBuffer mirrors the verify output cap: bounded capture, never growing
// memory with a chatty remote command.
type cappedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
	cap int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.cap - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// SSHMachine is the journaled remote target resolved at submit time.
type SSHMachine struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Name       string `json:"name,omitempty"`
	RemoteRepo string `json:"remoteRepo"`
}

// sshDialFacts carries everything the runner needs to reach the machine:
// the registry connection plus the host-key policy shared with the tunnel.
type sshDialer interface {
	executor(ctx context.Context, machine SSHMachine) (SSHExecutor, error)
}

// machineConnector resolves one journaled machine against the registry and
// dials it. Production wiring uses LoadMirrorMachineConnection; tests inject
// their own.
type machineConnector struct {
	remoteRoot     string
	knownHostsFile string
}

func (c machineConnector) executor(ctx context.Context, machine SSHMachine) (SSHExecutor, error) {
	conn, err := sshremote.LoadMirrorMachineConnection(c.remoteRoot, sshremote.MirrorBinding{
		Host: machine.Host, Port: machine.Port, Username: machine.Username,
	})
	if err != nil {
		return nil, fmt.Errorf("resolve SSH machine: %w", err)
	}
	mode := sshremote.NormalizeHostKeyMode(conn.Config.HostKeyMode)
	return DialSSHExecutor(ctx, conn.Config, sshremote.DialOptions{
		KnownHostsFile:  c.knownHostsFile,
		TrustOnFirstUse: mode == sshremote.HostKeyAcceptNew,
		HostKeyMode:     mode,
	})
}

// sshExecTimeout bounds one remote operation so a hung channel cannot park
// the lifecycle forever; the verify step applies its own longer timeout.
const sshExecTimeout = 30 * time.Second

func sshRun(ctx context.Context, ex SSHExecutor, command string) (string, string, int, error) {
	opCtx, cancel := context.WithTimeout(ctx, sshExecTimeout)
	defer cancel()
	return ex.Exec(opCtx, command)
}
