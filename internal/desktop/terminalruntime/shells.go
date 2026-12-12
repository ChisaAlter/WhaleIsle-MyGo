package terminalruntime

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// ShellOption describes a locally discovered executable shell that can be
// launched by the embedded native terminal via Options.Command.
type ShellOption struct {
	ID   string
	Name string
	Path string
	Args []string
}

// Command returns the argv slice suitable for mygo terminal Options.Command.
// An empty Path returns nil so the terminal falls back to its system default.
func (s ShellOption) Command() []string {
	p := strings.TrimSpace(s.Path)
	if p == "" {
		return nil
	}
	cmd := make([]string, 0, 1+len(s.Args))
	cmd = append(cmd, p)
	cmd = append(cmd, s.Args...)
	return cmd
}

type shellDiscoveryEnv struct {
	goos     string
	lookPath func(string) (string, error)
	stat     func(string) (os.FileInfo, error)
	readFile func(string) ([]byte, error)
	getenv   func(string) string
}

func defaultShellDiscoveryEnv() shellDiscoveryEnv {
	return shellDiscoveryEnv{
		goos:     runtime.GOOS,
		lookPath: exec.LookPath,
		stat:     os.Stat,
		readFile: os.ReadFile,
		getenv:   os.Getenv,
	}
}

// DiscoverShells probes available local shells on the host OS, filtering out
// missing, non-regular, or non-executable entries and deduplicating paths.
func DiscoverShells() []ShellOption {
	return discoverShells(defaultShellDiscoveryEnv())
}

// ResolvePreferredShell matches a saved shell preference (by path or ID)
// against discovered shells. Returns (zero, false) when preferred is empty or
// no longer available, signalling callers to fall back to the system default.
func ResolvePreferredShell(options []ShellOption, preferred string) (ShellOption, bool) {
	return resolvePreferredShell(options, preferred, runtime.GOOS)
}

func resolvePreferredShell(options []ShellOption, preferred, goos string) (ShellOption, bool) {
	pref := strings.TrimSpace(preferred)
	if pref == "" {
		return ShellOption{}, false
	}
	normPref := normalizeShellKey(pref, goos)
	for _, opt := range options {
		if normalizeShellKey(opt.Path, goos) == normPref {
			return cloneShellOption(opt), true
		}
	}
	for _, opt := range options {
		if strings.EqualFold(opt.ID, pref) {
			return cloneShellOption(opt), true
		}
	}
	return ShellOption{}, false
}

func cloneShellOption(opt ShellOption) ShellOption {
	opt.Args = append([]string(nil), opt.Args...)
	return opt
}

func discoverShells(env shellDiscoveryEnv) []ShellOption {
	if env.goos == "windows" {
		return discoverWindowsShells(env)
	}
	return discoverUnixShells(env)
}

func discoverWindowsShells(env shellDiscoveryEnv) []ShellOption {
	programFiles := envOrDefault(env.getenv, "ProgramFiles", `C:\Program Files`)
	programFilesX86 := envOrDefault(env.getenv, "ProgramFiles(x86)", `C:\Program Files (x86)`)
	systemRoot := envOrDefault(env.getenv, "SystemRoot", `C:\Windows`)
	localAppData := strings.TrimSpace(env.getenv("LocalAppData"))
	comSpec := strings.TrimSpace(env.getenv("ComSpec"))

	type candidate struct {
		id     string
		name   string
		look   []string
		paths  []string
		args   []string
		filter func(string) bool
	}
	gitBashPaths := []string{
		winJoin(programFiles, `Git\bin\bash.exe`),
		winJoin(programFiles, `Git\usr\bin\bash.exe`),
		winJoin(programFilesX86, `Git\bin\bash.exe`),
		winJoin(programFilesX86, `Git\usr\bin\bash.exe`),
	}
	if localAppData != "" {
		gitBashPaths = append(gitBashPaths,
			winJoin(localAppData, `Programs\Git\bin\bash.exe`),
			winJoin(localAppData, `Programs\Git\usr\bin\bash.exe`),
		)
	}
	cmdPaths := []string{}
	if comSpec != "" {
		cmdPaths = append(cmdPaths, comSpec)
	}
	cmdPaths = append(cmdPaths, winJoin(systemRoot, `System32\cmd.exe`))

	candidates := []candidate{
		{
			id:   "pwsh",
			name: "PowerShell 7",
			look: []string{"pwsh.exe"},
			paths: []string{
				winJoin(programFiles, `PowerShell\7\pwsh.exe`),
				winJoin(programFilesX86, `PowerShell\7\pwsh.exe`),
			},
		},
		{
			id:   "powershell",
			name: "Windows PowerShell",
			look: []string{"powershell.exe"},
			paths: []string{
				winJoin(systemRoot, `System32\WindowsPowerShell\v1.0\powershell.exe`),
			},
		},
		{
			id:    "cmd",
			name:  "Command Prompt",
			look:  []string{"cmd.exe"},
			paths: cmdPaths,
		},
		{
			id:    "git-bash",
			name:  "Git Bash",
			paths: gitBashPaths,
			look:  []string{"bash.exe"},
			args:  []string{"--login", "-i"},
			filter: func(p string) bool {
				lower := strings.ToLower(strings.ReplaceAll(p, "/", `\`))
				return strings.Contains(lower, `\git\`)
			},
		},
		{
			id:   "wsl",
			name: "WSL",
			look: []string{"wsl.exe"},
			paths: []string{
				winJoin(systemRoot, `System32\wsl.exe`),
			},
		},
	}

	seen := make(map[string]bool)
	var out []ShellOption
	for _, c := range candidates {
		found := ""
		for _, bin := range c.look {
			if p, err := env.lookPath(bin); err == nil {
				p = cleanShellPath(p, env.goos)
				if c.filter != nil && !c.filter(p) {
					continue
				}
				if isExecutableFile(env, p) {
					found = p
					break
				}
			}
		}
		if found == "" {
			for _, p := range c.paths {
				p = cleanShellPath(p, env.goos)
				if p == "" {
					continue
				}
				if isExecutableFile(env, p) {
					found = p
					break
				}
			}
		}
		if found == "" {
			continue
		}
		key := normalizeShellKey(found, env.goos)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ShellOption{
			ID:   c.id,
			Name: c.name,
			Path: found,
			Args: append([]string(nil), c.args...),
		})
	}
	return out
}

func discoverUnixShells(env shellDiscoveryEnv) []ShellOption {
	seen := make(map[string]bool)
	var out []ShellOption

	addPath := func(raw string) {
		p := cleanShellPath(raw, env.goos)
		if p == "" || !strings.HasPrefix(p, "/") {
			return
		}
		key := normalizeShellKey(p, env.goos)
		if seen[key] {
			return
		}
		if !isExecutableFile(env, p) {
			return
		}
		seen[key] = true
		id, name, args := unixShellMeta(p)
		out = append(out, ShellOption{
			ID:   id,
			Name: name,
			Path: p,
			Args: args,
		})
	}

	if envShell := strings.TrimSpace(env.getenv("SHELL")); envShell != "" {
		addPath(envShell)
	}

	if data, err := env.readFile("/etc/shells"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			addPath(line)
		}
	}

	commonNames := []string{"zsh", "bash", "fish", "sh"}
	for _, name := range commonNames {
		if p, err := env.lookPath(name); err == nil {
			addPath(p)
		}
	}
	commonPaths := []string{
		"/bin/zsh", "/usr/bin/zsh", "/opt/homebrew/bin/zsh", "/usr/local/bin/zsh",
		"/bin/bash", "/usr/bin/bash", "/opt/homebrew/bin/bash", "/usr/local/bin/bash",
		"/usr/bin/fish", "/opt/homebrew/bin/fish", "/usr/local/bin/fish",
		"/bin/sh", "/usr/bin/sh",
	}
	for _, p := range commonPaths {
		addPath(p)
	}
	return out
}

func unixShellMeta(p string) (id, name string, args []string) {
	base := path.Base(p)
	lower := strings.ToLower(base)
	switch lower {
	case "zsh":
		return "zsh", "zsh", []string{"-l"}
	case "bash":
		return "bash", "bash", []string{"-l"}
	case "fish":
		return "fish", "fish", []string{"-l"}
	case "sh":
		return "sh", "sh", nil
	default:
		return lower, base, nil
	}
}

func isExecutableFile(env shellDiscoveryEnv, p string) bool {
	if p == "" || env.stat == nil {
		return false
	}
	info, err := env.stat(p)
	if err != nil || info == nil || info.IsDir() || !info.Mode().IsRegular() {
		return false
	}
	if env.goos == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

func envOrDefault(getenv func(string) string, key, fallback string) string {
	if getenv != nil {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
	}
	return fallback
}

func winJoin(base, rel string) string {
	base = strings.TrimRight(strings.TrimSpace(base), `\/`)
	rel = strings.TrimLeft(strings.TrimSpace(rel), `\/`)
	if base == "" {
		return ""
	}
	return base + `\` + rel
}

func cleanShellPath(p, goos string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if goos == "windows" {
		p = strings.ReplaceAll(p, "/", `\`)
		for strings.Contains(p, `\\`) && !strings.HasPrefix(p, `\\`) {
			p = strings.ReplaceAll(p, `\\`, `\`)
		}
		return p
	}
	if runtime.GOOS == "windows" {
		return path.Clean(strings.ReplaceAll(p, `\`, "/"))
	}
	return filepath.Clean(p)
}

func normalizeShellKey(p, goos string) string {
	cleaned := cleanShellPath(p, goos)
	if goos == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}
