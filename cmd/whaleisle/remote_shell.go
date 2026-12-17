package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/dsh"
	"whaleisle/internal/paths"
	remotestore "whaleisle/internal/store/remote"
	termui "whaleisle/internal/ui/terminal"
)

// remoteShellTarget describes the one remote shell offered by a mirror
// workspace. Resolution and authentication stay inside Open, which the
// terminal panel runs off the UI thread.
func remoteShellTarget(client *dsh.Client, workspaceRoot string) *termui.RemoteShellTarget {
	if client == nil || strings.TrimSpace(workspaceRoot) == "" {
		return nil
	}
	root := filepath.Clean(workspaceRoot)
	return &termui.RemoteShellTarget{
		MachineName: mirrorMachineDisplayName(root),
		Open: func(ctx context.Context, cols, rows int) (io.ReadWriteCloser, error) {
			return openWorkspaceRemoteShell(ctx, client, root, cols, rows)
		},
	}
}

func mirrorMachineDisplayName(workspaceRoot string) string {
	root := filepath.Join(paths.DshHome(), "remote-workspaces")
	binding, err := resolveMirrorBinding(workspaceRoot, root)
	if err != nil {
		return filepath.Base(workspaceRoot)
	}
	conn, err := sshremote.LoadMirrorMachineConnection(root, binding)
	if err != nil || strings.TrimSpace(conn.Name) == "" {
		return binding.Host
	}
	return conn.Name
}

func resolveMirrorBinding(workspaceRoot, remoteWorkspacesRoot string) (sshremote.MirrorBinding, error) {
	// The terminal target must not depend on a network answer before it can be
	// labeled. Walk upward to the mirror directory and read its durable binding.
	current := filepath.Clean(workspaceRoot)
	root := filepath.Clean(remoteWorkspacesRoot)
	for {
		rel, err := filepath.Rel(root, current)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return sshremote.MirrorBinding{}, fmt.Errorf("workspace is outside the SSH mirror registry")
		}
		binding, err := sshremote.LoadMirrorBinding(current)
		if err == nil {
			return binding, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return sshremote.MirrorBinding{}, err
		}
		current = parent
	}
}

func openWorkspaceRemoteShell(ctx context.Context, client *dsh.Client, workspaceRoot string, cols, rows int) (io.ReadWriteCloser, error) {
	resolution, err := remotestore.ResolveMirror(ctx, client, workspaceRoot)
	if err != nil {
		return nil, err
	}
	if resolution.Mode != "remote" || resolution.Fallback || strings.TrimSpace(resolution.RemotePath) == "" || strings.TrimSpace(resolution.MirrorDir) == "" {
		return nil, errors.New("workspace is not bound to an SSH mirror")
	}
	remoteCwd, err := mirrorRemoteCwd(resolution.RemotePath, resolution.MirrorDir, workspaceRoot)
	if err != nil {
		return nil, err
	}
	remoteRoot := filepath.Join(paths.DshHome(), "remote-workspaces")
	binding, err := sshremote.LoadMirrorBinding(resolution.MirrorDir)
	if err != nil {
		return nil, err
	}
	machine, err := sshremote.LoadMirrorMachineConnection(remoteRoot, binding)
	if err != nil {
		return nil, err
	}
	cfg := machine.Config
	mode := sshremote.NormalizeHostKeyMode(cfg.HostKeyMode)
	shell, err := sshremote.OpenClientShell(ctx, cfg, sshremote.DialOptions{
		KnownHostsFile:  sshremote.KnownHostsPath(paths.UserDataDir()),
		TrustOnFirstUse: mode == sshremote.HostKeyAcceptNew,
		HostKeyMode:     mode,
	}, remoteCwd, cols, rows)
	if err != nil {
		return nil, scrubSSHError(err, cfg)
	}
	return shell, nil
}

func mirrorRemoteCwd(remotePath, mirrorDir, workspaceRoot string) (string, error) {
	rel, err := filepath.Rel(filepath.Clean(mirrorDir), filepath.Clean(workspaceRoot))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("workspace is outside its SSH mirror")
	}
	remotePath = strings.TrimSpace(remotePath)
	if rel == "." {
		return remotePath, nil
	}
	rel = filepath.ToSlash(rel)
	if strings.HasSuffix(remotePath, "/") {
		return remotePath + rel, nil
	}
	return path.Join(remotePath, rel), nil
}

func scrubSSHError(err error, cfg sshremote.TunnelConfig) error {
	if err == nil {
		return nil
	}
	message := err.Error() // detail-ok: non-UI plumbing rebuilding the error with secrets scrubbed
	for _, secret := range []string{cfg.Password, cfg.Passphrase} {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "***")
		}
	}
	return errors.New(message)
}
