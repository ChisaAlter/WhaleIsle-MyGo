package terminalruntime

import (
	"os"
	"path/filepath"
	"reflect"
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
