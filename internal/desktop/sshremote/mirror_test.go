package sshremote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeMirrorFixture(t *testing.T, root string) (string, MirrorBinding) {
	t.Helper()
	binding := MirrorBinding{Host: "example.internal", Port: 2222, Username: "alice", RemotePath: "/srv/app"}
	mirror := filepath.Join(root, "example.internal-alice-2222", "app")
	if err := os.MkdirAll(mirror, 0o700); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(map[string]any{
		"host": binding.Host, "port": binding.Port, "username": binding.Username, "remotePath": binding.RemotePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mirror, ".dsh-remote-meta.json"), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	return mirror, binding
}

func writeMachinesFixture(t *testing.T, root string, machines []map[string]any) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"list": machines})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "machines.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMirrorBindingAndMachineConnection(t *testing.T) {
	root := t.TempDir()
	mirror, binding := writeMirrorFixture(t, root)
	got, err := LoadMirrorBinding(mirror)
	if err != nil {
		t.Fatal(err)
	}
	if got != binding {
		t.Fatalf("binding = %+v, want %+v", got, binding)
	}
	writeMachinesFixture(t, root, []map[string]any{{
		"id": "m-1", "name": "Build box", "host": binding.Host, "port": binding.Port,
		"username": binding.Username, "password": "plain-secret", "privateKeyPath": "/keys/build",
		"passphrase": "key-secret", "hostKeyMode": "verify", "useAgent": true, "keyboardInteractive": true,
	}})
	conn, err := LoadMirrorMachineConnection(root, binding)
	if err != nil {
		t.Fatal(err)
	}
	if conn.ID != "m-1" || conn.Name != "Build box" {
		t.Fatalf("connection identity = %+v", conn)
	}
	cfg := conn.Config
	if cfg.Host != binding.Host || cfg.Port != binding.Port || cfg.User != binding.Username || cfg.Password != "plain-secret" || cfg.IdentityFile != "/keys/build" || cfg.Passphrase != "key-secret" || cfg.HostKeyMode != string(HostKeyVerify) || !cfg.UseAgent || !cfg.KeyboardInteractive {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestLoadMirrorMachineConnectionUsesSecretKeysAndDefaults(t *testing.T) {
	root := t.TempDir()
	_, binding := writeMirrorFixture(t, root)
	writeMachinesFixture(t, root, []map[string]any{{
		"id": "machine-id", "host": binding.Host, "port": binding.Port, "username": binding.Username,
		"credentialBackend": "windows", "passwordSecretKey": "custom-password", "passphraseSecretKey": "custom-passphrase",
	}})
	previous := readMachineSecret
	readMachineSecret = func(key, _ string) string {
		switch key {
		case "custom-password":
			return "password-secret"
		case "custom-passphrase":
			return "passphrase-secret"
		default:
			return ""
		}
	}
	t.Cleanup(func() { readMachineSecret = previous })
	conn, err := LoadMirrorMachineConnection(root, binding)
	if err != nil {
		t.Fatal(err)
	}
	if conn.Config.Password != "password-secret" || conn.Config.Passphrase != "passphrase-secret" {
		t.Fatalf("secrets = %+v", conn.Config)
	}
	if conn.Config.HostKeyMode != string(HostKeyAcceptNew) || conn.Name != binding.Host {
		t.Fatalf("defaults = %+v name=%q", conn.Config, conn.Name)
	}
}

func TestLoadMirrorMachineConnectionRejectsAmbiguousOrUnsupportedBindings(t *testing.T) {
	root := t.TempDir()
	_, binding := writeMirrorFixture(t, root)
	if _, err := LoadMirrorMachineConnection(root, binding); err == nil {
		t.Fatal("missing registry was accepted")
	}
	writeMachinesFixture(t, root, []map[string]any{{
		"id": "other", "host": binding.Host, "port": 22, "username": binding.Username,
	}})
	if _, err := LoadMirrorMachineConnection(root, binding); err == nil || !strings.Contains(err.Error(), "no saved SSH machine") {
		t.Fatalf("wrong identity error = %v", err)
	}
	writeMachinesFixture(t, root, []map[string]any{{
		"id": "jumped", "host": binding.Host, "port": binding.Port, "username": binding.Username,
		"proxy": map[string]any{"host": "bastion.internal"},
	}})
	if _, err := LoadMirrorMachineConnection(root, binding); err == nil || !strings.Contains(err.Error(), "jump hosts") {
		t.Fatalf("proxy error = %v", err)
	}
}

func TestLoadMirrorBindingRejectsMissingHost(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".dsh-remote-meta.json"), []byte(`{"remotePath":"/srv/app"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMirrorBinding(dir); err == nil {
		t.Fatal("hostless mirror binding was accepted")
	}
}
