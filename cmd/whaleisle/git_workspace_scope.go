package main

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

// gitWorkspaceBlock allows local Git only for a workspace with a positively
// verified source. A mirror is never an alternative repository for remote Git.
func (s *mainState) gitWorkspaceBlock(root string, sessions *session.Store, remoteEnabled, observe bool) string {
	switch s.workspaceSource(root, sessions, remoteEnabled, observe) {
	case remotestore.WorkspaceSourceNoSelection, remotestore.WorkspaceSourceLocal:
		return ""
	case remotestore.WorkspaceSourceSSHMirror, remotestore.WorkspaceSourceSSHForward:
		return i18n.Pick("此远程工作区不支持 Git 状态或差异。不会改用本机仓库。", "Git status and diffs are unavailable for this remote workspace. Local Git was not used.")
	default:
		return i18n.Pick("无法确认这个工作区是本机工作区。不会运行本机 Git。", "Git needs a verified local workspace. Local Git was not run.")
	}
}

// workspaceSource shares exact workspace/Host ownership with the Git admission
// path. Consumers that only display the status pass observe=false: that path
// cannot make a new request, ask for credentials, or start a connection.
func (s *mainState) workspaceSource(root string, sessions *session.Store, remoteEnabled, observe bool) remotestore.WorkspaceSource {
	clear := func() {
		if observe {
			s.gitScope.Clear()
		}
	}
	if root == "" {
		clear()
		return remotestore.WorkspaceSourceNoSelection
	}
	if !filepath.IsAbs(root) {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	home := paths.DshHome()
	if remotestore.IsGitMirrorPath(root, home) {
		clear()
		return remotestore.WorkspaceSourceSSHMirror
	}
	s.mu.Lock()
	st, sup, tunnel := s.bootStatus, s.sup, s.sshTunnel
	current, epoch := !s.quitting && s.sessions == sessions, s.remoteWorkspaceLease.Load()
	s.mu.Unlock()
	if !current || st.State != harness.Ready {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	origin, err := url.Parse(st.Endpoint.Origin)
	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.User != nil ||
		!strings.EqualFold(origin.Hostname(), "localhost") && !net.ParseIP(origin.Hostname()).IsLoopback() {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	if tunnel != nil {
		cfg, mode, _ := tunnel.Snapshot()
		forward, err := sshremote.ParseForwardSpec(cfg.LocalForward)
		if err == nil && forward.Direction == sshremote.ForwardLocal && origin.Port() == fmt.Sprint(forward.ListenPort) &&
			(mode == sshremote.TunnelConnected || mode == sshremote.TunnelConnecting) {
			clear()
			return remotestore.WorkspaceSourceSSHForward
		}
	}
	if sup == nil {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	live := sup.Status()
	if live.State != harness.Ready || live.Generation <= 0 || live.Generation != st.Generation || live.Endpoint != st.Endpoint {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	s.dshMu.Lock()
	client := s.dshClient
	s.dshMu.Unlock()
	if client == nil || st.Endpoint.Cookie == "" || client.Endpoint.Origin != st.Endpoint.Origin || client.Endpoint.Cookie != st.Endpoint.Cookie {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	if sessions == nil {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	selection, match := sessions.SelectionSummaryForClient(client)
	if !match {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	if selection.SelectedID != "" {
		if !sameGitRoot(selection.SelectedCwd, root) {
			clear()
			return remotestore.WorkspaceSourceUnverified
		}
	} else if selection.GitWorkspaceID == "" || !sameGitRoot(selection.GitWorkspaceCwd, root) {
		clear()
		return remotestore.WorkspaceSourceUnverified
	}
	owner := remotestore.GitScopeOwner{
		Client: client, Session: selection.SelectedID, Root: root, Home: home,
		WorkspaceID: selection.GitWorkspaceID, ProbeSession: remoteEnabled && selection.SelectedID != "",
		Epoch: epoch, Selection: selection.ComposerSessionGeneration,
	}
	if observe {
		s.gitScope.Observe(s.lifecycleContext(), owner, func() { s.gitController().InvalidateWorkspaceScope() })
	}
	switch s.gitScope.Check(owner) {
	case remotestore.GitScopeLocal:
		return remotestore.WorkspaceSourceLocal
	case remotestore.GitScopeRemote:
		return remotestore.WorkspaceSourceSSHMirror
	default:
		return remotestore.WorkspaceSourceUnverified
	}
}

func sameGitRoot(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	return a != "" && b != "" && err == nil && rel == "."
}

func (s *mainState) captureLocalGitWorkspace(root string, owner *session.Store) func() bool {
	s.dshMu.Lock()
	client := s.dshClient
	s.dshMu.Unlock()
	if owner == nil || client == nil {
		return func() bool { return false }
	}
	selected, matches := owner.SelectionSummaryForClient(client)
	epoch := s.remoteWorkspaceLease.Load()
	return func() bool {
		s.mu.Lock()
		current := s.sessions == owner
		s.mu.Unlock()
		s.dshMu.Lock()
		sameClient := s.dshClient == client
		s.dshMu.Unlock()
		if !matches || !current || !sameClient || s.remoteWorkspaceLease.Load() != epoch {
			return false
		}
		latest, matches := owner.SelectionSummaryForClient(client)
		if !matches || latest.SelectedID != selected.SelectedID || latest.ComposerSessionGeneration != selected.ComposerSessionGeneration ||
			latest.GitWorkspaceID != selected.GitWorkspaceID {
			return false
		}
		return s.localGitWorkspaceAllowed(root)
	}
}

func (s *mainState) localGitWorkspaceAllowed(root string) bool {
	s.mu.Lock()
	sessions, cfg := s.sessions, s.cfgStore
	s.mu.Unlock()
	remoteEnabled := s.effectiveConfigFor(cfg).RemoteWorkspaceEnabled
	if root == "" {
		return false
	}
	if sessions != nil {
		if cwd := sessions.SelectionSummary().SelectedCwd; cwd != "" && !sameGitRoot(cwd, root) {
			return false
		}
	}
	return s.gitWorkspaceBlock(root, sessions, remoteEnabled, false) == ""
}
