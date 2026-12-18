package remote

import (
	"context"
	"net/http"
	"net/url"

	"whaleisle/internal/dsh"
)

// MirrorResolution is dsh-remote's binding for one local path inside a mirror.
type MirrorResolution struct {
	Local       string `json:"local"`
	RemotePath  string `json:"remotePath"`
	MirrorDir   string `json:"mirrorDir"`
	Mode        string `json:"mode"`
	ResolvedVia string `json:"resolvedVia"`
	Fallback    bool   `json:"fallback"`
}

// ResolveMirror asks the owning Host how local maps into dsh-remote mirrors.
// The local form is used by workspace surfaces because they already know the
// exact workspace root, including workspaces that have no selected session.
func ResolveMirror(ctx context.Context, client *dsh.Client, local string) (MirrorResolution, error) {
	var out MirrorResolution
	err := request(ctx, client, http.MethodGet, "resolve-mirror?local="+url.QueryEscape(local), nil, &out)
	return out, err
}
