package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/paths"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/ui/diffsurface"
	"whaleisle/internal/ui/i18n"
	remoteui "whaleisle/internal/ui/remote"
	"whaleisle/internal/ui/settings"
)

func TestGitWorkspaceRoutingDoesNotFallBack(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	if err := os.Mkdir(paths.DshHome(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, mode, via string
		status          int
		changeCwd       bool
		wantLocal       bool
	}{
		{name: "owned local session", mode: "local", via: "session-log", status: 200, wantLocal: true},
		{name: "same directory spelling but remote scope", mode: "remote", via: "session", status: 200},
		{name: "server fallback without a found session", mode: "local", via: "query", status: 200},
		{name: "wrong CWD", mode: "local", via: "session", status: 200, changeCwd: true},
		{name: "missing overlay", status: 404},
		{name: "redirect is not followed", status: 302},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newDeliveryScopeFixture(t)
			other := t.TempDir()
			var calls, localReads, localActions atomic.Int32
			f.client.HTTP.Transport = lifecycleRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				if req.Method != http.MethodGet || req.URL.Path != "/api/dsh-remote/resolve-mirror" ||
					req.URL.RawQuery != "sessionId=same-id" || req.Header.Get("Cookie") != f.status.Endpoint.Cookie ||
					req.URL.Host != "127.0.0.1:41373" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				reply := map[string]any{"local": f.cwd, "mode": test.mode, "resolvedVia": test.via, "fallback": test.mode == "local"}
				if test.changeCwd {
					reply["local"] = other
				}
				if test.mode == "remote" {
					reply["remotePath"], reply["mirrorDir"] = "/server/work", f.cwd
				}
				body, _ := json.Marshal(reply)
				h := make(http.Header)
				h.Set("Location", "http://127.0.0.1:41374/must-not-follow")
				return &http.Response{StatusCode: test.status, Header: h, Body: io.NopCloser(strings.NewReader(string(body))), Request: req}, nil
			})
			state := f.state
			cfg, err := config.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			state.cfgStore = cfg
			t.Cleanup(state.gitScope.Clear)
			if source := state.remoteModel(settings.SectionRemoteWorkspace).WorkspaceSource; source != remotestore.WorkspaceSourceUnverified || calls.Load() != 0 {
				t.Fatalf("read-only view started a probe or displayed an unowned source: %v, %d calls", source, calls.Load())
			}

			controller := state.gitController()
			read := func(_ context.Context, root string) (git.RepositoryStatus, error) {
				if root != f.cwd {
					t.Errorf("wrong local repository: %q", root)
				}
				localReads.Add(1)
				return git.RepositoryStatus{Branch: "fixture", IsRepo: true}, nil
			}
			action := func(context.Context) (string, error) {
				localActions.Add(1)
				return "fixture action", nil
			}
			// Unclassified and disconnected paths never gain local authority.
			controller.RefreshWith(f.cwd, read)
			controller.RunRemote("fixture only", f.cwd, action, "ok", "failed")
			if snap := controller.Snapshot(); snap.CheckedRoot != "" || snap.Busy {
				t.Fatal("unclassified scope entered local Git")
			}
			binding := state.captureLocalGitWorkspace(f.cwd, f.store)
			state.gitWorkspaceBlock(f.cwd, f.store, true, true)
			// Observe is keyed by the same owner. This second call can neither
			// issue another request nor replace the first notification.
			owner := remotestore.GitScopeOwner{Client: f.client, Session: "same-id", Root: f.cwd, Home: paths.DshHome(), ProbeSession: true, Epoch: state.remoteWorkspaceLease.Load(), Selection: f.store.ComposerSessionGeneration()}
			state.gitWorkspaceBlock(f.cwd, f.store, true, true)
			deadline := time.Now().Add(2 * time.Second)
			for state.gitScope.Check(owner) == remotestore.GitScopeUnknown && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if calls.Load() != 1 || state.gitScope.Check(owner) == remotestore.GitScopeUnknown {
				t.Fatal("expected exactly one settled typed scope lookup")
			}

			wantSource := remotestore.WorkspaceSourceUnverified
			if test.wantLocal {
				wantSource = remotestore.WorkspaceSourceLocal
			} else if test.mode == "remote" {
				wantSource = remotestore.WorkspaceSourceSSHMirror
			}
			if got := state.remoteModel(settings.SectionRemoteWorkspace).WorkspaceSource; got != wantSource || calls.Load() != 1 {
				t.Fatalf("native source=%v, want %v; scope requests=%d, want exactly one", got, wantSource, calls.Load())
			}
			blocked := state.gitWorkspaceBlock(f.cwd, f.store, true, false)
			if (blocked == "") != test.wantLocal || binding() != test.wantLocal {
				t.Fatalf("local=%v, reason=%q", binding(), blocked)
			}
			controller.RefreshWith(f.cwd, read)
			if test.wantLocal {
				for controller.Snapshot().Branch == "" && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if got := controller.Snapshot().Branch; got != "fixture" || localReads.Load() != 1 {
					t.Fatalf("ordinary local status was lost: %v, %d reads", got, localReads.Load())
				}
				setDeliverableFixtureField(t, f.store, "followGeneration", uint64(18))
				if binding() || state.localGitWorkspaceAllowed(f.cwd) || state.remoteModel(settings.SectionRemoteWorkspace).WorkspaceSource != remotestore.WorkspaceSourceUnverified {
					t.Fatal("previous selection generation was reused")
				}
			} else {
				controller.RunRemote("fixture only", f.cwd, action, "ok", "failed")
				if snap := controller.Snapshot(); snap.CheckedRoot != "" || snap.Busy || localReads.Load() != 0 || localActions.Load() != 0 {
					t.Fatalf("unavailable remote state fell back to local Git: %v", snap)
				}
			}
		})
	}
	t.Run("registered local workspace works before session selection", func(t *testing.T) {
		f := newDeliveryScopeFixture(t)
		setDeliverableFixtureField(t, f.store, "selectedID", "")
		setDeliverableFixtureField(t, f.store, "workspaceReady", true)
		setDeliverableFixtureField(t, f.store, "workspaceID", "registered")
		setDeliverableFixtureField(t, f.store, "cwd", f.cwd)
		field := reflect.ValueOf(f.store).Elem().FieldByName("workspaceMemberships")
		membership := reflect.MakeMap(field.Type())
		row := reflect.New(field.Type().Elem()).Elem()
		row.FieldByName("WorkspaceID").SetString("registered")
		row.FieldByName("Path").SetString(f.cwd)
		membership.SetMapIndex(reflect.ValueOf("registered"), row)
		setDeliverableFixtureField(t, f.store, "workspaceMemberships", membership.Interface())
		f.client.HTTP.Transport = lifecycleRoundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Error("empty session must not query Host or resolve an arbitrary directory")
			return nil, context.Canceled
		})
		t.Cleanup(f.state.gitScope.Clear)
		f.state.gitWorkspaceBlock(f.cwd, f.store, true, true)
		owner := f.state.captureLocalGitWorkspace(f.cwd, f.store)
		deadline := time.Now().Add(2 * time.Second)
		for !owner() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if !owner() {
			t.Fatal("verified local registered workspace was blocked")
		}
		f.state.sup = nil
		if owner() {
			t.Fatal("unowned loopback client was treated as a local Host")
		}
	})
	t.Run("known mirror is not an implicit repository when the overlay is disabled", func(t *testing.T) {
		f := newDeliveryScopeFixture(t)
		mirror := filepath.Join(paths.DshHome(), "remote-workspaces", "fixture", "repo")
		if reason := f.state.gitWorkspaceBlock(mirror, f.store, false, true); reason == "" {
			t.Fatal("mirror was classified as local")
		}
	})
	t.Run("loopback SSH forwarding is shown as SSH, never as cloud or local", func(t *testing.T) {
		f := newDeliveryScopeFixture(t)
		tunnel := sshremote.NewTunnelSession()
		setDeliverableFixtureField(t, tunnel, "cfg", sshremote.TunnelConfig{LocalForward: "41373:127.0.0.1:41374"})
		setDeliverableFixtureField(t, tunnel, "state", sshremote.TunnelConnected)
		f.state.sshTunnel = tunnel
		model := f.state.remoteModel(settings.SectionRemoteWorkspace)
		if model.WorkspaceSource != remotestore.WorkspaceSourceSSHForward || f.state.gitWorkspaceBlock(f.cwd, f.store, true, false) == "" {
			t.Fatalf("forwarded loopback was not identified as SSH: %v", model.WorkspaceSource)
		}
		view := ui.NewTester(func(c *ui.Context) { remoteui.View(c, model) }, 750, 420)
		if !view.HasText(i18n.Pick("SSH 转发范围", "SSH forwarding scope")) ||
			!view.HasText(i18n.Pick("此版本不提供云工作台、云设备信任、凭据同步或会话迁移。SSH 连接和手机遗留记录不代表云账户。",
				"This build does not provide cloud workspaces, cloud device trust, credential sync, or session handoff. SSH connections and old phone records are not cloud accounts.")) ||
			view.HasText(f.status.Endpoint.Cookie) {
			t.Fatal("native Remote settings did not distinguish SSH from cloud safely")
		}
	})
	t.Run("remote Diff never mounts the stale local patch or controls", func(t *testing.T) {
		w := &diffsurface.Workbench{}
		text := "stale local patch"
		root := t.TempDir()
		view := ui.NewTester(func(c *ui.Context) {
			diffsurface.View(c, diffsurface.Model{Workbench: w, WorkspaceRoot: root, Text: &text, Unavailable: "Remote Git unavailable"})
		}, 640, 400)
		if !view.HasText("Remote Git unavailable") || view.HasText(text) || view.HasText(i18n.T(i18n.KeyDiffRefresh)) || w.Root != "" {
			t.Fatal("unavailable remote scope mounted the local Git workbench")
		}
	})
}
