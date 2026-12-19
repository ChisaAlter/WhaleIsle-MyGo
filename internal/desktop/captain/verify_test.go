package captain

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestValidateVerifyArgvAllowlist(t *testing.T) {
	good := [][]string{
		{"npm", "test"},
		{"npm", "test", "--", "--grep", "foo:bar"},
		{"npm", "run", "test:unit"},
		{"pnpm", "t"},
		{"yarn", "test"},
		{"node", "--test"},
		{"node", "--test", "--test-reporter", "tap", "src/foo.test.js"},
		{"node", "--test", "--test-name-pattern", "^foo:bar$", "--test-shard", "1/2", "src/foo.test.js"},
		{"vitest", "run", "src"},
		{"vitest", "run", "-t", "handles a:b", "src"},
		{"go", "test", "./..."},
		{"go", "test", "--race", "./..."},
		{"go", "test", "-race", "-run", "^TestFoo/bar$", "-count", "1", "-timeout", "30s", "./..."},
		{"go", "test", "-coverprofile=coverage/out.txt", "./..."},
		{"go", "vet", "./internal/..."},
		{"cargo", "test"},
		{"cargo", "test", "--test", "integration_test"},
		{"cargo", "test", "--package", "my-pkg@1.0.0", "--features", "a,b"},
		{"cargo", "fmt", "--check"},
		{"python", "-m", "pytest", "tests/"},
		{"pytest", "-x", "tests/"},
		{"pytest", "-k", "foo and not bar", "tests/"},
		{"dotnet", "test"},
		{"dotnet", "test", "--filter", "FullyQualifiedName~MyTest"},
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

func TestValidateVerifyArgvBypassVectors(t *testing.T) {
	vectors := []struct {
		name string
		argv []string
	}{
		{
			name: "node boolean --test smuggling forbidden --import",
			argv: []string{"node", "--test", "--test", `--import=data:text/javascript,process.stderr.write("VERIFY_BYPASS_NODE_MARKER_OK\n")`},
		},
		{
			name: "node cross-tool --race smuggling forbidden --import",
			argv: []string{"node", "--test", "--race", `--import=data:text/javascript,1`},
		},
		{
			name: "go boolean --race smuggling forbidden -exec",
			argv: []string{"go", "test", "-v", "--race", "-exec=/bin/echo", "."},
		},
		{
			name: "go boolean --race smuggling forbidden -toolexec",
			argv: []string{"go", "test", "--race", "-toolexec=/bin/echo", "./..."},
		},
		{
			name: "go cross-tool --test smuggling forbidden -exec",
			argv: []string{"go", "test", "--test", "-exec=/bin/echo", "."},
		},
		{
			name: "pytest cross-tool --test smuggling forbidden --rootdir",
			argv: []string{"pytest", "--test", "--rootdir=/tmp"},
		},
		{
			name: "go value flag followed by flag token",
			argv: []string{"go", "test", "-run", "-exec=/bin/echo", "."},
		},
		{
			name: "go value flag followed by empty value",
			argv: []string{"go", "test", "-run", "", "./..."},
		},
		{
			name: "go dangling trailing value flag",
			argv: []string{"go", "test", "-run"},
		},
		{
			name: "cargo --test followed by forbidden flag",
			argv: []string{"cargo", "test", "--test", "--config=evil"},
		},
		{
			name: "cargo --test followed by double dash and forbidden flag",
			argv: []string{"cargo", "test", "--test", "--", "--config=evil"},
		},
		{
			name: "cargo --test followed by empty value",
			argv: []string{"cargo", "test", "--test", ""},
		},
		{
			name: "cargo dangling trailing --test flag",
			argv: []string{"cargo", "test", "--test"},
		},
		{
			name: "pytest -k followed by forbidden flag",
			argv: []string{"pytest", "-k", "--rootdir=/tmp"},
		},
		{
			name: "pytest dangling trailing -k flag",
			argv: []string{"pytest", "-k"},
		},
		{
			name: "node value flag followed by forbidden --import",
			argv: []string{"node", "--test", "--test-name-pattern", "--import=data:text/javascript,1"},
		},
		{
			name: "go flag=value absolute path escape",
			argv: []string{"go", "test", "-coverprofile=/tmp/out", "./..."},
		},
		{
			name: "go flag=value parent traversal escape",
			argv: []string{"go", "test", "-coverprofile=../outside.out", "./..."},
		},
		{
			name: "go flag=value windows drive path escape",
			argv: []string{"go", "test", `-coverprofile=C:\tmp\out`, "./..."},
		},
		{
			name: "go cpuprofile absolute path escape",
			argv: []string{"go", "test", "-cpuprofile=/tmp/cpu.prof", "./..."},
		},
		{
			name: "pytest flag=value absolute path escape",
			argv: []string{"pytest", "--junitxml=/tmp/junit.xml", "tests/"},
		},
		{
			name: "pytest flag=value parent traversal escape",
			argv: []string{"pytest", "--junitxml=../junit.xml", "tests/"},
		},
	}
	for _, tc := range vectors {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateVerifyArgv(tc.argv)
			if err == nil {
				t.Fatalf("bypass vector %v was accepted", tc.argv)
			}
			var domErr *Error
			if !errors.As(err, &domErr) || domErr.Code != ErrCodeInvalidArgument {
				t.Fatalf("expected invalid_argument domain error for %v, got %v", tc.argv, err)
			}
		})
	}
}

func TestSubmitWorkRejectsVerifyArgvBypassVectors(t *testing.T) {
	svc, wsDir := openWorkService(t)

	nodeArgv := []string{
		"node", "--test", "--test",
		`--import=data:text/javascript,process.stderr.write("VERIFY_BYPASS_NODE_MARKER_OK\n")`,
	}
	_, err := svc.SubmitWork(Spec{
		Title: "verify-bypass-node-poc", Prompt: "noop",
		Cwd: wsDir, Into: IntoSameFolder, VerifyArgv: nodeArgv,
	}, "", "req-node-poc", "bot-poc")
	var domErr *Error
	if !errors.As(err, &domErr) || domErr.Code != ErrCodeInvalidArgument {
		t.Fatalf("SubmitWork must reject node --test bypass with invalid_argument, got: %v", err)
	}

	goArgv := []string{"go", "test", "-v", "--race", "-exec=/bin/echo", "."}
	_, err = svc.SubmitWork(Spec{
		Title: "verify-bypass-go-poc", Prompt: "noop",
		Cwd: wsDir, Into: IntoSameFolder, VerifyArgv: goArgv,
	}, "", "req-go-poc", "bot-poc")
	domErr = nil
	if !errors.As(err, &domErr) || domErr.Code != ErrCodeInvalidArgument {
		t.Fatalf("SubmitWork must reject go --race bypass with invalid_argument, got: %v", err)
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
