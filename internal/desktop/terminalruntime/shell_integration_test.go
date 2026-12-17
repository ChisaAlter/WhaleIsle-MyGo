package terminalruntime

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestIntegratedCommandShells(t *testing.T) {
	root := t.TempDir()
	t.Run("bash login", func(t *testing.T) {
		argv, env, ok, err := IntegratedCommand([]string{`C:\Git\bin\bash.exe`, "--login", "-i"}, root)
		if err != nil || !ok {
			t.Fatalf("IntegratedCommand = %v, %v, %v", argv, ok, err)
		}
		want := []string{`C:\Git\bin\bash.exe`, "--posix", "--login", "-i"}
		if !reflect.DeepEqual(argv, want) {
			t.Fatalf("argv = %#v, want %#v", argv, want)
		}
		if len(env) != 1 || !strings.HasPrefix(env[0], "ENV=") || !strings.HasSuffix(env[0], "bash-login-env.sh") {
			t.Fatalf("env = %#v", env)
		}
		if _, err := os.Stat(strings.TrimPrefix(env[0], "ENV=")); err != nil {
			t.Fatalf("ENV script missing: %v", err)
		}
	})
	t.Run("bash interactive", func(t *testing.T) {
		argv, env, ok, err := IntegratedCommand([]string{"/usr/bin/bash", "-i"}, root)
		if err != nil || !ok {
			t.Fatalf("IntegratedCommand = %v, %v, %v", argv, ok, err)
		}
		if len(argv) != 4 || argv[1] != "--rcfile" || !strings.HasSuffix(argv[2], "bash-rcfile.sh") || argv[3] != "-i" {
			t.Fatalf("argv = %#v", argv)
		}
		if len(env) != 0 {
			t.Fatalf("env = %#v", env)
		}
	})
	t.Run("zsh", func(t *testing.T) {
		argv, env, ok, err := IntegratedCommand([]string{"/bin/zsh", "-l"}, root)
		if err != nil || !ok {
			t.Fatalf("IntegratedCommand = %v, %v, %v", argv, ok, err)
		}
		if !reflect.DeepEqual(argv, []string{"/bin/zsh", "-l"}) {
			t.Fatalf("argv = %#v", argv)
		}
		if len(env) != 2 || !strings.HasPrefix(env[0], "WHALEISLE_ZDOTDIR_ORIG=") || !strings.HasPrefix(env[1], "ZDOTDIR=") {
			t.Fatalf("env = %#v", env)
		}
		if _, err := os.Stat(filepath.Join(root, "shell-integration", shellIntegrationVersion, ".zshenv")); err != nil {
			t.Fatalf(".zshenv missing: %v", err)
		}
	})
	t.Run("powershell", func(t *testing.T) {
		argv, _, ok, err := IntegratedCommand([]string{`C:\Program Files\PowerShell\7\pwsh.exe`}, root)
		if err != nil || !ok {
			t.Fatalf("IntegratedCommand = %v, %v, %v", argv, ok, err)
		}
		if len(argv) != 4 || argv[1] != "-NoExit" || argv[2] != "-Command" || !strings.Contains(argv[3], "powershell-integration.ps1") {
			t.Fatalf("argv = %#v", argv)
		}
	})
	t.Run("fish native or unsupported", func(t *testing.T) {
		if _, _, ok, err := IntegratedCommand([]string{"/usr/local/bin/fish", "-l"}, root); err != nil || ok {
			t.Fatalf("fish integration = %v, %v", ok, err)
		}
		if _, _, ok, err := IntegratedCommand([]string{`C:\Windows\System32\cmd.exe`}, root); err != nil || ok {
			t.Fatalf("cmd integration = %v, %v", ok, err)
		}
	})
}

func TestPrepareShellIntegrationRewritesOnlyChangedContent(t *testing.T) {
	root := t.TempDir()
	dir, err := PrepareShellIntegration(root)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "bash-integration.sh")
	before, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareShellIntegration(root); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if before.ModTime() != after.ModTime() {
		t.Fatal("unchanged integration script was rewritten")
	}
	if err := os.WriteFile(script, []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareShellIntegration(root); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "broken" || !strings.Contains(string(data), "133;A") {
		t.Fatalf("changed script was not repaired: %q", data)
	}
}

func TestIntegratedCommandEmptyCommandPreservesUnixLoginShell(t *testing.T) {
	root := t.TempDir()
	t.Run("bash", func(t *testing.T) {
		argv, env, ok, err := integratedCommand("/bin/bash", nil, true, root)
		if err != nil || !ok {
			t.Fatalf("integratedCommand = %v, %v, %v", argv, ok, err)
		}
		if len(argv) < 3 || argv[0] != "/bin/bash" || argv[1] != "--posix" || argv[2] != "--login" {
			t.Fatalf("argv = %#v, want bash --posix --login", argv)
		}
		if len(env) != 1 || !strings.HasSuffix(env[0], "bash-login-env.sh") {
			t.Fatalf("env = %#v", env)
		}
	})
	t.Run("zsh", func(t *testing.T) {
		argv, _, ok, err := integratedCommand("/bin/zsh", nil, true, root)
		if err != nil || !ok {
			t.Fatalf("integratedCommand = %v, %v, %v", argv, ok, err)
		}
		if !reflect.DeepEqual(argv, []string{"/bin/zsh", "-l"}) {
			t.Fatalf("argv = %#v, want zsh -l", argv)
		}
	})
}

func TestIntegratedCommandSkipsNonInteractivePOSIXShells(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name    string
		program string
		args    []string
	}{
		{"bash command", "/bin/bash", []string{"-c", "echo hi"}},
		{"zsh command", "/bin/zsh", []string{"-c", "echo hi"}},
		{"bash script", "/bin/bash", []string{"script.sh"}},
		{"zsh script", "/bin/zsh", []string{"script.zsh"}},
		{"bash stdin", "/bin/bash", []string{"-s"}},
		{"zsh stdin", "/bin/zsh", []string{"-s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if argv, _, ok, err := integratedCommand(tc.program, tc.args, false, root); err != nil || ok || argv != nil {
				t.Fatalf("integratedCommand = %#v, %v, %v; want skipped", argv, ok, err)
			}
		})
	}
}

func TestIntegratedCommandSkipsPowerShellInvocationModes(t *testing.T) {
	root := t.TempDir()
	program := `C:\Program Files\PowerShell\7\pwsh.exe`
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"short command", []string{"-c", "echo hi"}},
		{"command", []string{"-Command", "echo hi"}},
		{"slash command", []string{"/command", "echo hi"}},
		{"command with args", []string{"-CommandWithArgs", "echo hi"}},
		{"short file", []string{"-f", "script.ps1"}},
		{"file", []string{"-File", "script.ps1"}},
		{"slash file prefix", []string{"/fil", "script.ps1"}},
		{"encoded", []string{"-EncodedCommand", "AA=="}},
		{"encoded short e", []string{"-e", "AA=="}},
		{"encoded short ec", []string{"-ec", "AA=="}},
		{"encoded prefix", []string{"-enc", "AA=="}},
		{"command with args short", []string{"-cwa", "x"}},
		{"positional first", []string{"script.ps1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if argv, _, ok, err := integratedCommand(program, tc.args, false, root); err != nil || ok || argv != nil {
				t.Fatalf("integratedCommand = %#v, %v, %v; want skipped", argv, ok, err)
			}
		})
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"execution policy", []string{"-ExecutionPolicy", "Bypass"}},
		{"execution policy ex", []string{"-ex", "Bypass"}},
		{"execution policy ep", []string{"-ep", "Bypass"}},
		{"no profile", []string{"-NoProfile"}},
	} {
		t.Run("keeps "+tc.name, func(t *testing.T) {
			if _, _, ok, err := integratedCommand(program, tc.args, false, root); err != nil || !ok {
				t.Fatalf("integratedCommand ok=%v err=%v; want injected", ok, err)
			}
		})
	}
}

func TestIntegratedCommandReusesExistingPowerShellNoExit(t *testing.T) {
	root := t.TempDir()
	program := `C:\Program Files\PowerShell\7\pwsh.exe`
	for _, existing := range []string{"-NoExit", "-noe", "/noex"} {
		argv, _, ok, err := integratedCommand(program, []string{"-NoProfile", existing}, false, root)
		if err != nil || !ok {
			t.Fatalf("integratedCommand(%s) = %v, %v", existing, ok, err)
		}
		count := 0
		for _, arg := range argv {
			if strings.EqualFold(arg, "-NoExit") || strings.EqualFold(arg, existing) {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%s argv has %d NoExit entries: %#v", existing, count, argv)
		}
		if len(argv) < 2 || argv[len(argv)-2] != "-Command" {
			t.Fatalf("missing appended -Command: %#v", argv)
		}
	}
}

func TestIntegratedCommandSkipsWindowsSystemBash(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows system bash rule")
	}
	root := t.TempDir()
	for _, program := range []string{
		`C:\Windows\System32\bash.exe`,
		`C:\Windows\Sysnative\bash.exe`,
		`C:\Windows\SysWOW64\bash.exe`,
	} {
		if argv, _, ok, err := IntegratedCommand([]string{program}, root); err != nil || ok || argv != nil {
			t.Fatalf("IntegratedCommand(%s) = %#v, %v, %v; want skipped", program, argv, ok, err)
		}
	}
}
