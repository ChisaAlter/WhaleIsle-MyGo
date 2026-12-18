//go:build !windows

package sshremote

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// readDshMachineSecret mirrors dsh-remote's OS keychain lookup. It only reads;
// failure leaves the corresponding authentication method unavailable.
func readDshMachineSecret(key, _ string) string {
	account := secretAccountName(key)
	if account == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "security", "find-generic-password", "-s", "dsh-remote", "-a", account, "-w")
	case "linux":
		cmd = exec.CommandContext(ctx, "secret-tool", "lookup", "service", "dsh-remote", "account", account)
	default:
		return ""
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(out), "\n")
}
