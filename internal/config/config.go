// Package config reads and writes the desktop configuration file.
//
// The file is the same config.json the Electron shell kept in its user data
// directory (see reference/electron/src/main/config.js). Every field the
// Electron shell persists is decoded with its exact JSON name and default;
// the pet state blobs (pet, live2dPet) and the pluginRecovery object are
// carried through in the raw key/value map on ordinary saves, so the shells
// can share one data directory. Explicit native care/growth actions update
// only their shared live2dPet.stats/growth fields via pet_care.go/pet_growth.go;
// other pet fields remain untouched.
//
// Secrets (apiKey, baseUrl, githubToken) never live in config.json: the
// Electron shell strips them from the public layer and stores them in
// credentials.json, which the internal/credentials package handles.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"whaleisle/internal/petgrowth"
)

// ElectronDataDirName is the user data directory name the Electron shell
// uses: the shared directory existing installs keep their sessions in. It is
// no longer MyGo's default; first-run import reads it as the legacy source.
const ElectronDataDirName = "Deepseek-Harness-Desktop"

// AppDirName is MyGo's own configuration root under the user's config
// directory. It holds the data-location record, not the user data itself.
const AppDirName = "WhaleIsle-MyGo"

// DefaultDataDirName is the data directory inside AppDirName that MyGo uses
// when no location is recorded. Keeping it a child of AppDirName is what
// leaves the data-location record outside the data directory it names.
const DefaultDataDirName = "data"

// FileName is the configuration file inside the data directory.
const FileName = "config.json"

// DefaultTheme is the theme id of a first run: the deepseek family, which
// follows the OS light/dark preference. That matches the harness install
// default (ui-theme/src/theme-settings.ts DEFAULT_PREFERENCE = "system"); a
// first launch must not force a palette the user did not choose. A stored
// theme always wins, and an invalid one falls back here.
const DefaultTheme = "deepseek"

// DefaultGoPort keeps WhaleIsle-MyGo on its own loopback service port so it
// never collides with the Electron Whale Isle instance sharing the same
// config.json (3080).
const DefaultGoPort = 3180

const themePattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`

var themeID = regexp.MustCompile(themePattern)

// Config holds the fields the Go shell reads. JSON names and defaults
// mirror DEFAULTS and the normalize* helpers in config.js.
type PluginInstallRegistry struct {
	Kind     string  `json:"kind"`
	Registry *string `json:"registry"`
	URL      string  `json:"url,omitempty"`
}

type Config struct {
	GoPluginInstallRegistry *PluginInstallRegistry `json:"goPluginInstallRegistry,omitempty"`
	GoVoiceMicrophoneID     string                 `json:"goVoiceMicrophoneId,omitempty"`
	GoVoiceMicrophoneLabel  string                 `json:"goVoiceMicrophoneLabel,omitempty"`
	GoOpenInAppChoice       string                 `json:"goOpenInAppChoice,omitempty"`
	GoTrajectoryWrapLines   bool                   `json:"goTrajectoryWrapLines,omitempty"`
	GoApprovalNotifications bool                   `json:"goApprovalNotifications,omitempty"`
	// DirectoryPickerUseNative remembers the explicit local Windows picker mode.
	DirectoryPickerUseNative bool `json:"directoryPickerUseNative"`
	// Workspace is the last folder a new session started in.
	Workspace string `json:"workspace"`
	// Host and Port are where dsh web listens; Port is the first port tried.
	Host string `json:"host"`
	Port int    `json:"port"`
	// GoPort lets the Go shell bind its dedicated loopback port (3180) without
	// colliding with or overwriting the Electron shell's 3080.
	GoPort int `json:"goPort,omitempty"`
	// DshBin overrides the dsh launcher (a bin.js or an executable).
	DshBin string `json:"dshBin"`
	// NodeBin overrides the Node.js used to run a bin.js launcher.
	NodeBin string `json:"nodeBin"`
	// DshVersion is the npm version used when dsh is run through npx.
	DshVersion string `json:"dshVersion"`
	// CloseToTray hides the main window instead of quitting.
	CloseToTray bool `json:"closeToTray"`
	// OpenAtLogin starts the shell when the user logs in.
	OpenAtLogin bool `json:"openAtLogin"`
	// OpenDevTools opens the renderer dev tools on boot.
	OpenDevTools bool `json:"openDevTools"`
	// Theme is a theme id matching ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$.
	Theme string `json:"theme"`
	// AppearanceExplicit records that the user chose a color scheme in the
	// appearance settings. Until then the configured theme stays authoritative
	// even though the Host always reports its default "system" scheme.
	AppearanceExplicit bool `json:"appearanceExplicit"`
	// Locale is the UI language, "zh" or "en".
	Locale string `json:"locale"`

	// HideArchivedList hides only the sidebar archived section; archived data is retained.
	HideArchivedList bool `json:"hideArchivedList"`

	// Harness supervision: restart dsh after an unexpected exit.
	HarnessAutoRestart        bool `json:"harnessAutoRestart"`
	HarnessRestartMaxAttempts int  `json:"harnessRestartMaxAttempts"`
	HarnessRestartBaseDelayMs int  `json:"harnessRestartBaseDelayMs"`

	// Launcher behaviour: what the desktop process does around dsh startup
	// and updates.
	QuitAfterStart      bool            `json:"quitAfterStart"`
	AutoStartDesktop    bool            `json:"autoStartDesktop"`
	AskOnUpdate         bool            `json:"askOnUpdate"`
	AutoDownloadUpdates bool            `json:"autoDownloadUpdates"`
	DownloadRoute       string          `json:"downloadRoute"` // "", "github" or "cnb"
	UpdateProxy         string          `json:"goUpdateProxy"` // empty: system/ordinary environment route
	DisabledPlugins     []string        `json:"disabledPlugins"`
	Components          json.RawMessage `json:"components,omitempty"`

	// Built-in plugin and assistant toggles.
	// DshbotEnabled is dead: default false, superseded by WhaleAssistantEnabled,
	// and scheduled for retirement in phase 6e of the native bots cutover.
	DshbotEnabled bool `json:"dshbotEnabled"`
	// NativeBotsEnabled gates the native Go bots core (internal/desktop/bots).
	// Phase 6a: nothing reads it outside tests; phase 6b switches Go callers
	// behind it. Not shown in UI.
	NativeBotsEnabled bool `json:"nativeBotsEnabled"`
	// ProjectEnabled mounts the optional Project overlay on each start (default off).
	// Disabling never removes retained Project data or its prepared package.
	ProjectEnabled bool `json:"projectEnabled"`
	// RemoteWorkspaceEnabled mounts the SSH remote workspace surface.
	WhaleAssistantEnabled  bool `json:"whaleAssistantEnabled"`
	RemoteWorkspaceEnabled bool `json:"remoteWorkspaceEnabled"`

	// SkipUserPlugins starts dsh with --skip-user-plugins (recovery mode).
	// Read from the separate top-level pluginRecovery key, which is carried
	// through unchanged on save (the Electron shell owns its shape).
	SkipUserPlugins bool `json:"-"`
	// SidebarWidth and TerminalHeight keep the Go-shell layout between runs.
	// These are Go-native keys, absent from the Electron DEFAULTS.
	SidebarWidth   float32 `json:"goSidebarWidth"`
	TerminalHeight float32 `json:"goTerminalHeight"`
	// HostTerminalShell is a client-local preference, validated by Host discovery.
	HostTerminalShell string `json:"goHostTerminalShell"`
	// LocalTerminalShell is a client-local preference for the embedded local
	// terminal, validated against locally discovered shells.
	LocalTerminalShell string `json:"goLocalTerminalShell"`
	// LocalTerminalShellIntegration controls OSC 133 shell integration in the
	// embedded local terminal. nil means enabled, the default.
	LocalTerminalShellIntegration *bool `json:"goLocalTerminalShellIntegration,omitempty"`
	// WallpaperPath is an optional local image for the main window backdrop
	// (Go-native; Electron wallpaper lives in ui-theme host settings).
	WallpaperPath string `json:"goWallpaperPath"`
	// MinimalMode pauses the effects the desktop draws — wallpaper, ambient
	// background, transparent materials, pointer and typing decorations, the
	// composer beam and interface transitions. It never edits the individual
	// preferences it pauses, so turning it off restores the stored look.
	MinimalMode bool `json:"goMinimalMode"`
	// MinimalModeSuggestionsOff stops the startup-slowness offer for minimal
	// mode. It is stored as the "off" of a default-on offer so a profile that
	// never touched it keeps receiving the offer.
	MinimalModeSuggestionsOff bool `json:"goMinimalModeSuggestionsOff"`
	// MinimalModeSnoozedUntil defers the offer until this RFC3339 instant.
	MinimalModeSnoozedUntil string `json:"goMinimalModeSnoozedUntil,omitempty"`
	// GlassTheme is the optional wallpaper-and-frosted-glass appearance theme.
	// nil is a profile from before the switch existed: GlassThemeOn migrates it
	// (on only where a local wallpaper was explicitly chosen). Fresh profiles
	// and every other migrated profile are off.
	GlassTheme *bool `json:"goGlassTheme,omitempty"`
	// HideChatViewTabs hides ConversationRoot「对话/轨迹」tabs (Electron viewTabs=false).
	HideChatViewTabs bool `json:"goHideChatViewTabs"`
	// AutoAllowTools auto-answers approval/request (Electron tool auto-allow).
	AutoAllowTools bool `json:"goAutoAllowTools"`
	// PreviewNoticeAck is the last 预览版说明 copy version the user acknowledged,
	// the Go-side counterpart of the harness welcome-notice settings field.
	PreviewNoticeAck string `json:"goPreviewNoticeAck,omitempty"`
	// PadSurface selects the dsh-pad front end. Default and "original" run the
	// shipped dsh-pad overlay inside the hidden navigation Host, projected
	// through ambient seats; "native" restores the Go dock/card front end.
	PadSurface string `json:"goPadSurface,omitempty"`
}

var configJSONFields = func() map[string]bool {
	fields := map[string]bool{}
	typ := reflect.TypeFor[Config]()
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			fields[name] = true
		}
	}
	return fields
}()

var pluginInstallRegistryJSONFields = structJSONFields[PluginInstallRegistry]()

// mergeKnownConfig replaces all typed fields, including those omitted after an
// explicit reset. Only keys outside Config remain opaque and carried through.
func mergeKnownConfig(raw, known map[string]json.RawMessage) map[string]json.RawMessage {
	merged := make(map[string]json.RawMessage, len(raw)+len(known))
	for key, value := range raw {
		if !configJSONFields[key] {
			merged[key] = value
		}
	}
	for key, value := range known {
		merged[key] = value
	}
	if nextReg, ok := known["goPluginInstallRegistry"]; ok {
		if prevReg := raw["goPluginInstallRegistry"]; len(prevReg) > 0 {
			if mergedReg, err := mergeKnownFieldsObject(prevReg, nextReg, pluginInstallRegistryJSONFields, nil); err == nil {
				merged["goPluginInstallRegistry"] = mergedReg
			}
		}
	}
	return merged
}

// ShellIntegrationEnabled reports the effective local terminal shell
// integration preference, which defaults on before the key exists.
func (c Config) ShellIntegrationEnabled() bool {
	return c.LocalTerminalShellIntegration == nil || *c.LocalTerminalShellIntegration
}

// Defaults returns the configuration of a first run. Values mirror
// DEFAULTS in reference/electron/src/main/config.js, except the theme, which
// starts on the shipped dark palette (DefaultTheme).
func Defaults() Config {
	return Config{
		Host:                      "127.0.0.1",
		Port:                      3080,
		DshVersion:                "0.2.0-rc.2",
		CloseToTray:               true, // DEFAULT_CLOSE_TO_TRAY
		OpenAtLogin:               false,
		OpenDevTools:              false,
		Theme:                     DefaultTheme,
		Locale:                    "zh",
		HarnessAutoRestart:        true,
		HarnessRestartMaxAttempts: 3,
		HarnessRestartBaseDelayMs: 1000,
		QuitAfterStart:            true,
		AutoStartDesktop:          true,
		AskOnUpdate:               true,
		AutoDownloadUpdates:       true,
		DownloadRoute:             "",
		DshbotEnabled:             false,
		WhaleAssistantEnabled:     true,
		RemoteWorkspaceEnabled:    true,
		SidebarWidth:              280,
		TerminalHeight:            240,
	}
}

// Store loads and saves one config.json, keeping keys it does not know.
type Store struct {
	path string
	root *os.Root

	mu               sync.Mutex
	raw              map[string]json.RawMessage
	cfg              Config
	cfgSnap          atomic.Pointer[Config]
	baseline         fileBaseline
	shortcutReload   *shortcutDocumentSnapshot
	petRawCache      json.RawMessage
	petStatsRawCache json.RawMessage
	petGrowthCache   petgrowth.State
	petCacheValid    bool
	petGrowthSettled bool
	// shortcutGen advances whenever this store changes the shortcut document.
	// Readers cache their derived values and only reread the file when it does.
	shortcutGen atomic.Uint64
	// firstRun records that no config.json existed when the store opened, so
	// callers can apply first-run appearance without overriding a saved one.
	firstRun bool
	// rename replaces the temp-file rename step; nil means os.Rename. It is
	// a per-instance seam so tests can inject a deterministic write failure.
	rename func(oldpath, newpath string) error
	// commitLock takes the cross-process advisory lock around the final
	// compare-and-replace; nil means acquireCommitLock. It is a per-instance
	// seam so tests can inject a lock failure or skip OS locking entirely.
	commitLock func(path string) (func(), error)

	async asyncPersistState
}

// cloneConfig returns a Config whose mutable fields share no storage with c,
// preserving the nil-versus-empty distinction. It is used at every ownership
// boundary (Get, the update callback, and the committed value).
func cloneConfig(c Config) Config {
	out := c
	if c.GlassTheme != nil {
		theme := *c.GlassTheme
		out.GlassTheme = &theme
	}
	if c.GoPluginInstallRegistry != nil {
		registry := *c.GoPluginInstallRegistry
		if registry.Registry != nil {
			address := *registry.Registry
			registry.Registry = &address
		}
		out.GoPluginInstallRegistry = &registry
	}
	if c.DisabledPlugins != nil {
		out.DisabledPlugins = make([]string, len(c.DisabledPlugins))
		copy(out.DisabledPlugins, c.DisabledPlugins)
	}
	if c.Components != nil {
		out.Components = make(json.RawMessage, len(c.Components))
		copy(out.Components, c.Components)
	}
	return out
}

// Open reads the configuration in dir, creating nothing until Save.
// A missing file yields the defaults. Keys absent from an existing file
// keep their default value; explicitly stored values (including false and
// zero) are honored as written.
func Open(dir string) (*Store, error) {
	return openStore(dir, nil)
}

// OpenInRoot reads and persists config.json strictly inside the bound root handle.
func OpenInRoot(dir string, root *os.Root) (*Store, error) {
	if root == nil {
		return nil, errors.New("config: bound root handle is required")
	}
	return openStore(dir, root)
}

func openStore(dir string, root *os.Root) (*Store, error) {
	s := &Store{path: filepath.Join(dir, FileName), root: root, raw: map[string]json.RawMessage{}}
	s.setCfgLocked(Defaults())
	var (
		data []byte
		err  error
	)
	if root != nil {
		data, err = root.ReadFile(FileName)
	} else {
		data, err = os.ReadFile(s.path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		s.firstRun = true
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	s.baseline = fileBaseline{exists: true, data: data}
	// A tool- or editor-written config may start with a UTF-8 BOM, which
	// encoding/json rejects as `invalid character '\ufeff' looking for beginning
	// of value`. The bytes on disk are kept in baseline for the next save; only
	// the parse sees the BOM stripped.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if err := json.Unmarshal(data, &s.raw); err != nil {
		return nil, fmt.Errorf("config: %s: %w", s.path, err)
	}
	if err := unmarshalKnownConfig(data, s.raw, &s.cfg); err != nil {
		return nil, fmt.Errorf("config: %s: %w", s.path, err)
	}
	if recovery, ok := s.raw["pluginRecovery"]; ok {
		var r struct {
			SkipUserPlugins bool `json:"skipUserPlugins"`
		}
		if json.Unmarshal(recovery, &r) == nil {
			s.cfg.SkipUserPlugins = r.SkipUserPlugins
		}
	}
	s.setCfgLocked(normalize(s.cfg))
	return s, nil
}

func (s *Store) setCfgLocked(c Config) {
	s.cfg = c
	snap := cloneConfig(c)
	s.cfgSnap.Store(&snap)
}

// unmarshalKnownConfig decodes top-level Config fields without re-scanning
// large non-Config blobs (such as a multi-megabyte live2dPet food ledger).
func unmarshalKnownConfig(data []byte, raw map[string]json.RawMessage, cfg *Config) error {
	if len(raw["live2dPet"]) < 4096 && len(raw["pet"]) < 4096 && len(raw[workspaceNavigationKey]) < 4096 {
		return json.Unmarshal(data, cfg)
	}
	filtered := make(map[string]json.RawMessage, len(raw))
	for k, v := range raw {
		switch k {
		case "live2dPet", "pet", workspaceNavigationKey:
			continue
		default:
			filtered[k] = v
		}
	}
	small, err := json.Marshal(filtered)
	if err != nil {
		return json.Unmarshal(data, cfg)
	}
	return json.Unmarshal(small, cfg)
}

// Path returns the file the store reads and writes.
func (s *Store) Path() string { return s.path }

// IsFirstRun reports whether config.json was absent when this store opened.
// The shell uses it to apply first-run appearance (dark chrome and the ambient
// backdrop) once, without overriding a profile that has already saved its own
// appearance or theme.
func (s *Store) IsFirstRun() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.firstRun
}

// Get returns a detached snapshot of the current configuration.
func (s *Store) Get() Config {
	if snap := s.cfgSnap.Load(); snap != nil {
		return cloneConfig(*snap)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneConfig(s.cfg)
}

// Update changes the configuration with fn and writes it to disk. Unknown
// keys (pet, live2dPet, pluginRecovery, ...) are carried through unchanged.
//
// Update refuses to write when config.json no longer matches what this store
// last read, returning ErrConflict. It never merges, reloads or retries the
// callback on its own.
func (s *Store) Update(fn func(*Config)) error {
	return s.UpdateChecked(func(c *Config) error {
		fn(c)
		return nil
	})
}

// UpdateChecked validates and changes a detached candidate under the store lock.
// A callback error leaves both the current configuration and the file unchanged.
// The same baseline checks and atomic write used by Update protect the commit.
func (s *Store) UpdateChecked(fn func(*Config) error) error {
	unlockSync, syncErr := s.beginSyncWrite()
	if syncErr != nil {
		return syncErr
	}
	defer unlockSync()

	// Refuse to build on a stale snapshot before running the callback, so a
	// conflicting update has no side effects. The final check and replacement
	// are locked together after the callback has finished.
	if err := s.checkBaseline(); err != nil {
		return err
	}

	candidate := cloneConfig(s.cfg)
	if err := fn(&candidate); err != nil {
		return err
	}
	if candidate.SkipUserPlugins != s.cfg.SkipUserPlugins {
		// SkipUserPlugins is projected from pluginRecovery, never written
		// back as a top-level key.
		candidate.SkipUserPlugins = s.cfg.SkipUserPlugins
	}
	// The committed value must not share mutable storage with anything the
	// callback may still hold.
	next := normalize(cloneConfig(candidate))
	encoded, err := json.Marshal(next)
	if err != nil {
		return err
	}
	var known map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &known); err != nil {
		return err
	}
	merged := mergeKnownConfig(s.raw, known)
	data, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}

	// The final compare-and-replace is serialized across all stores in this
	// process, catching an edit made while the callback or serialization ran.
	unlock, err := s.lockCommit()
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.checkBaseline(); err != nil {
		return err
	}
	if err := s.writeAtomicCommitted(s.baseline, data); err != nil {
		return err
	}
	s.raw = merged
	s.setCfgLocked(next)
	s.baseline = fileBaseline{exists: true, data: data}
	return nil
}

// checkBaseline compares the on-disk file against the recorded baseline. It
// final pre-write check must run under lockCommit so cooperating writers cannot
// change the file between that comparison and replacement.
func (s *Store) checkBaseline() error {
	ok, err := s.baseline.matchesAt(s.path, s.root)
	if err != nil {
		return err
	}
	if !ok {
		return ErrConflict
	}
	return nil
}

// normalize mirrors the clamp/validation helpers of config.js:
// normalizeHarnessRecovery, normalizeLauncherSettings and the theme/locale
// checks from normalizeRendererConfigPatch. Boolean and already-stored values
// are trusted as written (Open prefills defaults for keys absent from the
// file).
func normalize(c Config) Config {
	d := Defaults()
	if c.Host == "" {
		c.Host = d.Host
	}
	if c.Port <= 0 || c.Port > 65535 {
		c.Port = d.Port
	}
	if c.DshVersion == "" {
		c.DshVersion = d.DshVersion
	}
	if !themeID.MatchString(c.Theme) {
		c.Theme = d.Theme
	}
	if c.Locale != "en" && c.Locale != "zh" {
		c.Locale = d.Locale
	}
	// A snooze that cannot be read is no snooze: the offer is due rather than
	// deferred forever by a stale timestamp.
	if c.MinimalModeSnoozedUntil != "" {
		if _, err := time.Parse(time.RFC3339, c.MinimalModeSnoozedUntil); err != nil {
			c.MinimalModeSnoozedUntil = ""
		}
	}

	// Harness restart: attempts 1..10, base delay 500..30000 ms.
	if c.HarnessRestartMaxAttempts < 1 || c.HarnessRestartMaxAttempts > 10 {
		c.HarnessRestartMaxAttempts = d.HarnessRestartMaxAttempts
	}
	if c.HarnessRestartBaseDelayMs < 500 || c.HarnessRestartBaseDelayMs > 30000 {
		c.HarnessRestartBaseDelayMs = d.HarnessRestartBaseDelayMs
	}

	// Launcher: download route enum; the alias-removal pass of
	// normalizeDisabledPlugins (dsh-im/dshbot/dsh-whale/dsh-remote/usage-panel/
	// task-control aliases) is Electron-desktop specific and not replicated.
	if c.DownloadRoute == "gitee" {
		c.DownloadRoute = "cnb"
	}
	if c.DownloadRoute != "github" && c.DownloadRoute != "cnb" {
		c.DownloadRoute = ""
	}
	c.DisabledPlugins = normalizeDisabledPlugins(c.DisabledPlugins)

	// Go-shell layout clamps (goSidebarWidth / goTerminalHeight).
	// Sidebar matches ui-layout SIDEBAR_MIN/MAX (264–420 DIP).
	if c.SidebarWidth < 264 {
		c.SidebarWidth = d.SidebarWidth
	}
	if c.SidebarWidth > 420 {
		c.SidebarWidth = 420
	}
	if c.TerminalHeight < 80 {
		c.TerminalHeight = d.TerminalHeight
	}
	return c
}

// normalizeDisabledPlugins trims, drops empties and dedupes, mirroring the
// original desktop config, including its built-in Market alias removal.
func normalizeDisabledPlugins(list []string) []string {
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, name := range list {
		name = strings.TrimSpace(name)
		if name == "" || name == "dshmarket" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// GlassThemeOn is the effective glass-theme switch. A profile that never
// stored one keeps a look it explicitly chose: an existing local wallpaper
// (goWallpaperPath) turns the theme on; anything else, including the seeded
// first-run gradient, starts off.
func (c Config) GlassThemeOn() bool {
	if c.GlassTheme != nil {
		return *c.GlassTheme
	}
	return strings.TrimSpace(c.WallpaperPath) != ""
}
