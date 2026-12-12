package remote

// WorkspaceSource describes the current workspace's origin, not a grant to
// read or mutate it. In particular SSH paths are not cloud spaces or devices.
type WorkspaceSource uint8

const (
	WorkspaceSourceUnset WorkspaceSource = iota
	WorkspaceSourceNoSelection
	WorkspaceSourceUnverified
	WorkspaceSourceLocal
	WorkspaceSourceSSHMirror
	WorkspaceSourceSSHForward
)
