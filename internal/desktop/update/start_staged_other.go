//go:build !windows

package update

import (
	"os"
	"os/exec"
)

func configureInstallerCmd(cmd *exec.Cmd, _ bool) {
	cmd.Dir = os.TempDir()
}

func startInstallerCommand(path string) error {
	cmd := exec.Command(path)
	configureInstallerCmd(cmd, false)
	return cmd.Start()
}
