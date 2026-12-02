package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"log"
	"os"
	"path/filepath"
	"strings"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/paths"
	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/settings"
	"whaleisle/internal/ui/theme"
)

func (s *mainState) wallpaperEditor() *settings.WallpaperEditor {
	if s.wallpaperControls != nil {
		return s.wallpaperControls
	}
	if s.cfgStore == nil {
		return nil
	}
	p, err := s.cfgStore.WallpaperBackground()
	// A fresh profile starts on the product's dark appearance with the default
	// aurora background, matching the shipped Electron first-run look. Saved
	// profiles keep whatever they already stored.
	if !s.cfgStore.HasWallpaperBackground() {
		p = theme.FirstRunAppearance()
	}
	g := settings.NewWallpaperEditor(p, filepath.Join(paths.UserDataDir(), "wallpapers"), func(p wallpapers.Preferences) error {
		if s.hostAppearanceAccepted {
			if s.hostAppearance == nil {
				return fmt.Errorf("%s", i18n.T(i18n.KeyCmdHostAppearanceUnavailable))
			}
			return s.hostAppearance.SaveBackground(p)
		}
		return s.cfgStore.SaveWallpaperBackground(p)
	}, func(path string) error {
		if s.hostAppearanceAccepted {
			if s.hostAppearance == nil {
				return fmt.Errorf("%s", i18n.T(i18n.KeyCmdHostAppearanceUnavailable))
			}
			// Host owns the image and its optimistic revision. Do not publish
			// a local config mirror before that write is accepted.
			if err := s.hostAppearance.ApplyWallpaper(path); err != nil {
				return err
			}
			if path == "" {
				if s.cfgStore != nil {
					if err := s.cfgStore.Update(func(cfg *config.Config) { cfg.WallpaperPath = "" }); err != nil {
						return err
					}
				}
				s.mu.Lock()
				s.hostWallpaperImage = ""
				s.desktopDraft.wallpaperPath = ""
				s.mu.Unlock()
			}
			return nil
		}
		if err := s.cfgStore.Update(func(cfg *config.Config) { cfg.WallpaperPath = path }); err != nil {
			return err
		}
		s.mu.Lock()
		s.desktopDraft.wallpaperPath = path
		s.mu.Unlock()
		return nil
	}, func(task func() func()) {
		go func() {
			done := task()
			s.mu.Lock()
			win := s.win
			s.mu.Unlock()
			if win != nil {
				win.Update(done)
			}
		}()
	})
	g.Pending = s.hostAppearancePending
	g.ImageSource = func() string { return s.resolvedWallpaperPath(s.desktopDraft.wallpaperPath) }
	g.EffectiveImage = func(p wallpapers.Preferences) string {
		return s.resolvedWallpaperPathFor(s.desktopDraft.wallpaperPath, p)
	}
	if err != nil {
		g.Status = errcopy.Sentence(err)
	}
	s.wallpaperControls = g
	return g
}
func (s *mainState) wallpaperSettings(visible bool) *settings.WallpaperEditor {
	s.wallpaperVisible = visible
	return s.wallpaperEditor()
}
func (s *mainState) beginWallpaperFrame() { s.wallpaperVisible = false }
func (s *mainState) endWallpaperFrame() {
	if !s.wallpaperVisible && s.wallpaperControls != nil {
		s.wallpaperControls.Hide()
	}
}

// wallpaperSourcePath picks the image the window backdrop paints: an accepted
// Host appearance owns the value only when the Host actually has a wallpaper;
// otherwise MyGo's own goWallpaperPath (the seeded-fixture field) stays in
// force. Blindly preferring the Host value dropped a seeded config wallpaper as
// soon as an empty Host theme arrived.
func wallpaperSourcePath(hostAccepted bool, hostImage, configPath string) string {
	if hostAccepted {
		if image := strings.TrimSpace(hostImage); image != "" {
			return image
		}
	}
	return strings.TrimSpace(configPath)
}

// wallpaperBackdropPrefs preserves a resolved Host or saved local effect;
// an unset local effect keeps the flat fallback.
func wallpaperBackdropPrefs(path string, prefs wallpapers.Preferences) wallpapers.Preferences {
	return wallpapers.NormalizeEffect(path, prefs)
}

func (s *mainState) currentWallpaperConfigPath() string {
	s.mu.Lock()
	cfgStore := s.cfgStore
	s.mu.Unlock()
	if cfgStore == nil {
		return ""
	}
	cfg := s.effectiveConfigFor(cfgStore)
	path, _ := theme.WindowWallpaperPath(cfg.WallpaperPath)
	return path
}

func (s *mainState) resolvedWallpaperPath(path string) string {
	prefs := wallpapers.Defaults()
	if g := s.wallpaperControls; g != nil {
		prefs = g.EffectivePreferences()
	}
	return s.resolvedWallpaperPathFor(path, prefs)
}

func (s *mainState) resolvedWallpaperPathFor(path string, prefs wallpapers.Preferences) string {
	path = wallpaperSourcePath(s.hostAppearanceAccepted, s.hostWallpaperImage, path)
	if strings.TrimSpace(path) == "" {
		p := theme.RenderPreferences()
		// Theme.IsDark waits for the native app loop. Render-policy callers can
		// run before that loop exists, just like activeSkin's headless path.
		systemDark := false
		if mygo.App.IsReady() {
			systemDark = mygo.Theme.IsDark()
		}
		dark := theme.ResolveWithSystem(s.themeID, systemDark).Scheme == theme.SchemeDark
		id := p.Light
		if dark {
			id = p.Dark
		}
		if prefs.SkinWallpaperEnabled {
			path = p.Family(id).Wallpaper
		}
	}
	return path
}

// flatDarkCanvasPreview reports whether the window itself should be opaque with
// the masked canvas: dark scheme, no wallpaper and no explicit gradient.
func flatDarkCanvasPreview(cfgStore *config.Store, cfg config.Config, th theme.Theme) bool {
	dark := th.Scheme == theme.SchemeDark || (th.Scheme != theme.SchemeLight && mygo.Theme.IsDark())
	if !dark || strings.TrimSpace(cfg.WallpaperPath) != "" {
		return false
	}
	if cfgStore != nil {
		if prefs, err := cfgStore.WallpaperBackground(); err == nil {
			return wallpapers.NormalizeEffect("", prefs).Effect != "gradient"
		}
	}
	return true
}

// wallpaperCanvasFill is the colour painted under everything else. Dark, no
// wallpaper and no explicit gradient sits under the native bg-mask-1, so the
// canvas reads ~12,12,12 instead of the raw 21,21,23 token; panels keep their
// own tokens because only this canvas is masked.
// wallpaperCanvasFlatFor decides the flat masked canvas from the stored config
// only, so the render route does not depend on the settings editor being built.
func (s *mainState) wallpaperCanvasFlatFor(path string) bool {
	if s.activeSkin() == theme.SkinCodex {
		return false
	}
	if renderpolicy.NoBackdrop() {
		return true
	}
	if strings.TrimSpace(s.resolvedWallpaperPath(path)) != "" {
		return false
	}
	prefs := wallpapers.Defaults()
	if s.cfgStore != nil {
		if stored, err := s.cfgStore.WallpaperBackground(); err == nil {
			prefs = stored
		}
	}
	return wallpapers.NormalizeEffect("", prefs).Effect != "gradient"
}

// appendBackdropLog formats only when the probe log is enabled: its callers run
// on every frame and the wallpaper path may be a long data URL.
func appendBackdropLog(format string, args ...any) {
	if file := os.Getenv("WHALEISLE_BACKDROP_LOG"); file != "" {
		if f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, format+"\n", args...)
			f.Close()
		}
	}
}

func maskedCanvasHex(hex string) string {
	c := chrome.FlatBackdropFill(chrome.Color(hex), true)
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

func wallpaperCanvasFill(base ui.Color, dark bool, path string, prefs wallpapers.Preferences) ui.Color {
	prefs = wallpapers.NormalizeEffect(path, prefs)
	if !dark || strings.TrimSpace(path) != "" || prefs.Effect == "gradient" {
		return base
	}
	return chrome.FlatBackdropFill(base, true)
}

func (s *mainState) wallpaperPainter(path string, visible bool, reducedMotion ...bool) func(*ui.Painter, ui.Rect) {
	// Minimal mode paints no backdrop at all — no wallpaper, no ambient
	// gradient, solid materials — for every skin, and without touching the
	// stored preferences it is pausing.
	if renderpolicy.NoBackdrop() {
		prefs := wallpapers.Defaults()
		if g := s.wallpaperEditor(); g != nil {
			prefs = g.EffectivePreferences()
		}
		prefs = renderpolicy.Background(prefs)
		chrome.ConfigureBackdrop("", prefs)
		return s.desktopGlassPainter("", prefs, func(*ui.Painter, ui.Rect) {})
	}
	if s.activeSkin() == theme.SkinCodex {
		prefs := wallpapers.Defaults()
		if g := s.wallpaperEditor(); g != nil {
			prefs = g.EffectivePreferences()
		}
		path, prefs = skinBackdrop(theme.SkinCodex, "", prefs)
		return s.desktopGlassPainter(path, prefs, chrome.WallpaperBackgroundPainter(path, prefs, reducedMotion...))
	}
	path = s.resolvedWallpaperPath(path)
	if os.Getenv("WHALEISLE_BACKDROP_PROBE") != "" {
		if g := s.wallpaperEditor(); g != nil {
			norm := wallpapers.NormalizeEffect(path, g.EffectivePreferences())
			line := fmt.Sprintf("backdrop probe: path=%q effect=%q normalized=%q preset=%q colors0=%q explicit=%v active=%v canvasFlat=%d scheme=%q", path, g.Saved.Effect, norm.Effect, g.Saved.Preset, g.Saved.Colors[0], g.Saved.EffectExplicit, chrome.BackdropActive(), wallpaperCanvasFill(chrome.Color("#151517"), true, path, g.Saved).R, s.cfgStore.Get().Theme)
			log.Print(line)
			if file := os.Getenv("WHALEISLE_BACKDROP_LOG"); file != "" {
				if f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					fmt.Fprintln(f, line)
					f.Close()
				}
			}
		}
	}
	g := s.wallpaperEditor()
	if g == nil {
		return func(*ui.Painter, ui.Rect) {}
	}
	if !visible {
		chrome.ConfigureBackdrop("", wallpapers.Defaults())
		return s.desktopGlassPainter("", wallpapers.Preferences{Effect: "gradient", EffectExplicit: true}, func(*ui.Painter, ui.Rect) {})
	}
	prefs := wallpaperBackdropPrefs(path, g.EffectivePreferences())
	appendBackdropLog("painter: path=%q effect=%q localExplicit=%v active=%v", path, prefs.Effect, g.Saved.EffectExplicit, chrome.BackdropActive())
	return s.desktopGlassPainter(path, prefs, chrome.WallpaperBackgroundPainter(path, prefs, reducedMotion...))
}

// Existing local-dropdown selections also become durable app-owned copies on save.
func (s *mainState) materializeWallpaperDraft() error {
	if s.hostAppearanceAccepted {
		if s.hostAppearance == nil {
			return fmt.Errorf("%s", i18n.T(i18n.KeyCmdHostAppearanceUnavailable))
		}
		return s.hostAppearance.ApplyWallpaper(s.desktopDraft.wallpaperPath)
	}
	path := s.desktopDraft.wallpaperPath
	if path == "" {
		return nil
	}
	dir := filepath.Join(paths.UserDataDir(), "wallpapers")
	if filepath.Dir(path) == dir {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	copyPath, err := wallpapers.Import(dir, data)
	if err != nil {
		return err
	}
	s.desktopDraft.wallpaperPath = copyPath
	if g := s.wallpaperEditor(); g != nil {
		g.Prefs.Original = copyPath
		g.Prefs.Crop = wallpapers.DefaultCrop()
		if err = g.Save(g.Prefs); err != nil {
			return err
		}
		g.Saved = g.Prefs.Clone()
	}
	return nil
}

func mergeHostBackgroundForMirror(stored wallpapers.Preferences, hasStored bool, hostBG wallpapers.Preferences) wallpapers.Preferences {
	merged := hostBG.Clone()
	if strings.TrimSpace(merged.Effect) == "" {
		merged.Effect = "none"
	}
	if hasStored {
		merged.Crop = stored.Crop
		if strings.TrimSpace(merged.Original) == "" {
			merged.Original = stored.Original
		}
	}
	return merged
}

// mirrorHostBackgroundToConfig persists accepted Host background appearance
// preferences into local config.json so subsequent cold starts render the
// chosen backdrop immediately instead of falling back to a flat white canvas
// until Host settings/describe arrives.
func (s *mainState) mirrorHostBackgroundToConfig(owner string, revision float64, bg wallpapers.Preferences) {
	s.mu.Lock()
	store := s.cfgStore
	s.mu.Unlock()
	if store == nil {
		return
	}
	clone := bg.Clone()
	s.hostBackgroundMirrorMu.Lock()
	if s.hostBackgroundMirroredValid && s.hostBackgroundMirroredOwner == owner && s.hostBackgroundMirroredRevision == revision && s.hostBackgroundMirrorStore == store {
		s.hostBackgroundMirrorMu.Unlock()
		return
	}
	s.hostBackgroundMirroredOwner = owner
	s.hostBackgroundMirroredRevision = revision
	s.hostBackgroundMirroredValid = true
	s.hostBackgroundMirrorPending = &clone
	s.hostBackgroundMirrorStore = store
	if s.hostBackgroundMirrorRunning {
		s.hostBackgroundMirrorMu.Unlock()
		return
	}
	s.hostBackgroundMirrorRunning = true
	done := make(chan struct{})
	s.hostBackgroundMirrorDone = done
	s.hostBackgroundMirrorMu.Unlock()

	go func(done chan struct{}) {
		closed := false
		finishLocked := func() {
			if closed {
				return
			}
			closed = true
			s.hostBackgroundMirrorRunning = false
			if s.hostBackgroundMirrorDone == done {
				s.hostBackgroundMirrorDone = nil
			}
			close(done)
		}
		defer func() {
			s.hostBackgroundMirrorMu.Lock()
			finishLocked()
			s.hostBackgroundMirrorMu.Unlock()
		}()
		for {
			s.hostBackgroundMirrorMu.Lock()
			pending := s.hostBackgroundMirrorPending
			targetStore := s.hostBackgroundMirrorStore
			if pending == nil || targetStore == nil {
				finishLocked()
				s.hostBackgroundMirrorMu.Unlock()
				return
			}
			s.hostBackgroundMirrorPending = nil
			s.hostBackgroundMirrorMu.Unlock()
			stored, readErr := targetStore.WallpaperBackground()
			hasStored := targetStore.HasWallpaperBackground()
			merged := mergeHostBackgroundForMirror(stored, hasStored, *pending)
			if readErr == nil && hasStored {
				storedJSON, errA := json.Marshal(stored)
				mergedJSON, errB := json.Marshal(merged)
				if errA == nil && errB == nil && bytes.Equal(storedJSON, mergedJSON) {
					continue
				}
			}
			if err := targetStore.SaveWallpaperBackground(merged); err != nil {
				log.Printf("config: mirror host background failed: %v", err)
			}
		}
	}(done)
}

func (s *mainState) flushHostBackgroundMirror() {
	for {
		s.hostBackgroundMirrorMu.Lock()
		running := s.hostBackgroundMirrorRunning
		done := s.hostBackgroundMirrorDone
		s.hostBackgroundMirrorMu.Unlock()
		if !running || done == nil {
			return
		}
		<-done
	}
}
