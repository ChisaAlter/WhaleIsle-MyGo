package sshremote

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"whaleisle/internal/paths"
)

// DialOptions carries the connection-policy settings shared by tunnels and
// direct remote sessions.
type DialOptions struct {
	KnownHostsFile   string
	TrustOnFirstUse  bool
	HostKeyMode      HostKeyMode
	HandshakeTimeout time.Duration
}

// DialClient authenticates one SSH client using cfg and the tunnel's host-key
// policy. It owns no forwarding or lifecycle state; the caller owns the client.
func DialClient(ctx context.Context, cfg TunnelConfig, opts DialOptions) (*ssh.Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.Host) == "" {
		return nil, fmt.Errorf("host required")
	}
	if strings.TrimSpace(cfg.User) == "" {
		return nil, fmt.Errorf("user required")
	}
	handshakeTimeout := opts.HandshakeTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = defaultTunnelHandshakeTimeout
	}
	var auth []ssh.AuthMethod
	var agentConn net.Conn
	if strings.TrimSpace(cfg.IdentityFile) != "" {
		key, err := os.ReadFile(cfg.IdentityFile)
		if err != nil {
			return nil, err
		}
		var signer ssh.Signer
		if strings.TrimSpace(cfg.Passphrase) != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(cfg.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(key)
		}
		if err != nil {
			return nil, fmt.Errorf("parse key: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		auth = append(auth, ssh.Password(cfg.Password))
		if cfg.KeyboardInteractive {
			password := cfg.Password
			auth = append(auth, ssh.KeyboardInteractive(func(_ string, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					answers[i] = password
				}
				return answers, nil
			}))
		}
	}
	if cfg.UseAgent {
		var err error
		agentDialTimeout := 2 * time.Second
		if handshakeTimeout < agentDialTimeout {
			agentDialTimeout = handshakeTimeout
		}
		agentConn, err = dialSSHAgent(ctx, agentDialTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("ssh agent: %w", err)
		}
		defer agentConn.Close()
		auth = append(auth, ssh.PublicKeysCallback(agent.NewClient(agentConn).Signers))
	}
	if len(auth) == 0 {
		return nil, fmt.Errorf("identityFile, password or SSH agent required")
	}
	port := cfg.Port
	if port <= 0 {
		port = 22
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	kh := opts.KnownHostsFile
	if strings.TrimSpace(kh) == "" {
		kh = KnownHostsPath(paths.UserDataDir())
	}
	mode := opts.HostKeyMode
	if strings.TrimSpace(cfg.HostKeyMode) != "" {
		mode = NormalizeHostKeyMode(cfg.HostKeyMode)
	}
	if mode == "" {
		mode = HostKeyAcceptNew
		if !opts.TrustOnFirstUse {
			mode = HostKeyVerify
		}
	}
	hostKeyCB, err := NewHostKeyCallback(HostKeyOptions{Path: kh, TrustOnFirstUse: opts.TrustOnFirstUse, Mode: mode})
	if err != nil {
		return nil, err
	}
	sshCfg := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            auth,
		HostKeyCallback: hostKeyCB,
		Timeout:         handshakeTimeout,
	}
	dialer := net.Dialer{Timeout: handshakeTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, err
	}
	deadline := time.Now().Add(handshakeTimeout)
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if agentConn != nil {
		if err := agentConn.SetDeadline(deadline); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("ssh agent deadline: %w", err)
		}
	}
	stopHandshakeCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		if agentConn != nil {
			_ = agentConn.Close()
		}
	})
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, sshCfg)
	stopHandshakeCancel()
	if agentConn != nil {
		_ = agentConn.Close()
	}
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}
