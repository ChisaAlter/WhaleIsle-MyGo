//go:build windows && settingsacceptance

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	pngcodec "image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/config"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
)

var settingsAcceptanceError error

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == nativeRecoveryFlag {
		os.Exit(0)
	}
	settingsAcceptanceError = nativeSettingsAcceptance()
	os.Exit(m.Run())
}
func TestNativeSettingsAcceptance(t *testing.T) {
	if settingsAcceptanceError != nil {
		t.Fatal(settingsAcceptanceError)
	}
}

func settingsQAWait(what string, ready func() bool) error {
	return settingsQAWaitFor(what, 20*time.Second, ready)
}
func settingsQAWaitFor(what string, duration time.Duration, ready func() bool) error {
	deadline := time.Now().Add(duration)
	for time.Now().Before(deadline) {
		if ready() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("settings QA readiness: %s", what)
}

func nativeSettingsAcceptance() error {
	out, workspace := os.Getenv("WHALEISLE_SETTINGS_QA_OUT"), os.Getenv("WHALEISLE_SETTINGS_QA_WORKSPACE")
	data := os.Getenv(paths.EnvUserData)
	if !isolatedDesktopRun() || !filepath.IsAbs(out) || !filepath.IsAbs(workspace) || !filepath.IsAbs(data) {
		return fmt.Errorf("explicit owned settings QA paths required")
	}
	userConfigBase, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	canonicalData, err := launcherctl.ValidateIsolatedUserDataDir(data, userConfigBase)
	if err != nil {
		return err
	}
	data = canonicalData
	out, err = launcherctl.ValidateIsolatedOwnedPath(out, userConfigBase)
	if err != nil {
		return err
	}
	workspace, err = launcherctl.ValidateIsolatedOwnedPath(workspace, userConfigBase)
	if err != nil {
		return err
	}
	credPath, err := launcherctl.ValidatePathWithinRoot(filepath.Join(data, "credentials.json"), data)
	if err != nil {
		return err
	}
	if _, err := os.Stat(credPath); !os.IsNotExist(err) {
		return fmt.Errorf("settings QA requires no credential document")
	}
	cfg, err := config.Open(data)
	if err != nil {
		return err
	}
	if err = cfg.Update(func(v *config.Config) {
		v.Workspace, v.Host, v.Port, v.Locale = workspace, "127.0.0.1", 32185, "en"
		v.NodeBin = os.Getenv("WHALEISLE_NODE")
		v.HarnessAutoRestart = false
		v.AutoDownloadUpdates = false
	}); err != nil {
		return err
	}
	result := make(chan error, 1)
	finish := func(err error) {
		result <- err
		state.mu.Lock()
		sup := state.sup
		state.mu.Unlock()
		if sup != nil {
			sup.Stop()
		}
		state.mu.Lock()
		state.quitting = true
		state.quitCleanupFinished = true
		state.mu.Unlock()
		mygo.App.Quit()
	}
	go func() {
		if err := settingsQAWaitFor("production Host/mux/workspace", 105*time.Second, func() bool {
			state.mu.Lock()
			win, status, sessions, mux := state.win, state.bootStatus, state.sessions, state.dshMuxReady
			state.mu.Unlock()
			if win == nil || status.State != harness.Ready || sessions == nil || !mux {
				return false
			}
			snap := sessions.Snapshot()
			return snap.ClientReady && snap.WorkspaceReady && !snap.ListLoading && snap.ListErr == nil
		}); err != nil {
			finish(err)
			return
		}
		state.revealMainConversation()
		state.mu.Lock()
		win := state.win
		state.mu.Unlock()
		// The rail must fit without scrolling: entries below the fold exist in
		// the tester tree but their coordinates are clipped away visually, so
		// clicks on them land on the modal mask instead.
		win.SetContentSize(1185, 1150)
		win.ShowInactive()
		var tt *ui.Tester
		initialWidth, initialHeight := win.ContentSize()
		mygo.RunOnMain(func() { tt = ui.NewTester(mainView, initialWidth, initialHeight) })
		proofs := []map[string]any{}
		action := func(fn func() error) error {
			var err error
			mygo.RunOnMain(func() { err = fn() })
			win.Invalidate()
			return err
		}
		click := func(label string) error { return action(func() error { return tt.Click(label) }) }
		// Several rail labels also name background workspace controls. Start at
		// the unique General rail control and use the actual focus order, so an
		// unscoped label lookup cannot accidentally dismiss the modal mask.
		navigate := func(page string) error {
			allowed := map[string]bool{"Appearance": true, "Interface": true, "Plugins": true, "Skills": true, "MCP": true, "About": true}
			if !allowed[page] {
				return fmt.Errorf("unapproved settings page %q", page)
			}
			return action(func() error {
				// Rail labels can also name background workspace controls
				// ("Plugins" is both a rail page and a global panel). The modal
				// paints above the shell, so the last match in paint order is
				// the rail control. Labels follow the production rail, which
				// uses richer names than the page keys.
				railLabels := map[string]string{"Appearance": "Appearance", "Interface": "Interface settings", "Plugins": "Built-in plugins", "Skills": "Skills", "MCP": "MCP", "About": "About"}
				label := railLabels[page]
				if label == "" {
					label = page
				}
				tt.Frame()
				railRect, hasRail := tt.Find("Settings navigation")
				if !hasRail {
					railRect, hasRail = tt.Find("设置导航")
				}
				findRailMatch := func() (ui.Rect, bool) {
					all := tt.FindAll(label)
					if hasRail {
						for i := len(all) - 1; i >= 0; i-- {
							if all[i].X >= railRect.X-2 && all[i].X+all[i].W <= railRect.X+railRect.W+2 {
								return all[i], true
							}
						}
					}
					if len(all) == 0 {
						return ui.Rect{}, false
					}
					return all[len(all)-1], true
				}
				r, ok := findRailMatch()
				if !ok {
					return fmt.Errorf("rail control %q not visible", label)
				}
				// Entries outside the rail scroll viewport exist in the layout
				// tree but are clipped visually, so clicking them misses the
				// rail. Use the rail's actual clipped viewport when available;
				// wheel-sign is probe-and-flip so neither direction is assumed.
				_, wh := win.ContentSize()
				minY, maxY := float32(4), float32(wh)-24
				scrollX, scrollY := float32(230), float32(300)
				if hasRail && railRect.W > 0 && railRect.H > 0 {
					minY, maxY = railRect.Y+4, railRect.Y+railRect.H-4
					scrollX, scrollY = railRect.X+railRect.W/2, railRect.Y+railRect.H/2
				}
				distOut := func(rect ui.Rect) float32 {
					if rect.Y < minY {
						return minY - rect.Y
					}
					if rect.Y+rect.H > maxY {
						return (rect.Y + rect.H) - maxY
					}
					return 0
				}
				dy := float32(-240)
				for i := 0; i < 12 && distOut(r) > 0; i++ {
					beforeDist := distOut(r)
					tt.Scroll(scrollX, scrollY, 0, dy)
					tt.Frame()
					r, ok = findRailMatch()
					if !ok {
						return fmt.Errorf("rail control %q lost after scroll", label)
					}
					if distOut(r) >= beforeDist {
						dy = -dy
					}
				}
				if distOut(r) > 0 {
					return fmt.Errorf("rail control %q still outside rail fold [y=%v..%v] at y=%v..%v", label, minY, maxY, r.Y, r.Y+r.H)
				}
				tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
				state.mu.Lock()
				active := map[string]bool{"Appearance": state.settingsAppearanceActive, "Interface": state.settingsInterfaceActive, "Plugins": state.settingsPluginsActive, "Skills": state.settingsSkillsActive, "MCP": state.settingsMCPActive, "About": state.settingsAboutActive}[page]
				open := state.currentRoute().IsSettings()
				state.mu.Unlock()
				if !open || !active {
					return fmt.Errorf("production settings route not active: %s", page)
				}
				return nil
			})
		}
		if only := os.Getenv("WHALEISLE_SETTINGS_QA_ONLY"); only != "" {
			if only != "narrow" {
				finish(fmt.Errorf("unapproved settings-only mode"))
				return
			}
			finish(settingsQANarrowDiagnostic(win, tt, out, action, navigate))
			return
		}
		capture := func(name string, previous []byte) ([]byte, error) {
			var png []byte
			// This is an observation after normal painting, not native input proof.
			win.Invalidate()
			time.Sleep(time.Second)
			err := settingsQAWait("native painted "+name, func() bool {
				var captureErr error
				png, captureErr = win.CapturePage()
				if captureErr != nil || len(png) == 0 || bytes.Equal(png, previous) {
					return false
				}
				_, err := pngcodec.DecodeConfig(bytes.NewReader(png))
				if err != nil {
					return false
				}
				return true
			})
			if err != nil {
				return nil, err
			}
			pngOut, pErr := launcherctl.ValidatePathWithinRoot(filepath.Join(out, name+".png"), out)
			if pErr != nil {
				return nil, pErr
			}
			if err = os.WriteFile(pngOut, png, 0600); err != nil {
				return nil, err
			}
			cfg, err := pngcodec.DecodeConfig(bytes.NewReader(png))
			if err != nil {
				return nil, err
			}
			w, h := win.ContentSize()
			bounds := map[string]ui.Rect{}
			mygo.RunOnMain(func() {
				tt.Frame()
				for _, label := range []string{"General", "Appearance", "Interface", "Skills", "MCP", "About", i18n.T(i18n.KeySettingsBack)} {
					if rect, ok := tt.Find(label); ok {
						bounds[label] = rect
					}
				}
			})
			proofs = append(proofs, map[string]any{"name": name, "nativePNG": name + ".png", "contentSizeDIP": []int{w, h}, "imagePixels": []int{cfg.Width, cfg.Height}, "sha256": fmt.Sprintf("%x", sha256.Sum256(png)), "productionMainViewTesterBoundsDIP": bounds, "boundsLayer": "headless production mainView; not native node bounds", "paintGate": "normal public window painting; native contents require visual review"})
			return png, nil
		}
		baseline, err := win.CapturePage()
		if err != nil {
			finish(err)
			return
		}
		// The first paint of a hidden window only starts the transition off the
		// startup loading page; later frames show the real chrome. The production
		// settings entry is the sidebar account menu: open it, then choose the
		// exact "Settings" item, the same path a user takes.
		openSettings := func() error {
			if err := settingsQAWait("account menu visible", func() bool {
				visible := false
				mygo.RunOnMain(func() { tt.Frame(); _, visible = tt.Find("Settings & account") })
				win.Invalidate()
				return visible
			}); err != nil {
				return err
			}
			if err := click("Settings & account"); err != nil {
				return err
			}
			// Menus render on their own tester surface rather than the label
			// tree, so choose the item through the menu API once it opens.
			var chooseErr error
			if err := settingsQAWait("settings menu item chosen", func() bool {
				mygo.RunOnMain(func() { chooseErr = tt.ChooseMenuItem("Settings") })
				win.Invalidate()
				return chooseErr == nil
			}); err != nil {
				if chooseErr != nil {
					return chooseErr
				}
				return err
			}
			return nil
		}
		if err = openSettings(); err != nil {
			texts := []string{}
			mygo.RunOnMain(func() { tt.Frame(); texts = tt.Texts() })
			finish(fmt.Errorf("%w; visible texts: %q", err, texts))
			return
		}
		if err = settingsQAWait("real settings describe", func() bool {
			state.mu.Lock()
			store := state.settings
			state.mu.Unlock()
			if store == nil {
				return false
			}
			snap := store.Snapshot().Value
			return !snap.Loading && len(snap.Namespaces) > 0 && snap.Err == ""
		}); err != nil {
			finish(err)
			return
		}
		last, err := capture("general-wide", baseline)
		if err != nil {
			finish(err)
			return
		}
		for _, page := range []string{"Appearance", "Interface", "Plugins", "Skills", "MCP", "About"} {
			if err = navigate(page); err != nil {
				finish(fmt.Errorf("%s navigation: %w", page, err))
				return
			}
			if page == "Plugins" {
				err = settingsQAWait("real plugin inventory", func() bool {
					s := state.marketCoordinator().Inventory().Snapshot().Value
					return s.Ready && !s.Busy && s.Err == nil
				})
			} else if page == "MCP" {
				err = settingsQAWait("real MCP empty catalog", func() bool {
					s := state.mcpController().Snapshot()
					return s.Ready && !s.Busy && s.Err == "" && len(s.Rows) == 0
				})
			}
			if err != nil {
				finish(err)
				return
			}
			last, err = capture(page+"-wide", last)
			if err != nil {
				finish(err)
				return
			}
		}
		// Close through the actual production modal callback; keyboard/focus
		// assertions belong to the Tester layer, not an OS input claim.
		if err = action(func() error { tt.Key(0, ui.KeyEscape); return nil }); err != nil {
			finish(err)
			return
		}
		closed := !state.currentRoute().IsSettings()
		focused := false
		mygo.RunOnMain(func() { tt.Frame(); focused = tt.Focused("Settings & account") })
		if !closed || !focused {
			finish(fmt.Errorf("production mainView dismissal: closed=%v openerFocus=%v", closed, focused))
			return
		}
		last, err = capture("workspace-return", last)
		if err != nil {
			finish(err)
			return
		}
		if err = openSettings(); err != nil {
			texts := []string{}
			mygo.RunOnMain(func() { tt.Frame(); texts = tt.Texts() })
			finish(fmt.Errorf("reopen: %w; visible texts: %q", err, texts))
			return
		}
		// The SDK minimum may clamp the requested narrow size: record actual DIP.
		win.SetContentSize(620, 520)
		w, h := win.ContentSize()
		mygo.RunOnMain(func() { tt.SetSize(w, h) })
		win.Invalidate()
		last, err = capture("general-narrow", last)
		if err != nil {
			finish(err)
			return
		}
		for _, page := range []string{"Appearance", "Interface", "MCP"} {
			if err = navigate(page); err != nil {
				finish(err)
				return
			}
			last, err = capture(page+"-narrow", last)
			if err != nil {
				finish(err)
				return
			}
		}
		// Create a genuine read error only by stopping this run's owned Host.
		state.mu.Lock()
		sup := state.sup
		state.mu.Unlock()
		if sup != nil {
			sup.Stop()
		}
		if err = settingsQAWait("owned Host fully detached before error read", func() bool {
			state.dshMu.Lock()
			detached := state.dshClient == nil
			state.dshMu.Unlock()
			state.mu.Lock()
			muxReady := state.dshMuxReady
			state.mu.Unlock()
			return detached && !muxReady
		}); err != nil {
			finish(err)
			return
		}
		state.refreshMCPController()
		if err = settingsQAWait("actual offline MCP read error", func() bool { s := state.mcpController().Snapshot(); return !s.Busy && s.Err != "" }); err != nil {
			finish(err)
			return
		}
		last, err = capture("MCP-offline-error", last)
		if err != nil {
			finish(err)
			return
		}
		_ = last
		state.mu.Lock()
		setStore := state.settings
		sessions := state.sessions
		state.mu.Unlock()
		skillCount := len(sessions.Snapshot().SkillCatalog.Skills)
		proof := map[string]any{"layer": "real production native mainView and Host; production callbacks driven by public ui.Tester", "captures": proofs, "describedNamespacesAfterOwnedHostStop": len(setStore.Snapshot().Value.Namespaces), "skillRows": skillCount, "focusReturnLayer": "production mainView ui.Tester only", "openerFocusRestored": focused, "nativeKeyboardFocusVerified": false, "modelRequests": 0, "settingsMutations": 0, "promptCalls": 0, "externalLinksOpened": false, "credentialDocumentAbsent": true, "originalPixelParityClaim": false, "nativeScreenshotsRequireIndependentVisualReview": true, "notVerified": []string{"Models/model discovery", "Account/sign-in", "Credentials and secret reveal", "remote authorization", "public market network/install", "update checking/install", "OS keyboard focus/IME", "scrolling all subpage content through native input"}}
		raw, _ := json.MarshalIndent(proof, "", "  ")
		nativeOut, nErr := launcherctl.ValidatePathWithinRoot(filepath.Join(out, "settings-native.json"), out)
		if nErr != nil {
			finish(nErr)
			return
		}
		finish(os.WriteFile(nativeOut, append(raw, '\n'), 0600))
	}()
	main()
	select {
	case err := <-result:
		return err
	case <-time.After(10 * time.Second):
		return fmt.Errorf("desktop exited before settings proof")
	}
}

// Resume only the unresolved narrow cases. Captures are diagnostic observations,
// not assertions that a pixel color or the Tester proves native input/focus.
func settingsQANarrowDiagnostic(win *mygo.Window, tt *ui.Tester, out string, action func(func() error) error, navigate func(string) error) error {
	if err := action(func() error { return tt.Click("Settings") }); err != nil {
		return err
	}
	if err := settingsQAWait("settings describe for narrow resume", func() bool {
		state.mu.Lock()
		s := state.settings
		state.mu.Unlock()
		return s != nil && !s.Snapshot().Value.Loading && len(s.Snapshot().Value.Namespaces) > 0
	}); err != nil {
		return err
	}
	win.SetContentSize(620, 520)
	w, h := win.ContentSize()
	mygo.RunOnMain(func() { tt.SetSize(w, h) })
	observations := []map[string]any{}
	observe := func(page string) error {
		win.Invalidate()
		for _, delay := range []time.Duration{0, 300 * time.Millisecond, 700 * time.Millisecond} {
			if delay > 0 {
				time.Sleep(delay)
			}
			png, err := win.CapturePage()
			if err != nil {
				return err
			}
			name := fmt.Sprintf("%s-native-%d.png", page, delay.Milliseconds())
			outFile, pErr := launcherctl.ValidatePathWithinRoot(filepath.Join(out, name), out)
			if pErr != nil {
				return pErr
			}
			if err = os.WriteFile(outFile, png, 0600); err != nil {
				return err
			}
		}
		var reference bytes.Buffer
		var bounds ui.Rect
		var focused bool
		mygo.RunOnMain(func() {
			tt.Frame()
			bounds, _ = tt.Find(page)
			focused = tt.Focused(page)
			_ = pngcodec.Encode(&reference, tt.Image())
		})
		refFile, rErr := launcherctl.ValidatePathWithinRoot(filepath.Join(out, page+"-reference.png"), out)
		if rErr != nil {
			return rErr
		}
		if err := os.WriteFile(refFile, reference.Bytes(), 0600); err != nil {
			return err
		}
		observations = append(observations, map[string]any{"page": page, "actualContentSizeDIP": []int{w, h}, "testerTargetNodeBoundsDIP": bounds, "testerTargetFocused": focused, "nativeKeyboardFocusVerified": false, "nativeCapturesAreObservationsRequiringVisualReview": true, "timing": "0ms,300ms,1000ms cumulative after Invalidate"})
		return nil
	}
	for _, page := range []string{"Appearance", "Interface", "MCP"} {
		if err := navigate(page); err != nil {
			return err
		}
		if page == "MCP" {
			if err := settingsQAWait("real empty MCP read", func() bool {
				s := state.mcpController().Snapshot()
				return s.Ready && !s.Busy && s.Err == "" && len(s.Rows) == 0
			}); err != nil {
				return err
			}
		}
		if err := observe(page); err != nil {
			return err
		}
	}
	state.mu.Lock()
	sup := state.sup
	state.mu.Unlock()
	if sup != nil {
		sup.Stop()
	}
	if err := settingsQAWait("owned Host detached", func() bool {
		state.dshMu.Lock()
		detached := state.dshClient == nil
		state.dshMu.Unlock()
		state.mu.Lock()
		ready := state.dshMuxReady
		state.mu.Unlock()
		return detached && !ready
	}); err != nil {
		return err
	}
	state.refreshMCPController()
	if err := settingsQAWait("current controller offline error", func() bool { s := state.mcpController().Snapshot(); return !s.Busy && s.Err != "" }); err != nil {
		return err
	}
	if err := observe("MCP-offline"); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(map[string]any{"mode": "narrow-only resumed owned profile", "observations": observations, "controllerRoutesVerified": true, "nativeScreenshotsRequireIndependentVisualReview": true, "nativeKeyboardFocusVerified": false, "settingsMutations": 0, "promptCalls": 0, "modelDiscoveryActionInvoked": false, "publicNativeAPIOnly": true, "offlineControllerError": state.mcpController().Snapshot().Err}, "", "  ")
	diagOut, dErr := launcherctl.ValidatePathWithinRoot(filepath.Join(out, "settings-narrow-diagnostic.json"), out)
	if dErr != nil {
		return dErr
	}
	return os.WriteFile(diagOut, append(raw, '\n'), 0600)
}
