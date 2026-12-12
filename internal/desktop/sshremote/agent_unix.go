//go:build !windows

package sshremote

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

func dialSSHAgent(ctx context.Context, timeout time.Duration) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sock := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	if sock == "" {
		return nil, fmt.Errorf("SSH_AUTH_SOCK is not set")
	}
	dialer := net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, "unix", sock)
}
