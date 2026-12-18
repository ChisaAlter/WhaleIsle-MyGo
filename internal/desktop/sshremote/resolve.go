package sshremote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Mirror resolution and captain-mirror lifecycle, ported from dsh-remote's
// binding.js/paths.js: a session's remote target is derived from its own
// workspace mirror (.dsh-remote-meta.json), never shared mutable state, so
// concurrent sessions on different hosts stay independent.

// MirrorResolution is a local path's containing mirror plus its durable
// machine binding.
type MirrorResolution struct {
	MirrorDir string
	Binding   MirrorBinding
}

// ResolveMirrorBinding walks upward from localPath inside the mirror registry
// root until a directory carrying .dsh-remote-meta.json is found, mirroring
// resolveMirror in binding.js (the deepest containing mirror wins; missing or
// malformed metadata is an error, never a guess).
func ResolveMirrorBinding(localPath, remoteWorkspacesRoot string) (MirrorResolution, error) {
	current := filepath.Clean(strings.TrimSpace(localPath))
	root := filepath.Clean(strings.TrimSpace(remoteWorkspacesRoot))
	for {
		rel, err := filepath.Rel(root, current)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return MirrorResolution{}, fmt.Errorf("path %q is outside the SSH mirror registry", localPath)
		}
		if _, err := os.Stat(filepath.Join(current, ".dsh-remote-meta.json")); err == nil {
			binding, err := LoadMirrorBinding(current)
			if err != nil {
				return MirrorResolution{}, err
			}
			return MirrorResolution{MirrorDir: current, Binding: binding}, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return MirrorResolution{}, fmt.Errorf("path %q is not inside an SSH mirror", localPath)
		}
		current = parent
	}
}

// MirrorTag is dsh-remote's per-host mirror directory tag
// (<host>-<user>-<port>, mirrorRootFor in index.js).
func MirrorTag(host, username string, port int) string {
	if port <= 0 {
		port = 22
	}
	tag := strings.Join([]string{host, username, fmt.Sprint(port)}, "-")
	return sanitizeSegment(tag)
}

func sanitizeSegment(s string) string {
	var out strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	return out.String()
}

// WriteCaptainMirror creates one captain-owned mirror dir for a remote
// worktree with the exact meta format dsh-remote's ensureMirror writes, so
// the bundled plugin binds sessions cwd'd into it to the right machine and
// workspace. The dir is <root>/<tag>/captain-<name>; the captain- prefix is
// what distinguishes app-owned mirrors from user-picked ones.
func WriteCaptainMirror(remoteWorkspacesRoot, name string, binding MirrorBinding, remotePath string) (string, error) {
	if strings.TrimSpace(binding.Host) == "" || strings.TrimSpace(remotePath) == "" {
		return "", fmt.Errorf("mirror binding host and remote path are required")
	}
	port := binding.Port
	if port <= 0 {
		port = 22
	}
	dir := filepath.Join(remoteWorkspacesRoot, MirrorTag(binding.Host, binding.Username, port), "captain-"+sanitizeSegment(name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	meta, err := json.MarshalIndent(map[string]any{
		"host":       binding.Host,
		"port":       port,
		"username":   binding.Username,
		"remotePath": remotePath,
		"createdAt":  time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, ".dsh-remote-meta.json"), meta, 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

// RemoveCaptainMirror deletes one captain-owned mirror dir. Anything outside
// the registry root or without the captain- prefix is a user mirror and is
// never touched.
func RemoveCaptainMirror(remoteWorkspacesRoot, mirrorDir string) error {
	clean := filepath.Clean(strings.TrimSpace(mirrorDir))
	root := filepath.Clean(strings.TrimSpace(remoteWorkspacesRoot))
	parent := filepath.Dir(clean)
	if filepath.Dir(parent) != root {
		return fmt.Errorf("mirror %q is not a captain mirror inside the registry", mirrorDir)
	}
	if !strings.HasPrefix(filepath.Base(clean), "captain-") {
		return fmt.Errorf("mirror %q is user-created; refusing to remove it", mirrorDir)
	}
	return os.RemoveAll(clean)
}

// JoinRemotePath joins a remote dir and a relative segment honoring the
// dir's own separator style (paths.js joinRemotePath).
func JoinRemotePath(dir, name string) string {
	d := strings.TrimRight(dir, "/\\")
	if d == "" {
		return name
	}
	sep := "/"
	if strings.Contains(d, "\\") {
		sep = "\\"
	}
	return d + sep + name
}
