//go:build windows

package appuninstall

import (
	"os"
	"os/exec"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func DetectCurrent() (Plan, error) {
	current, err := os.Executable()
	if err != nil {
		return Plan{}, err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, RegistryKey, registry.QUERY_VALUE)
	if err != nil {
		return Plan{}, ErrNotNative
	}
	defer key.Close()
	read := func(name string) string {
		value, typ, err := key.GetStringValue(name)
		if err != nil || typ != registry.SZ {
			return ""
		}
		return value
	}
	p, err := Resolve(current, Record{read("DisplayName"), read("NativeRuntime"), read("InstallLocation"), read("UninstallString")})
	if err != nil {
		return Plan{}, err
	}
	return p, p.Validate()
}

// PrepareStart re-reads registration and verifies the uninstaller plan without
// launching any external process.
func PrepareStart(p Plan) error {
	fresh, err := DetectCurrent()
	if err != nil {
		return err
	}
	if fresh != p {
		return ErrNotNative
	}
	return p.Validate()
}

func Start(p Plan) error {
	// Re-read registration and identity after the confirmation/task-drain delay.
	if err := PrepareStart(p); err != nil {
		return err
	}
	return p.Launch(func(path string) error {
		cmd := exec.Command(path)
		cmd.Dir = os.TempDir()
		cmd.SysProcAttr = &windows.SysProcAttr{
			CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	})
}
