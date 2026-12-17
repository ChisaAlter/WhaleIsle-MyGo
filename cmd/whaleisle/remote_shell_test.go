package main

import (
	"errors"
	"strings"
	"testing"

	"whaleisle/internal/desktop/sshremote"
)

func TestMirrorRemoteCwd(t *testing.T) {
	t.Run("mirror root", func(t *testing.T) {
		got, err := mirrorRemoteCwd("/srv/repo", `C:\dsh\remote-workspaces\host-u-22\repo`, `C:\dsh\remote-workspaces\host-u-22\repo`)
		if err != nil || got != "/srv/repo" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("nested workspace", func(t *testing.T) {
		got, err := mirrorRemoteCwd("/srv/repo", `C:\dsh\remote-workspaces\host-u-22\repo`, `C:\dsh\remote-workspaces\host-u-22\repo\sub\dir`)
		if err != nil || got != "/srv/repo/sub/dir" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("trailing slash", func(t *testing.T) {
		got, err := mirrorRemoteCwd("/srv/repo/", `C:\dsh\remote-workspaces\host-u-22\repo`, `C:\dsh\remote-workspaces\host-u-22\repo\sub`)
		if err != nil || got != "/srv/repo/sub" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("outside mirror rejected", func(t *testing.T) {
		if _, err := mirrorRemoteCwd("/srv/repo", `C:\dsh\remote-workspaces\host-u-22\repo`, `C:\dsh\other`); err == nil {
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
