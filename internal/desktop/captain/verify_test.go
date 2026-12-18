package captain

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestValidateVerifyArgvAllowlist(t *testing.T) {
	good := [][]string{
		{"npm", "test"},
		{"npm", "run", "test:unit"},
		{"pnpm", "t"},
		{"yarn", "test"},
		{"node", "--test"},
		{"node", "--test", "--test-reporter", "tap", "src/foo.test.js"},
		{"vitest", "run", "src"},
		{"go", "test", "./..."},
		{"go", "vet", "./internal/..."},
		{"cargo", "test"},
		{"cargo", "fmt", "--check"},
		{"python", "-m", "pytest", "tests/"},
		{"pytest", "-x", "tests/"},
		{"dotnet", "test"},
		{"eslint", "src/index.js"},
		{"tsc"},
	}
	for _, argv := range good {
		if err := ValidateVerifyArgv(argv); err != nil {
			t.Errorf("valid argv %v rejected: %v", argv, err)
		}
	}
}

func TestValidateVerifyArgvRejections(t *testing.T) {
	bad := [][]string{
		{},                             // empty
		{"sh", "-c", "echo hi"},        // shell interpreter
		{"bash", "script.sh"},          // shell interpreter
		{"cmd.exe", "/c", "dir"},       // shell interpreter
		{"powershell", "-File", "x"},   // shell interpreter
		{"curl", "https://evil"},       // not allowlisted
		{"C:\\tools\\npm.cmd", "test"}, // path executable
		{"../bin/node", "--test"},      // traversal executable
		{"npm", "install"},             // forbidden subcommand
		{"npm", "run"},                 // missing script name
		{"npm", "run", "-x"},           // flag as script name
		{"npm", "run", "bad name!"},    // unsafe script name
		{"npm", "test", "--eval", "x"}, // eval smuggling
		{"node", "-e", "process.exit(1)"},
		{"node", "--test", "--inspect"},
		{"node", "--test", "--env-file", ".env"},
		{"node", "--test", "--test-reporter", "custom"},
		{"go", "run", "main.go"},        // run not allowed
		{"go", "test", "-exec", "x"},    // toolexec smuggling
		{"go", "test", "../escape"},     // path traversal
		{"go", "test", "/abs/path"},     // absolute path
		{"go", "test", "C:\\abs"},       // drive path
		{"cargo", "build"},              // build not in cargo profile
		{"cargo", "fmt"},                // missing --check
		{"eslint", "--fix", "src/x.js"}, // write flag
		{"vitest", "--watch"},           // watch forbidden
		{"python", "-c", "print(1)"},    // only -m pytest/unittest
		{"python", "-m", "pip", "install"},
		{"dotnet", "publish"},
		{"dotnet", "test", "-p:X=1"},
	}
	for _, argv := range bad {
		if err := ValidateVerifyArgv(argv); err == nil {
			t.Errorf("dangerous argv %v accepted", argv)
		}
	}
}

func TestValidateVerifyArgvChainingMetachars(t *testing.T) {
	// In argv form metacharacters are literal (no shell parses them), but
	// newline/control characters are always rejected, matching
	// tokenizeVerifyInput.
	if err := ValidateVerifyArgv([]string{"node", "--test", "a\nb"}); err == nil {
		t.Error("newline in argv must be rejected")
	}
}

func TestRunVerifyPassFailAndTimeout(t *testing.T) {
	dir := t.TempDir()
	pass := RunVerify(context.Background(), []string{"go", "version"}, dir, 5*time.Second)
	// go version is not in the profile (only test/vet/build) — validation
	// refusal surfaces as an error, not a spawn.
	if pass.Error == "" {
		t.Fatal("out-of-profile argv must fail validation before spawn")
	}
	result := RunVerify(context.Background(), []string{"go", "vet", "./nonexistent-pkg-xyz"}, dir, 30*time.Second)
	if result.Error != "" {
		t.Fatalf("spawn-level error: %s", result.Error)
	}
	if result.ExitCode == 0 {
		t.Fatal("vet of a missing package must exit non-zero")
	}
	if len(result.Tail) > VerifyEvidenceTail+100 {
		t.Fatalf("tail cap violated: %d bytes", len(result.Tail))
	}
}

func TestVerifyChildEnvScrubsSecrets(t *testing.T) {
	t.Setenv("DSH_TEST_TOKEN_SECRET", "x")
	t.Setenv("npm_config_cache", "")
	env := verifyChildEnv()
	for _, pair := range env {
		if strings.Contains(pair, "DSH_TEST_TOKEN_SECRET") {
			t.Fatal("secret-shaped keys must not reach the verify child")
		}
	}
	hasPath := false
	for _, pair := range env {
		if strings.HasPrefix(strings.ToUpper(pair), "PATH=") {
			hasPath = true
		}
	}
	if !hasPath {
		t.Fatal("PATH must survive the allowlist")
	}
}
