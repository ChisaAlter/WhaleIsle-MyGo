package captain

import (
	"fmt"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/paths"
)

// Submit-time ssh carrier resolution. The binding facts are journaled into
// the execution once here; the runner and owner actions read the journal and
// never re-resolve mutable mirror state (dsh-remote binding.js's rule that
// the mirror is the durable record).

// ResolveSSHBinding resolves a local cwd inside an SSH mirror to its machine
// and the remote path of that exact directory. It is a variable so tests can
// bind mirrors without a machine registry; production uses the dsh-remote
// registry under the DSH home.
var ResolveSSHBinding = resolveSSHBindingDefault

func resolveSSHBindingDefault(cwd string) (*SSHMachine, error) {
	root := filepath.Join(paths.DshHome(), "remote-workspaces")
	return ResolveSSHBindingIn(cwd, root)
}

// ResolveSSHBindingIn resolves cwd against one explicit registry root.
func ResolveSSHBindingIn(cwd, remoteWorkspacesRoot string) (*SSHMachine, error) {
	resolution, err := sshremote.ResolveMirrorBinding(cwd, remoteWorkspacesRoot)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(resolution.MirrorDir, filepath.Clean(cwd))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("cwd %q is outside its SSH mirror", cwd)
	}
	remote := resolution.Binding.RemotePath
	if rel != "." {
		for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
			remote = sshremote.JoinRemotePath(remote, seg)
		}
	}
	return &SSHMachine{
		Host:       resolution.Binding.Host,
		Port:       resolution.Binding.Port,
		Username:   resolution.Binding.Username,
		RemoteRepo: remote,
	}, nil
}

// validateSSHSpec enforces the ssh carrier's submit rules: never same-folder
// (this phase always isolates), and cwd must resolve inside an SSH mirror.
func validateSSHSpec(spec *Spec) (*SSHMachine, error) {
	if spec.Into == IntoSameFolder {
		return nil, fail(ErrCodeInvalidArgument, "ssh executions always isolate; same-folder is not supported")
	}
	machine, err := ResolveSSHBinding(spec.Cwd)
	if err != nil {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("ssh cwd %q does not resolve inside an SSH mirror: %v", spec.Cwd, err)) // detail-ok: coded domain error message detail, not view state
	}
	if strings.TrimSpace(machine.RemoteRepo) == "" {
		return nil, fail(ErrCodeInvalidArgument, "ssh mirror binding has no remote path")
	}
	return machine, nil
}
