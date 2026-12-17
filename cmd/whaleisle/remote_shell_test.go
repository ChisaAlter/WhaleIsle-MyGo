package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/dsh"
)

func mirrorTestPaths() (mirrorDir, nested, outside string) {
	mirrorDir = filepath.Join(string(filepath.Separator), "dsh", "remote-workspaces", "host-u-22", "repo")
	nested = filepath.Join(mirrorDir, "sub", "dir")
	outside = filepath.Join(string(filepath.Separator), "dsh", "other")
	return mirrorDir, nested, outside
}

func TestMirrorRemoteCwd(t *testing.T) {
	mirrorDir, nested, outside := mirrorTestPaths()
	t.Run("mirror root", func(t *testing.T) {
		got, err := mirrorRemoteCwd("/srv/repo", mirrorDir, mirrorDir)
		if err != nil || got != "/srv/repo" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("nested workspace", func(t *testing.T) {
		got, err := mirrorRemoteCwd("/srv/repo", mirrorDir, nested)
		if err != nil || got != "/srv/repo/sub/dir" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("trailing slash", func(t *testing.T) {
		got, err := mirrorRemoteCwd("/srv/repo/", mirrorDir, filepath.Join(mirrorDir, "sub"))
		if err != nil || got != "/srv/repo/sub" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("outside mirror rejected", func(t *testing.T) {
		if _, err := mirrorRemoteCwd("/srv/repo", mirrorDir, outside); err == nil {
			t.Fatal("workspace outside the mirror must be rejected")
		}
	})
}

func TestScrubSSHErrorRemovesSecrets(t *testing.T) {
	cfg := sshremote.TunnelConfig{Password: "hunter2secret", Passphrase: "keypass9"}
	err := scrubSSHError(errors.New("auth failed with hunter2secret and keypass9"), cfg)
	if strings.Contains(err.Error(), "hunter2secret") || strings.Contains(err.Error(), "keypass9") {
		t.Fatalf("secrets survived scrubbing: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "auth failed") {
		t.Fatalf("message lost its meaning: %q", err.Error())
	}
}

func TestRemoteShellTargetCacheReadsDiskOncePerWorkspace(t *testing.T) {
	reads := 0
	original := mirrorDisplayName
	mirrorDisplayName = func(string) string {
		reads++
		return "buildbox"
	}
	t.Cleanup(func() { mirrorDisplayName = original })

	root := filepath.Join(string(filepath.Separator), "mirror", "repo")
	other := filepath.Join(string(filepath.Separator), "mirror", "other")
	client := &dsh.Client{}
	cache := &remoteShellTargetCache{}
	first := cache.targetFor(client, root)
	second := cache.targetFor(client, root)
	if first == nil || second == nil {
		t.Fatal("mirror workspace must produce a target")
	}
	if reads != 1 {
		t.Fatalf("label lookup ran %d times for two frames of one workspace", reads)
	}
	if first != second {
		t.Fatal("cache must return the same target for an unchanged workspace")
	}
	cache.targetFor(client, other)
	if reads != 2 {
		t.Fatalf("a new workspace must resolve exactly once more, got %d", reads)
	}
	otherClient := &dsh.Client{}
	cache.targetFor(otherClient, other)
	if reads != 3 {
		t.Fatalf("a new client must resolve exactly once more, got %d", reads)
	}
}

func TestRemoteShellTargetCacheNilClientStaysNil(t *testing.T) {
	cache := &remoteShellTargetCache{}
	root := filepath.Join(string(filepath.Separator), "mirror", "repo")
	if target := cache.targetFor(nil, root); target != nil {
		t.Fatal("nil client must not produce a target")
	}
	if target := cache.targetFor(nil, root); target != nil {
		t.Fatal("nil client must stay cached as no target")
	}
}
