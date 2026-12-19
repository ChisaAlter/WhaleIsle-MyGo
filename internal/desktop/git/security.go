package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// gitBaselineConfigArgs are prepended to every git invocation constructed via
// gitCommand so untrusted repositories cannot execute external monitors,
// ext:: transports, git:// proxies, pagers, or external diff tools.
var gitBaselineConfigArgs = []string{
	"-c", "core.fsmonitor=false",
	"-c", "protocol.ext.allow=never",
	"-c", "core.gitProxy=none",
	"-c", "core.pager=cat",
	"-c", "diff.external=",
}

const unsafeRepoConfigPattern = `^(filter\..*\.(clean|smudge|process|required)|diff\..*\.(textconv|command)|core\.sshcommand)$`

// prepareGitCommand constructs a git child command with both static baseline
// security overrides (via gitCommand) and dynamic repository-scoped overrides:
//   - neutralizes repo-local/worktree filter.<driver>.{clean,smudge,process,required}
//   - neutralizes repo-local/worktree diff.<driver>.{textconv,command}
//   - blocks repo-local/worktree core.sshCommand (preserving global/system sshCommand)
//   - isolates core.hooksPath to an empty temporary directory on hook-capable
//     subcommands unless the caller explicitly supplies -c core.hooksPath=...
//
// Callers must invoke the returned cleanup function after the command exits.
func prepareGitCommand(ctx context.Context, dir, name string, args ...string) (*exec.Cmd, func()) {
	noop := func() {}
	if !isGitExecutable(name) {
		return gitCommand(ctx, name, args...), noop
	}

	subcmd := gitSubcommand(args)
	var extra []string
	var tempDirs []string

	if dir != "" && needsRepoConfigProbe(subcmd) {
		overrides, err := repoConfigSecurityOverrides(ctx, dir, subcmd)
		if err == nil {
			extra = append(extra, overrides...)
		} else if isNetworkGitSubcommand(subcmd) {
			// Fail safe on network operations when config probing fails.
			extra = append(extra, "-c", "core.sshCommand=ssh")
		}
	}

	if needsHooksIsolation(subcmd) && !hasConfigOverride(args, "core.hooksPath") {
		if hooksDir, err := os.MkdirTemp("", "mygo-git-hooks-*"); err == nil {
			tempDirs = append(tempDirs, hooksDir)
			extra = append(extra, "-c", "core.hooksPath="+filepath.ToSlash(hooksDir))
		} else {
			extra = append(extra, "-c", "core.hooksPath="+os.DevNull)
		}
	}

	fullArgs := args
	if len(extra) > 0 {
		fullArgs = make([]string, 0, len(extra)+len(args))
		fullArgs = append(fullArgs, extra...)
		fullArgs = append(fullArgs, args...)
	}

	cmd := gitCommand(ctx, name, fullArgs...)
	if len(tempDirs) == 0 {
		return cmd, noop
	}
	return cmd, func() {
		for _, d := range tempDirs {
			_ = os.RemoveAll(d)
		}
	}
}

func gitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-c" || a == "-C" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" || a == "--super-prefix" || a == "--config-env" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

func hasConfigOverride(args []string, key string) bool {
	target := strings.ToLower(key)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-c" && i+1 < len(args) {
			k, _, _ := strings.Cut(args[i+1], "=")
			if strings.ToLower(strings.TrimSpace(k)) == target {
				return true
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "-c") && len(a) > 2 {
			k, _, _ := strings.Cut(a[2:], "=")
			if strings.ToLower(strings.TrimSpace(k)) == target {
				return true
			}
			continue
		}
		if a == "-C" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" || a == "--super-prefix" || a == "--config-env" {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			break
		}
	}
	return false
}

func needsRepoConfigProbe(subcmd string) bool {
	switch subcmd {
	case "config", "rev-parse", "check-ref-format", "symbolic-ref", "show-ref",
		"for-each-ref", "ls-tree", "cat-file", "rev-list", "remote":
		return false
	default:
		return true
	}
}

func isNetworkGitSubcommand(subcmd string) bool {
	switch subcmd {
	case "fetch", "pull", "push", "ls-remote", "clone", "submodule":
		return true
	default:
		return false
	}
}

func needsHooksIsolation(subcmd string) bool {
	switch subcmd {
	case "config", "rev-parse", "check-ref-format", "symbolic-ref", "show-ref",
		"for-each-ref", "ls-tree", "cat-file", "rev-list", "remote",
		"status", "diff", "show", "log", "ls-files":
		return false
	default:
		return true
	}
}

// repoConfigSecurityOverrides inspects effective git config with --show-scope
// (without executing any external commands) and returns -c overrides that
// neutralize repo-local/worktree filter drivers, diff drivers, and sshCommand.
func repoConfigSecurityOverrides(ctx context.Context, dir, _ string) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := gitCommand(ctx, "git", "config", "--show-scope", "--null", "--get-regexp", unsafeRepoConfigPattern)
	cmd.Dir = dir
	cmd.Env = append(gitChildEnv(), "GIT_OPTIONAL_LOCKS=0")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			// Exit code 1 means no matching config keys exist.
			return nil, nil
		}
		return nil, err
	}
	return parseUnsafeRepoConfigOverrides(stdout.Bytes()), nil
}

func parseUnsafeRepoConfigOverrides(raw []byte) []string {
	parts := bytes.Split(raw, []byte{0})
	filterDrivers := map[string]struct{}{}
	diffKeys := map[string]struct{}{}
	trustedSSH := ""
	hasLocalSSH := false

	for i := 0; i+1 < len(parts); i += 2 {
		scope := string(parts[i])
		entry := string(parts[i+1])
		if scope == "" || entry == "" {
			continue
		}
		key, val, _ := strings.Cut(entry, "\n")
		lowerKey := strings.ToLower(key)

		if lowerKey == "core.sshcommand" {
			switch scope {
			case "system", "global":
				trustedSSH = val
			case "local", "worktree":
				hasLocalSSH = true
			}
			continue
		}

		if scope != "local" && scope != "worktree" {
			continue
		}

		if strings.HasPrefix(lowerKey, "filter.") {
			lastDot := strings.LastIndexByte(key, '.')
			if lastDot > len("filter.") {
				driver := key[len("filter."):lastDot]
				if driver != "" && !strings.ContainsRune(driver, '=') {
					filterDrivers[driver] = struct{}{}
				}
			}
			continue
		}

		if strings.HasPrefix(lowerKey, "diff.") && !strings.ContainsRune(key, '=') {
			diffKeys[key] = struct{}{}
		}
	}

	var overrides []string
	if len(filterDrivers) > 0 {
		drivers := make([]string, 0, len(filterDrivers))
		for d := range filterDrivers {
			drivers = append(drivers, d)
		}
		sort.Strings(drivers)
		for _, d := range drivers {
			overrides = append(overrides,
				"-c", "filter."+d+".clean=",
				"-c", "filter."+d+".smudge=",
				"-c", "filter."+d+".process=",
				"-c", "filter."+d+".required=false",
			)
		}
	}

	if len(diffKeys) > 0 {
		keys := make([]string, 0, len(diffKeys))
		for k := range diffKeys {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			overrides = append(overrides, "-c", k+"=")
		}
	}

	if hasLocalSSH {
		if trustedSSH != "" {
			overrides = append(overrides, "-c", "core.sshCommand="+trustedSSH)
		} else {
			overrides = append(overrides, "-c", "core.sshCommand=ssh")
		}
	}

	return overrides
}
