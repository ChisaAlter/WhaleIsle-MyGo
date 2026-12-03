//go:build windows

package update

import (
	"os"
	"os/exec"

	"golang.org/x/sys/windows"
)

func configureInstallerCmd(cmd *exec.Cmd, newProcessGroup bool) {
	cmd.Dir = os.TempDir()
	if newProcessGroup {
		cmd.SysProcAttr = &windows.SysProcAttr{
			CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
		}
	}
}

func startInstallerCommand(path string) error {
	cmd := exec.Command(path)
	configureInstallerCmd(cmd, true)
	return cmd.Start()
}
