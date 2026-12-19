package captain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Verification runner: the Go port of vendor/dsh-shared/lib/verify-command.mjs
// validation and vendor/dsh-whale/lib/bots/verification.js execution. The
// command is argv-only, never concatenated into a shell string; validation is
// defense-in-depth so a bot-proposed command cannot escape the workspace,
// write outside it, or smuggle interpreter flags past the allowlist.

const (
	// VerifyDefaultTimeout mirrors VERIFY_DEFAULT_TIMEOUT_MS.
	VerifyDefaultTimeout = 120 * time.Second
	// VerifyEvidenceTail mirrors EVIDENCE_TAIL_CHARS.
	VerifyEvidenceTail = 1600
	// verifyMaxCapture mirrors MAX_CAPTURE_BYTES.
	verifyMaxCapture = 64 * 1024
	// verifyMaxCmdLength mirrors MAX_VERIFY_CMD_LENGTH.
	verifyMaxCmdLength = 2000
)

var (
	bareCommandRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(\.exe)?$`)
	safeScriptRe  = regexp.MustCompile(`^[A-Za-z0-9:._-]{1,64}$`)
	shortFlagRe   = regexp.MustCompile(`^-[a-zA-Z]`)
)

func set(members ...string) map[string]bool {
	out := make(map[string]bool, len(members))
	for _, m := range members {
		out[m] = true
	}
	return out
}

var allowedVerifyExecutables = set(
	"npm", "pnpm", "yarn", "bun", "node", "vitest", "jest", "mocha", "tsc", "eslint", "biome",
	"pytest", "ruff", "mypy", "python", "python3", "cargo", "go", "dotnet",
)

var forbiddenVerifyShells = set(
	"sh", "bash", "zsh", "dash", "ash", "fish", "ksh", "csh", "tcsh",
	"cmd", "cmd.exe", "command.com", "powershell", "powershell.exe", "pwsh", "pwsh.exe",
	"wsl", "wsl.exe", "wscript", "wscript.exe", "cscript", "cscript.exe", "mshta", "mshta.exe",
)

var (
	pkgMgrForbidden = set(
		"--script-shell", "--shell", "--userconfig", "--globalconfig", "--registry",
		"--onload-script", "--node-options", "--prefix", "-c", "--cwd", "--dir",
		"--require", "-r", "--import", "--loader", "--experimental-loader",
		"--eval", "-e", "--print", "-p", "--preload", "--config", "--filter-dir",
	)
	nodeForbidden = set(
		"-e", "--eval", "-p", "--print", "-r", "--require", "--import", "--loader",
		"--experimental-loader", "--input-type", "-i", "--interactive", "--watch",
		"--watch-path", "--permission", "--experimental-permission",
		"--test-reporter-destination", "--test-global-setup",
	)
	jsToolForbidden = set(
		"-c", "--config", "--setupfiles", "--setupfilesafterenv", "--setup-files",
		"--globalsetup", "--globalteardown", "--global-setup", "--global-teardown",
		"--runner", "--transform", "--resolver", "--plugin", "--plugins",
		"--rulesdir", "--rules-dir", "-r", "--require", "--import", "--loader",
		"--experimental-loader", "--dir", "--root", "--outdir", "--outfile",
		"--out-dir", "--out-file", "--declarationdir", "--tsbuildinfofile", "-w", "--watch",
	)
	lintWriteForbidden = set("--fix", "--fix-dry-run", "--write", "--unsafe", "--output-file", "-o")
	pyForbidden        = set(
		"-c", "--config", "--config-file", "--confcutdir", "--rootdir",
		"-o", "--override-ini", "-p", "--python-executable", "--basetemp",
		"--pyargs", "--cache-dir", "--output-file", "--fix", "--unsafe-fixes",
	)
	cargoForbidden = set("--config", "-z", "--manifest-path", "--target-dir", "--out-dir")
	goForbidden    = set(
		"-exec", "--exec", "-toolexec", "--toolexec", "-overlay", "--overlay",
		"-modfile", "--modfile", "-o", "--o", "-c", "--c", "-vettool", "--vettool", "-pkgdir", "--pkgdir",
	)
	dotnetForbidden = set("-p", "--property", "-o", "--output", "--artifacts-path", "-t", "--target")

	pkgMgrValueFlags = set(
		"-t", "--test-name-pattern", "-g", "--grep", "--filter",
		"--test-concurrency", "--test-shard", "--timeout", "--maxworkers", "--max-workers",
	)
	nodeValueFlags = set(
		"--test-name-pattern", "--test-concurrency", "--test-shard", "--test-timeout",
	)
	jsRunnerValueFlags = set(
		"-t", "--test-name-pattern", "-g", "--grep", "--timeout", "--maxworkers", "--max-workers",
	)
	pyTestValueFlags  = set("-k", "--timeout")
	cargoValueFlags   = set("-j", "--jobs", "--package", "--features", "--test", "--bin")
	goValueFlags      = set("-run", "--run", "-timeout", "--timeout", "-count", "--count")
	dotnetValueFlags  = set("--filter")
	nodeTestReporters = set("spec", "tap", "dot", "junit", "lcov")
	jsRunnerReporters = set(
		"default", "verbose", "dot", "tap", "spec", "json", "junit",
		"basic", "compact", "stylish", "min", "nyan", "list",
	)
)

// ValidateVerifyArgv mirrors parseAndValidateVerifyCommand for the array
// form: executable allowlist plus per-executable argument profiles. Errors
// are domain errors so rejections surface as invalid_argument.
func ValidateVerifyArgv(argv []string) error {
	if len(argv) == 0 {
		return fail(ErrCodeInvalidArgument, "verifyArgv cannot be empty")
	}
	if len(argv) > LimitVerifyArgs+1 {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("verifyArgv exceeds %d arguments", LimitVerifyArgs))
	}
	total := 0
	for _, part := range argv {
		if strings.ContainsAny(part, "\x00\r\n") {
			return fail(ErrCodeInvalidArgument, "verifyArgv must not contain control or newline characters")
		}
		total += len(part) + 1
	}
	if total > verifyMaxCmdLength {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("verifyArgv exceeds %d characters", verifyMaxCmdLength))
	}
	bare, err := validateExecutable(argv[0])
	if err != nil {
		return err
	}
	return validateCommandSpec(bare, argv[1:])
}

func validateExecutable(executable string) (string, error) {
	if executable == "" {
		return "", fail(ErrCodeInvalidArgument, "verification executable is missing")
	}
	if strings.ContainsAny(executable, `/\`) || strings.Contains(executable, ":") || strings.Contains(executable, "..") {
		return "", fail(ErrCodeInvalidArgument, fmt.Sprintf("verification executable %q must be a bare allowlisted command name without paths", executable))
	}
	lower := strings.ToLower(executable)
	bare := strings.TrimSuffix(lower, ".exe")
	if forbiddenVerifyShells[lower] || forbiddenVerifyShells[bare] {
		return "", fail(ErrCodeInvalidArgument, fmt.Sprintf("direct shell interpreter %q is not allowed in verifyArgv", lower))
	}
	if !bareCommandRe.MatchString(executable) || !allowedVerifyExecutables[bare] {
		return "", fail(ErrCodeInvalidArgument, fmt.Sprintf("verification executable %q is not in the strict allowlist", executable))
	}
	return bare, nil
}

// validateSafeRelativePathArg mirrors validateSafeRelativePathArg: every
// non-flag argument must be a relative path inside the workspace.
func validateSafeRelativePathArg(arg string) error {
	if arg == "" {
		return fail(ErrCodeInvalidArgument, "verification argument path cannot be empty")
	}
	if strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, `\`) || len(arg) >= 2 && arg[1] == ':' {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("verification argument %q must be a relative path inside the workspace", arg))
	}
	if strings.Contains(arg, ":") {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("verification argument %q must not contain a colon", arg))
	}
	for _, part := range strings.FieldsFunc(arg, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return fail(ErrCodeInvalidArgument, fmt.Sprintf("verification argument %q must not contain path traversal", arg))
		}
	}
	return nil
}

// splitFlag mirrors splitFlag: "--name=value" splits, bare flags report no
// value.
func splitFlag(token string) (name, value string, hasValue bool) {
	if idx := strings.IndexByte(token, '='); idx >= 0 {
		return token[:idx], token[idx+1:], true
	}
	return token, "", false
}

type flagCheck func(name, lower, value string, hasValue bool, args []string, i int) (errMsg string, consumeNext bool)

func hasPathOrSchemeChars(value string) bool {
	return strings.ContainsAny(value, `/\:`) || strings.Contains(value, "..")
}

func validateArgsLoop(bare string, args []string, startIdx int, forbidden map[string]bool, valueFlags map[string]bool, allowDoubleDash bool, check flagCheck) error {
	pendingValueFlag := ""
	for i := startIdx; i < len(args); i++ {
		token := args[i]
		if pendingValueFlag != "" {
			if token == "" || strings.HasPrefix(token, "-") {
				return fail(ErrCodeInvalidArgument, fmt.Sprintf("flag %q requires a non-flag value for %q verification commands", pendingValueFlag, bare))
			}
			pendingValueFlag = ""
			continue
		}
		if allowDoubleDash && token == "--" {
			continue
		}
		if strings.HasPrefix(token, "-") {
			name, value, hasValue := splitFlag(token)
			lower := strings.ToLower(name)
			if forbidden[lower] {
				return fail(ErrCodeInvalidArgument, fmt.Sprintf("flag %q is not allowed for %q verification commands", name, bare))
			}
			if check != nil {
				errMsg, consumeNext := check(name, lower, value, hasValue, args, i)
				if errMsg != "" {
					return fail(ErrCodeInvalidArgument, errMsg)
				}
				if consumeNext {
					i++
					continue
				}
			}
			if hasValue {
				if !valueFlags[lower] && hasPathOrSchemeChars(value) {
					if err := validateSafeRelativePathArg(value); err != nil {
						return err
					}
				}
			} else if valueFlags[lower] {
				pendingValueFlag = name
			}
			continue
		}
		if err := validateSafeRelativePathArg(token); err != nil {
			return err
		}
	}
	if pendingValueFlag != "" {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("flag %q is missing a required value for %q verification commands", pendingValueFlag, bare))
	}
	return nil
}

func validateCommandSpec(bare string, args []string) error {
	switch bare {
	case "npm", "pnpm", "yarn", "bun":
		var allowedSubs map[string]bool
		switch bare {
		case "npm":
			allowedSubs = set("test", "t", "run", "run-script")
		case "pnpm":
			allowedSubs = set("test", "t", "run")
		default:
			allowedSubs = set("test", "run")
		}
		sub := ""
		if len(args) > 0 {
			sub = args[0]
		}
		if !allowedSubs[sub] {
			return fail(ErrCodeInvalidArgument, fmt.Sprintf("%q only allows test/t/run subcommands in verifyArgv", bare))
		}
		startIdx := 1
		if sub == "run" || sub == "run-script" {
			script := ""
			if len(args) > 1 {
				script = args[1]
			}
			if script == "" || strings.HasPrefix(script, "-") || !safeScriptRe.MatchString(script) {
				return fail(ErrCodeInvalidArgument, fmt.Sprintf("%q %s requires a safe package script name", bare, sub))
			}
			startIdx = 2
		}
		// Mirrors /^-[cerp]/i in the package-manager profile.
		return validateArgsLoop(bare, args, startIdx, pkgMgrForbidden, pkgMgrValueFlags, true,
			func(name, lower, value string, hasValue bool, args []string, i int) (string, bool) {
				if shortFlagRe.MatchString(name) && len(name) >= 2 && strings.ContainsRune("cerp", rune(strings.ToLower(name)[1])) {
					return fmt.Sprintf("flag %q is not allowed for %q", name, bare), false
				}
				return "", false
			})
	case "node":
		first := ""
		if len(args) > 0 {
			first = args[0]
		}
		if !set("--test", "--check", "-v", "--version")[first] {
			return fail(ErrCodeInvalidArgument, "node verifyArgv only allows --test, --check, -v, or --version as the first argument")
		}
		return validateArgsLoop("node", args, 1, nodeForbidden, nodeValueFlags, false, checkNodeFlag)
	case "vitest", "jest", "mocha", "tsc", "eslint", "biome":
		if bare == "biome" && len(args) > 0 && args[0] != "" && !set("check", "lint", "ci")[args[0]] {
			return fail(ErrCodeInvalidArgument, "biome verifyArgv only allows check, lint, or ci")
		}
		isLinter := bare == "eslint" || bare == "biome"
		var valueFlags map[string]bool
		if bare == "vitest" || bare == "jest" || bare == "mocha" {
			valueFlags = jsRunnerValueFlags
		}
		return validateArgsLoop(bare, args, 0, jsToolForbidden, valueFlags, false,
			func(name, lower, value string, hasValue bool, args []string, i int) (string, bool) {
				if isLinter && lintWriteForbidden[lower] {
					return fmt.Sprintf("flag %q is not allowed for %q verification commands", name, bare), false
				}
				if lower == "--reporter" || lower == "--reporters" {
					rep := value
					if !hasValue && i+1 < len(args) {
						rep = args[i+1]
					}
					if !jsRunnerReporters[rep] {
						return fmt.Sprintf("custom reporter %q is not allowed for %q", rep, bare), false
					}
					return "", !hasValue
				}
				return "", false
			})
	case "pytest", "ruff", "mypy", "python", "python3":
		startIdx := 0
		if bare == "python" || bare == "python3" {
			if len(args) < 2 || args[0] != "-m" || (args[1] != "pytest" && args[1] != "unittest") {
				return fail(ErrCodeInvalidArgument, fmt.Sprintf("%q verifyArgv only allows -m pytest or -m unittest", bare))
			}
			startIdx = 2
		} else if bare == "ruff" && len(args) > 0 && args[0] != "check" && !strings.HasPrefix(args[0], "-") {
			return fail(ErrCodeInvalidArgument, `ruff verifyArgv only allows "check"`)
		}
		var valueFlags map[string]bool
		if bare == "pytest" || bare == "python" || bare == "python3" {
			valueFlags = pyTestValueFlags
		}
		// Mirrors /^-[cop]/ in the python profile.
		return validateArgsLoop(bare, args, startIdx, pyForbidden, valueFlags, false,
			func(name, lower, value string, hasValue bool, args []string, i int) (string, bool) {
				if shortFlagRe.MatchString(name) && len(name) >= 2 && strings.ContainsRune("cop", rune(name[1])) {
					return fmt.Sprintf("flag %q is not allowed for %q", name, bare), false
				}
				return "", false
			})
	case "cargo":
		sub := ""
		if len(args) > 0 {
			sub = args[0]
		}
		if !set("test", "check", "clippy", "fmt", "bench")[sub] {
			return fail(ErrCodeInvalidArgument, "cargo verifyArgv only allows test, check, clippy, fmt --check, or bench --no-run")
		}
		if sub == "fmt" && !contains(args[1:], "--check") {
			return fail(ErrCodeInvalidArgument, "cargo fmt verifyArgv requires --check")
		}
		if sub == "bench" && !contains(args[1:], "--no-run") {
			return fail(ErrCodeInvalidArgument, "cargo bench verifyArgv requires --no-run")
		}
		return validateArgsLoop("cargo", args, 1, cargoForbidden, cargoValueFlags, true,
			func(name, lower, value string, hasValue bool, args []string, i int) (string, bool) {
				if strings.HasPrefix(name, "-Z") {
					return fmt.Sprintf("flag %q is not allowed for cargo", name), false
				}
				return "", false
			})
	case "go":
		sub := ""
		if len(args) > 0 {
			sub = args[0]
		}
		if !set("test", "vet", "build")[sub] {
			return fail(ErrCodeInvalidArgument, "go verifyArgv only allows test, vet, or build")
		}
		return validateArgsLoop("go", args, 1, goForbidden, goValueFlags, false, nil)
	case "dotnet":
		sub := ""
		if len(args) > 0 {
			sub = args[0]
		}
		if !set("test", "build")[sub] {
			return fail(ErrCodeInvalidArgument, "dotnet verifyArgv only allows test or build")
		}
		msbuildRe := regexp.MustCompile(`^(?:/|-)(?:p|property|t):`)
		for _, token := range args[1:] {
			if msbuildRe.MatchString(token) || strings.HasPrefix(strings.ToLower(token), "--property:") {
				return fail(ErrCodeInvalidArgument, fmt.Sprintf("MSBuild property/target flag %q is not allowed for dotnet verification commands", token))
			}
		}
		return validateArgsLoop("dotnet", args, 1, dotnetForbidden, dotnetValueFlags, false, nil)
	}
	return fail(ErrCodeInvalidArgument, fmt.Sprintf("verification executable %q is not in the strict allowlist", bare))
}

func checkNodeFlag(name, lower, value string, hasValue bool, args []string, i int) (string, bool) {
	// Mirrors checkNodeFlag in verify-command.mjs: no inspector/env-file/
	// permission-model flags, no eval-print-require-interactive shorthand.
	if strings.HasPrefix(lower, "--inspect") || strings.HasPrefix(lower, "--env-file") || strings.HasPrefix(lower, "--allow-") ||
		strings.HasPrefix(lower, "--test-global-setup") ||
		(shortFlagRe.MatchString(name) && len(name) >= 2 && strings.ContainsRune("epri", rune(name[1])) && name != "-v") {
		return fmt.Sprintf("flag %q is not allowed for node verification commands", name), false
	}
	if lower == "--test-reporter" {
		rep := value
		if !hasValue && i+1 < len(args) {
			rep = args[i+1]
		}
		if !nodeTestReporters[rep] {
			return fmt.Sprintf("unsupported node --test-reporter %q", rep), false
		}
		return "", !hasValue
	}
	return "", false
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// tailBytes keeps the last n bytes of buf, mirroring the evidence tail.
func tailBytes(buf []byte, n int) []byte {
	if len(buf) <= n {
		return buf
	}
	return buf[len(buf)-n:]
}

// capWriter caps total capture at verifyMaxCapture bytes, mirroring
// createHeadTailByteBuffer's byte ceiling.
type capWriter struct {
	buf bytes.Buffer
}

func (w *capWriter) Write(p []byte) (int, error) {
	remaining := verifyMaxCapture - w.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			w.buf.Write(p[:remaining])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// VerifyResult is one verification process outcome.
type VerifyResult struct {
	ExitCode int
	Tail     string
	Error    string
}

// RunVerify executes argv without a shell inside dir with a timeout and an
// output cap, mirroring runVerificationCommand in verify-command.mjs. The
// child inherits a scrubbed environment: the VERIFY_ENV_ALLOWLIST entries
// minus anything secret-shaped.
func RunVerify(ctx context.Context, argv []string, dir string, timeout time.Duration) VerifyResult {
	if timeout <= 0 {
		timeout = VerifyDefaultTimeout
	}
	if err := ValidateVerifyArgv(argv); err != nil {
		return VerifyResult{ExitCode: -1, Error: err.Error()} // detail-ok: verification evidence payload for the outcome comment, not view state
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bare := strings.TrimSuffix(strings.ToLower(argv[0]), ".exe")
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = verifyChildEnv()
	var stdout, stderr capWriter
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	combined := append(append([]byte(nil), stdout.buf.Bytes()...), stderr.buf.Bytes()...)
	result := VerifyResult{Tail: string(tailBytes(combined, VerifyEvidenceTail))}
	if runCtx.Err() == context.DeadlineExceeded {
		result.ExitCode = -1
		result.Error = fmt.Sprintf("verification timed out after %s", timeout)
		return result
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			result.ExitCode = exitErr.ExitCode()
			return result
		}
		result.ExitCode = -1
		result.Error = fmt.Sprintf("verification command %q could not start: %v", bare, err) // detail-ok: verification evidence payload for the outcome comment, not view state
		return result
	}
	return result
}

// verifyChildEnv mirrors buildVerifyChildEnv: keep only allowlisted base
// variables, dropping anything secret-shaped.
func verifyChildEnv() []string {
	allow := set(
		"PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "COMSPEC", "SYSTEMDRIVE",
		"HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "TMPDIR", "TMP", "TEMP",
		"LANG", "LC_ALL", "LC_CTYPE", "TZ", "TERM", "COLORTERM", "NO_COLOR", "FORCE_COLOR", "CI",
		"NODE_ENV", "NODE_EXTRA_CA_CERTS", "NPM_CONFIG_CACHE", "NPM_CONFIG_PREFIX", "PNPM_HOME",
		"GOPATH", "GOROOT", "CARGO_HOME", "RUSTUP_HOME", "VIRTUAL_ENV", "JAVA_HOME", "DOTNET_ROOT",
		"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
		"APPDATA", "LOCALAPPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "COMMONPROGRAMFILES",
		"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
	)
	blockedPrefixes := []string{"DSH_", "WISLE_", "OPENAI_", "ANTHROPIC_", "DEEPSEEK_", "AWS_", "GITHUB_", "GH_"}
	sensitive := regexp.MustCompile(`(?i)KEY|PASSWORD|PASSWD|SECRET|TOKEN|CREDENTIAL|AUTH|COOKIE|PRIVATE`)
	out := []string{}
	for _, pair := range os.Environ() {
		key := strings.ToUpper(strings.SplitN(pair, "=", 2)[0])
		if !allow[key] {
			continue
		}
		blocked := sensitive.MatchString(key)
		for _, prefix := range blockedPrefixes {
			if strings.HasPrefix(key, prefix) {
				blocked = true
			}
		}
		if !blocked {
			out = append(out, pair)
		}
	}
	return out
}
