package captain

import (
	"context"

	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
)

// Worker sessions must never stall on an approval prompt: a background
// worker has nobody to approve it, so the create path narrows the session
// to the composer's 工作区内修改 mode before the first prompt. full-access
// is never picked. Anything missing or failing keeps the Host default —
// the execution continues either way and the outcome is journaled.

// WorkerPermissionPreset is the only preset the worker runner ever picks.
const WorkerPermissionPreset = "workspace-write"

// ApplyWorkerPermissionPreset reads the Host's permission catalog and, when
// it offers workspace-write, executes /permission workspace-write in the
// session. It returns the effective preset ("workspace-write" or "default")
// plus the reason narrowing was impossible. For ssh-carrier workers the
// local sandbox then covers only the mirror dir — the remote machine is
// protected by the rw_* tool boundary, not the local filesystem sandbox.
func ApplyWorkerPermissionPreset(ctx context.Context, client *dsh.Client, sessionID string) (preset, note string) {
	options, err := session.ReadPermissionCatalog(ctx, client)
	if err != nil {
		return "default", "permission catalog unreadable: keeping the Host default"
	}
	offered := false
	for _, opt := range options {
		if opt.Value == WorkerPermissionPreset {
			offered = true
			break
		}
	}
	if !offered {
		return "default", "permission catalog has no workspace-write preset: keeping the Host default"
	}
	if err := session.ExecuteSessionCommand(ctx, client, sessionID, "/permission "+WorkerPermissionPreset); err != nil {
		return "default", "permission command failed: keeping the Host default"
	}
	return WorkerPermissionPreset, ""
}
