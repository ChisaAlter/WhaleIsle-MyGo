package sshremote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MirrorBinding is the durable machine/workspace binding recorded in one
// dsh-remote mirror's .dsh-remote-meta.json.
type MirrorBinding struct {
	Host       string
	Port       int
	Username   string
	RemotePath string
}

// MachineConnection is a mirror machine's connection settings after resolving
// the registry's plaintext or OS-stored secrets.
type MachineConnection struct {
	ID     string
	Name   string
	Config TunnelConfig
}

type mirrorMeta struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	RemotePath string `json:"remotePath"`
}

type machineRegistryDocument struct {
	List []machineRecord `json:"list"`
}

type machineRecord struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Host                string `json:"host"`
	Port                int    `json:"port"`
	Username            string `json:"username"`
	Password            string `json:"password"`
	PrivateKeyPath      string `json:"privateKeyPath"`
	Passphrase          string `json:"passphrase"`
	HostKeyMode         string `json:"hostKeyMode"`
	UseAgent            bool   `json:"useAgent"`
	KeyboardInteractive bool   `json:"keyboardInteractive"`
	CredentialBackend   string `json:"credentialBackend"`
	PasswordSecretKey   string `json:"passwordSecretKey"`
	PassphraseSecretKey string `json:"passphraseSecretKey"`
	Proxy               *struct {
		Host string `json:"host"`
	} `json:"proxy"`
}

// LoadMirrorBinding reads the mirror's durable binding. Missing or malformed
// metadata is an error rather than a guess about which machine owns a shell.
func LoadMirrorBinding(mirrorDir string) (MirrorBinding, error) {
	path := filepath.Join(strings.TrimSpace(mirrorDir), ".dsh-remote-meta.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return MirrorBinding{}, err
	}
	var meta mirrorMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return MirrorBinding{}, fmt.Errorf("read mirror binding: %w", err)
	}
	if strings.TrimSpace(meta.Host) == "" {
		return MirrorBinding{}, fmt.Errorf("mirror binding has no host")
	}
	if meta.Port <= 0 {
		meta.Port = 22
	}
	return MirrorBinding{
		Host: meta.Host, Port: meta.Port, Username: meta.Username, RemotePath: meta.RemotePath,
	}, nil
}

// LoadMirrorMachineConnection resolves a mirror binding against the existing
// dsh-remote machines.json under remoteWorkspacesRoot. Identity matching is
// host+port+username, the same key dsh-remote uses for its SSH pool.
func LoadMirrorMachineConnection(remoteWorkspacesRoot string, binding MirrorBinding) (MachineConnection, error) {
	path := filepath.Join(strings.TrimSpace(remoteWorkspacesRoot), "machines.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return MachineConnection{}, err
	}
	var doc machineRegistryDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return MachineConnection{}, fmt.Errorf("read SSH machine registry: %w", err)
	}
	var found *machineRecord
	for i := range doc.List {
		entry := &doc.List[i]
		port := entry.Port
		if port <= 0 {
			port = 22
		}
		if entry.Host == binding.Host && port == binding.Port && entry.Username == binding.Username {
			found = entry
			break
		}
	}
	if found == nil {
		return MachineConnection{}, fmt.Errorf("no saved SSH machine matches %s@%s:%d", binding.Username, binding.Host, binding.Port)
	}
	if found.Proxy != nil && strings.TrimSpace(found.Proxy.Host) != "" {
		return MachineConnection{}, fmt.Errorf("SSH jump hosts are not supported for remote terminal panes")
	}
	secretsDir := filepath.Join(remoteWorkspacesRoot, ".secrets")
	password := found.Password
	if password == "" && found.CredentialBackend != "" && found.CredentialBackend != "plain" {
		password = readMachineSecret(secretKeyOr(found.PasswordSecretKey, found.ID), secretsDir)
	}
	passphrase := found.Passphrase
	if passphrase == "" && found.CredentialBackend != "" && found.CredentialBackend != "plain" {
		passphrase = readMachineSecret(secretKeyOr(found.PassphraseSecretKey, found.ID+".passphrase"), secretsDir)
	}
	mode := found.HostKeyMode
	if strings.TrimSpace(mode) == "" {
		mode = string(HostKeyAcceptNew)
	}
	return MachineConnection{
		ID:   found.ID,
		Name: firstNonEmpty(found.Name, found.Host),
		Config: TunnelConfig{
			Host:                found.Host,
			Port:                portOrDefault(found.Port),
			User:                firstNonEmpty(found.Username, binding.Username),
			IdentityFile:        found.PrivateKeyPath,
			Password:            password,
			Passphrase:          passphrase,
			HostKeyMode:         string(NormalizeHostKeyMode(mode)),
			UseAgent:            found.UseAgent,
			KeyboardInteractive: found.KeyboardInteractive,
		},
	}, nil
}

func secretKeyOr(key, fallback string) string {
	if strings.TrimSpace(key) != "" {
		return strings.TrimSpace(key)
	}
	return fallback
}

func portOrDefault(port int) int {
	if port <= 0 {
		return 22
	}
	return port
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

var readMachineSecret = readDshMachineSecret

func secretAccountName(key string) string {
	var out strings.Builder
	for _, r := range key {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	return out.String()
}
