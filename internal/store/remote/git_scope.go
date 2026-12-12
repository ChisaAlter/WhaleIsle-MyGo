package remote

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"whaleisle/internal/dsh"
)

type GitScope uint8

const (
	GitScopeUnknown GitScope = iota
	GitScopeLocal
	GitScopeRemote
	GitScopeUnavailable
)

// GitScopeOwner is copied from the current selected session on the trusted
// connection. The resolver never accepts a remote slug, path, or command.
type GitScopeOwner struct {
	Client        *dsh.Client
	Session, Root string
	Home          string
	WorkspaceID   string
	ProbeSession  bool
	Epoch         uint64
	Selection     uint64
}

// GitScopeResolver is independent of the file explorer: checking scope never
// connects to a machine, lists remote files, or calls a Git endpoint.
type GitScopeResolver struct {
	mu     sync.Mutex
	active *gitScopeRead
}

type gitScopeRead struct {
	owner  GitScopeOwner
	cancel context.CancelFunc
	scope  GitScope
}

func (r *GitScopeResolver) Check(owner GitScopeOwner) GitScope {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.active; a != nil && a.owner == owner {
		return a.scope
	}
	return GitScopeUnknown
}

func (r *GitScopeResolver) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.active; a != nil {
		a.cancel()
		r.active = nil
	}
}

func (r *GitScopeResolver) Observe(ctx context.Context, owner GitScopeOwner, notify func()) {
	r.mu.Lock()
	if a := r.active; a != nil {
		if a.owner == owner {
			r.mu.Unlock()
			return
		}
		a.cancel()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	a := &gitScopeRead{owner: owner, cancel: cancel}
	r.active = a
	r.mu.Unlock()
	go func() {
		defer cancel()
		scope := readGitScope(ctx, owner)
		r.mu.Lock()
		current := r.active == a
		if current {
			a.scope = scope
		}
		r.mu.Unlock()
		if current && notify != nil {
			notify()
		}
	}()
}

func readGitScope(ctx context.Context, owner GitScopeOwner) GitScope {
	if ctx.Err() != nil || owner.Client == nil || !filepath.IsAbs(owner.Root) || !filepath.IsAbs(owner.Home) {
		return GitScopeUnavailable
	}
	origin, err := url.Parse(owner.Client.Endpoint.Origin)
	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.User != nil ||
		(origin.Hostname() != "localhost" && !net.ParseIP(origin.Hostname()).IsLoopback()) || owner.Client.Endpoint.Cookie == "" {
		return GitScopeUnavailable
	}
	localPath := gitScopePath(owner.Root, owner.Home)
	if localPath != GitScopeLocal {
		return localPath
	}
	if !owner.ProbeSession {
		if owner.Session != "" || owner.WorkspaceID != "" {
			return GitScopeLocal
		}
		return GitScopeUnavailable
	}
	if strings.TrimSpace(owner.Session) != owner.Session || owner.Session == "" || strings.Contains(owner.Session, "%") {
		return GitScopeUnavailable
	}
	copyClient := *owner.Client
	source := copyClient.HTTP
	if source == nil {
		source = http.DefaultClient
	}
	transport := *source
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	copyClient.HTTP = &transport
	var got struct {
		Mode, Local, RemotePath, MirrorDir, ResolvedVia string
		Fallback                                        *bool
	}
	if err := request(ctx, &copyClient, http.MethodGet, "resolve-mirror?sessionId="+url.QueryEscape(owner.Session), nil, &got); err != nil || ctx.Err() != nil {
		return GitScopeUnavailable
	}
	// The stage returns mode=local even when it found no session. Match
	// both the reported resolution source and the expected local CWD.
	if got.Fallback == nil || !filepath.IsAbs(got.Local) || filepath.Clean(owner.Root) != filepath.Clean(got.Local) ||
		got.ResolvedVia != "session" && got.ResolvedVia != "session-log" {
		return GitScopeUnavailable
	}
	switch {
	case got.Mode == "remote" && !*got.Fallback && got.RemotePath != "" && filepath.IsAbs(got.MirrorDir):
		return GitScopeRemote
	case got.Mode == "local" && *got.Fallback && got.RemotePath == "" && got.MirrorDir == "":
		return GitScopeLocal
	default:
		return GitScopeUnavailable
	}
}

// gitScopePath runs on the scope worker, not during native layout. A linked
// spelling of a known mirror must not accidentally become a local repository.
func gitScopePath(root, home string) GitScope {
	if IsGitMirrorPath(root, home) {
		return GitScopeRemote
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return GitScopeUnavailable
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return GitScopeUnavailable
	}
	base := filepath.Join(home, "remote-workspaces")
	if pathContains(base, resolved) {
		return GitScopeRemote
	}
	if mirror, err := filepath.EvalSymlinks(base); err == nil {
		if pathContains(mirror, resolved) {
			return GitScopeRemote
		}
	} else if !os.IsNotExist(err) {
		return GitScopeUnavailable
	}
	return GitScopeLocal
}

func pathContains(base, root string) bool {
	rel, err := filepath.Rel(base, root)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// IsGitMirrorPath blocks the bundled mirror namespace even when its overlay
// is disabled and can no longer answer a session lookup.
func IsGitMirrorPath(root, home string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(home) {
		return false
	}
	return pathContains(filepath.Join(home, "remote-workspaces"), root)
}
