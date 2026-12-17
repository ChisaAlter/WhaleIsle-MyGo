package terminalruntime

import (
	"embed"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// shellIntegrationFiles are the app's own shell integration scripts. They
// are rewritten beneath the user-data directory when their content changes;
// user startup files are never edited.
//
//go:embed shellintegration/*
var shellIntegrationFiles embed.FS

const shellIntegrationVersion = "v1"

// ShellIntegrationDir is the versioned app-owned integration directory under
// the user-data root.
func ShellIntegrationDir(userDataRoot string) string {
	return filepath.Join(userDataRoot, "shell-integration", shellIntegrationVersion)
}

// PrepareShellIntegration writes the embedded scripts into dir, replacing
// only files whose content differs.
func PrepareShellIntegration(userDataRoot string) (string, error) {
	dir := ShellIntegrationDir(userDataRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	names := map[string]string{
		"bash-integration.sh":        "bash-integration.sh",
		"bash-rcfile.sh":             "bash-rcfile.sh",
		"bash-login-env.sh":          "bash-login-env.sh",
		"zsh-integration.zsh":        "zsh-integration.zsh",
		"zshenv":                     ".zshenv",
		"powershell-integration.ps1": "powershell-integration.ps1",
	}
	for source, target := range names {
		data, err := fs.ReadFile(shellIntegrationFiles, "shellintegration/"+source)
		if err != nil {
			return "", err
		}
		path := filepath.Join(dir, target)
		if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
			continue
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// IntegratedCommand rewrites a local shell command so the shell emits OSC
// 133 semantic prompt sequences. It returns the replacement argv and the
// environment entries the terminal adds for the process. ok is false for
// shells with native integration (fish), shells without a supported
// mechanism, non-interactive invocations, and non-shell commands. User
// rc/profile files are never edited.
func IntegratedCommand(command []string, userDataRoot string) (argv, env []string, ok bool, err error) {
	program := ""
	args := append([]string(nil), command...)
	if len(args) > 0 {
		program = args[0]
		args = args[1:]
	} else if runtime.GOOS == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe"} {
			if path, lookErr := exec.LookPath(name); lookErr == nil {
				program = path
				break
			}
		}
	} else {
		program = os.Getenv("SHELL")
	}
	defaultLogin := len(command) == 0 && runtime.GOOS != "windows"
	return integratedCommand(program, args, defaultLogin, userDataRoot)
}

func integratedCommand(program string, args []string, defaultLogin bool, userDataRoot string) (argv, env []string, ok bool, err error) {
	kind := integratedShellKind(program)
	if kind == "" || kind == "fish" {
		return nil, nil, false, nil
	}
	switch kind {
	case "bash", "zsh":
		if skipPOSIXShellInjection(args) || windowsSystemRootProgram(program) {
			return nil, nil, false, nil
		}
	case "powershell":
		if skipPowerShellInjection(args) {
			return nil, nil, false, nil
		}
	}
	dir, err := PrepareShellIntegration(userDataRoot)
	if err != nil {
		return nil, nil, false, err
	}
	argv = append(argv, program)
	switch kind {
	case "zsh":
		if defaultLogin {
			argv = append(argv, "-l")
		}
		argv = append(argv, args...)
		orig := os.Getenv("ZDOTDIR")
		env = append(env, "WHALEISLE_ZDOTDIR_ORIG="+orig, "ZDOTDIR="+filepath.ToSlash(dir))
		return argv, env, true, nil
	case "bash":
		login := defaultLogin || hasShellArg(args, "--login") || hasShellArg(args, "-l")
		if login {
			if !hasShellArg(args, "--posix") {
				argv = append(argv, "--posix")
			}
			if defaultLogin && !hasShellArg(args, "--login") && !hasShellArg(args, "-l") {
				argv = append(argv, "--login")
			}
			argv = append(argv, args...)
			env = append(env, "ENV="+filepath.ToSlash(filepath.Join(dir, "bash-login-env.sh")))
			return argv, env, true, nil
		}
		if !hasShellArg(args, "--rcfile") {
			argv = append(argv, "--rcfile", filepath.ToSlash(filepath.Join(dir, "bash-rcfile.sh")))
		}
		argv = append(argv, args...)
		return argv, env, true, nil
	case "powershell":
		argv = append(argv, args...)
		if !hasPowerShellNoExit(args) {
			argv = append(argv, "-NoExit")
		}
		argv = append(argv, "-Command", ". '"+strings.ReplaceAll(filepath.Join(dir, "powershell-integration.ps1"), "'", "''")+"'")
		return argv, env, true, nil
	}
	return nil, nil, false, nil
}

func integratedShellKind(program string) string {
	base := strings.TrimSpace(program)
	base = base[strings.LastIndexAny(base, `/\`)+1:]
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	switch base {
	case "zsh":
		return "zsh"
	case "bash":
		return "bash"
	case "pwsh", "powershell":
		return "powershell"
	case "fish":
		return "fish"
	}
	return ""
}

func hasShellArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func skipPOSIXShellInjection(args []string) bool {
	for _, arg := range args {
		if arg == "-c" || arg == "-s" {
			return true
		}
		if !strings.HasPrefix(arg, "-") {
			return true
		}
	}
	return false
}

func normalizePowerShellArg(arg string) string {
	if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "/") {
		return strings.ToLower(arg[1:])
	}
	return ""
}

func skipPowerShellInjection(args []string) bool {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && !strings.HasPrefix(args[0], "/") {
		return true
	}
	for _, arg := range args {
		name := normalizePowerShellArg(arg)
		switch name {
		case "c", "f", "e", "ec", "cwa":
			return true
		}
		if strings.HasPrefix(name, "comm") || strings.HasPrefix(name, "fil") || strings.HasPrefix(name, "enc") {
			return true
		}
	}
	return false
}

func hasPowerShellNoExit(args []string) bool {
	for _, arg := range args {
		name := normalizePowerShellArg(arg)
		if strings.HasPrefix(name, "noe") && strings.HasPrefix("noexit", name) {
			return true
		}
	}
	return false
}

func windowsSystemRootProgram(program string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	clean := func(path string) string {
		path = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(path), "/", `\`))
		return strings.TrimSuffix(filepath.Clean(path), `\`)
	}
	programPath := clean(program)
	rootPath := clean(root)
	return programPath == rootPath || strings.HasPrefix(programPath, rootPath+`\`)
}
