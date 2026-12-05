//go:build windows && nativeacceptance

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	pngcodec "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/app/updater"
	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/store/session"
)

// This opt-in check runs the real desktop startup and real Host, with the
// production view, in a hidden window. Its caller must create a fresh isolated
// data directory and explicitly select a verified runtime. It never imports
// installed credentials or sends a prompt.
var nativeAcceptanceError error

func nativeAcceptancePreferences(sessions *session.Store) error {
	external, err := config.Open(paths.UserDataDir())
	if err != nil {
		return err
	}
	wantTray := !external.Get().CloseToTray
	if err = external.Update(func(c *config.Config) { c.CloseToTray = wantTray }); err != nil {
		return err
	}
	before := sessions.Snapshot().WorkspaceLayout.GroupBy
	mode := "flat"
	if before == mode {
		mode = "workspace"
	}
	for _, group := range []string{mode, before} {
		sessions.SetWorkspaceGrouping(group)
		deadline := time.Now().Add(8 * time.Second)
		persisted := false
		for time.Now().Before(deadline) {
			if e := sessions.Snapshot().WorkspaceLayout.PreferenceError; e != "" {
				return fmt.Errorf("production view preference write failed: %s", e)
			}
			fresh, e := config.Open(paths.UserDataDir())
			if e != nil {
				return e
			}
			prefs, e := fresh.WorkspaceNavigationPreferences(sessions.WorkspaceLayoutScope())
			if e != nil {
				return e
			}
			if prefs.GroupBy == group {
				if fresh.Get().CloseToTray != wantTray {
					return fmt.Errorf("view write overwrote independent config edit")
				}
				persisted = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !persisted {
			return fmt.Errorf("production view preference write did not persist")
		}
	}
	return nil
}

// These reads exercise served namespaces used by the full desktop. Each result
// stays separate from window acceptance and never triggers install/run actions.
func nativeAcceptanceReadSmoke(client *dsh.Client) map[string]any {
	out := map[string]any{}
	for _, method := range []string{"settings/describe", "pluginManager/listBundles", "schedule/catalog"} {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		var value json.RawMessage
		err := client.Call(ctx, method, nil, &value)
		cancel()
		item := map[string]any{"pass": err == nil, "responseBytes": len(value)}
		if err != nil {
			item["error"] = err.Error()
		}
		out[method] = item
	}
	return out
}

func stopNativeAcceptance() {
	state.mu.Lock()
	state.quitting = true
	sup := state.sup
	win := state.win
	state.mu.Unlock()
	if sup != nil {
		sup.Stop()
	}
	// This startup check owns a hidden window and does not exercise the
	// protected user-quit flow. Destroy it for teardown: OnClose correctly
	// rejects Quit while quitCleanupFinished is false.
	if win != nil {
		win.Destroy()
	}
	mygo.App.Quit()
}

// MyGo requires App.Run on the process main goroutine; testing.T runs its body
// on a worker. TestMain keeps the production entry point on that required thread.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == nativeRecoveryFlag {
		os.Exit(0)
	}
	if a2 := os.Getenv("WHALEISLE_ACCEPTANCE_A2_OUTPUT"); a2 != "" {
		nativeAcceptanceError = runNativeA2Desktop(a2)
	} else if reconnect := os.Getenv("WHALEISLE_ACCEPTANCE_RECONNECT_OUTPUT"); reconnect != "" {
		nativeAcceptanceError = runNativeReconnectDesktop(reconnect)
	} else if os.Getenv("WHALEISLE_ACCEPTANCE_OUTPUT") != "" {
		nativeAcceptanceError = runNativeCoreRecoveryDesktop()
	}
	os.Exit(m.Run())
}

func TestNativeCoreRecoveryDesktop(t *testing.T) {
	if os.Getenv("WHALEISLE_ACCEPTANCE_OUTPUT") == "" {
		t.Fatal("explicit acceptance invocation required")
	}
	if nativeAcceptanceError != nil {
		t.Fatal(nativeAcceptanceError)
	}
}

func runNativeCoreRecoveryDesktop() error {
	data := os.Getenv(paths.EnvUserData)
	if !isolatedDesktopRun() || !filepath.IsAbs(data) || os.Getenv("WHALEISLE_VENDOR") == "" {
		return fmt.Errorf("explicit isolated data and verified vendor are required")
	}
	userConfigBase, cfgErr := os.UserConfigDir()
	if cfgErr != nil {
		return cfgErr
	}
	canonicalData, valErr := launcherctl.ValidateIsolatedUserDataDir(data, userConfigBase)
	if valErr != nil {
		return valErr
	}
	if err := os.Setenv(paths.EnvUserData, canonicalData); err != nil {
		return err
	}
	if os.Getenv(updater.EnvDisableAutoUpdate) == "" {
		_ = os.Setenv(updater.EnvDisableAutoUpdate, "1")
	}
	out := os.Getenv("WHALEISLE_ACCEPTANCE_OUTPUT")
	if !filepath.IsAbs(out) {
		return fmt.Errorf("absolute acceptance output required")
	}
	outDir, outErr := launcherctl.ValidateIsolatedOwnedPath(filepath.Dir(out), userConfigBase)
	if outErr != nil {
		return outErr
	}
	out, outErr = launcherctl.ValidatePathWithinRoot(out, outDir)
	if outErr != nil {
		return outErr
	}
	metaOut, outErr := launcherctl.ValidatePathWithinRoot(out+".json", outDir)
	if outErr != nil {
		return outErr
	}
	result := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(100 * time.Second)
		revealed := false
		requestedSelection := false
		selection := os.Getenv("WHALEISLE_ACCEPTANCE_SESSION")
		for time.Now().Before(deadline) {
			state.mu.Lock()
			win, status, sessions, muxReady := state.win, state.bootStatus, state.sessions, state.dshMuxReady
			state.mu.Unlock()
			if status.State == harness.Failed {
				result <- fmt.Errorf("isolated desktop Host failed: %v", status.Err)
				stopNativeAcceptance()
				return
			}
			if win != nil && status.State == harness.Ready {
				// Same route change as closing the launcher after its Host is ready.
				if !revealed {
					state.revealMainConversation()
					revealed = true
				}
				if sessions == nil {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				snap := sessions.Snapshot()
				if !muxReady || !snap.ClientReady || snap.ListLoading || !snap.WorkspaceReady {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				if snap.ListErr != nil {
					result <- fmt.Errorf("isolated session list failed: %s", snap.ListErr.SentenceText())
					stopNativeAcceptance()
					return
				}
				if selection != "" {
					if !requestedSelection {
						sessions.Select(selection)
						requestedSelection = true
						continue
					}
					if snap.HistoryError != nil || snap.GoalReadError != nil {
						result <- fmt.Errorf("isolated selected history or goal read failed")
						stopNativeAcceptance()
						return
					}
					if snap.SelectedID != selection || !snap.HistoryReady || snap.HistoryLoading {
						time.Sleep(100 * time.Millisecond)
						continue
					}
					if len(snap.Messages) == 0 || snap.PromptBusy {
						result <- fmt.Errorf("isolated persisted selection has no messages or is unexpectedly running")
						stopNativeAcceptance()
						return
					}
				}
				time.Sleep(700 * time.Millisecond)
				if strings.HasPrefix(sessions.Snapshot().LastAction, "workspace follow:") {
					result <- fmt.Errorf("workspace follow error remains in the ready desktop")
					stopNativeAcceptance()
					return
				}
				state.dshMu.Lock()
				client := state.dshClient
				state.dshMu.Unlock()
				if client == nil {
					result <- fmt.Errorf("ready desktop has no client")
					stopNativeAcceptance()
					return
				}
				reads := nativeAcceptanceReadSmoke(client)
				preferencesVerified := false
				if os.Getenv("WHALEISLE_ACCEPTANCE_PREFERENCES") == "1" {
					if err := nativeAcceptancePreferences(sessions); err != nil {
						result <- err
						stopNativeAcceptance()
						return
					}
					preferencesVerified = true
				}
				png, err := win.CapturePage()
				contentWidth, contentHeight := win.ContentSize()
				windowWidth, windowHeight := win.Size()
				imageSize, decodeErr := pngcodec.DecodeConfig(bytes.NewReader(png))
				if err == nil {
					err = decodeErr
				}
				if err == nil {
					err = os.WriteFile(out, png, 0o600)
				}
				if err == nil {
					meta, _ := json.MarshalIndent(map[string]any{"host": "ready", "mux": "ready", "sessionList": "ready", "workspace": "ready", "historyReady": snap.HistoryReady, "messageCount": len(snap.Messages), "preferencesConcurrentEdit": preferencesVerified, "readSmoke": reads, "contentSizeDIP": []int{contentWidth, contentHeight}, "windowSizeDIP": []int{windowWidth, windowHeight}, "imagePixels": []int{imageSize.Width, imageSize.Height}, "windowHidden": true, "view": "production mainView", "data": "isolated profile", "modelRequests": 0}, "", "  ")
					err = os.WriteFile(metaOut, meta, 0o600)
				}
				result <- err
				stopNativeAcceptance()
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		result <- fmt.Errorf("isolated desktop readiness timeout")
		stopNativeAcceptance()
	}()
	main()
	select {
	case err := <-result:
		return err
	case <-time.After(2 * time.Second):
		return fmt.Errorf("desktop exited before readiness")
	}
}
