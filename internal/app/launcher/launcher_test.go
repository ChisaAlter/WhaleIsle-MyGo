package launcherctl

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/app/updater"
	"whaleisle/internal/config"
	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/product"
	"whaleisle/internal/store/session"
)

type fakePathSetter struct {
	name     string
	userData string
	cache    string
	logs     string
}

func (f *fakePathSetter) SetName(n string)         { f.name = n }
func (f *fakePathSetter) SetUserDataPath(p string) { f.userData = p }
func (f *fakePathSetter) SetCachePath(p string)    { f.cache = p }
func (f *fakePathSetter) SetLogsPath(p string)     { f.logs = p }

type stubSelectionDeps struct {
	envMu sync.Mutex
	env   HostEnv
}

func (s *stubSelectionDeps) Env() HostEnv {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	return s.env
}
func (s *stubSelectionDeps) LifecycleContext() context.Context                       { return context.Background() }
func (s *stubSelectionDeps) Updater() *updater.Center                                { return nil }
func (s *stubSelectionDeps) MarketBusy() bool                                        { return false }
func (s *stubSelectionDeps) TryAcquireRepairSlot() (func(), bool)                    { return func() {}, true }
func (s *stubSelectionDeps) TrySetTaskRestartPending(bool) bool                      { return true }
func (s *stubSelectionDeps) ConfigureGenericComponents()                             {}
func (s *stubSelectionDeps) SyncHarnessFromConfig()                                  {}
func (s *stubSelectionDeps) StartHarnessWithConfig(config.Config)                    {}
func (s *stubSelectionDeps) RestartSupervisorIfPresent()                             {}
func (s *stubSelectionDeps) StopSupervisorIfPresent()                                {}
func (s *stubSelectionDeps) HasCurrentSupervisor() bool                              { return false }
func (s *stubSelectionDeps) WithTaskProtection(WindowRef, string, func() error) bool { return false }
func (s *stubSelectionDeps) CloseTaskProtectedResources() error                      { return nil }
func (s *stubSelectionDeps) OpenStartupBlankSession(WindowRef, *session.Store, uint64, string) {
}
func (s *stubSelectionDeps) ObserveBridgeAlerts()           {}
func (s *stubSelectionDeps) RefuseHostAction()              {}
func (s *stubSelectionDeps) UpdateWindow(WindowRef, func()) {}
func (s *stubSelectionDeps) InvalidateSurface(WindowRef)    {}

func TestIsolatedDesktopGuardsAndVisibilityCombinations(t *testing.T) {
	prev := SetPortableDesktopRoot("")
	t.Cleanup(func() { SetPortableDesktopRoot(prev) })

	t.Setenv("WHALEISLE_ISOLATED", "1")
	calls := 0
	if err := DesktopSystemIntegration(func() error { calls++; return errors.New("sentinel") }); err != nil || calls != 0 {
		t.Fatalf("isolated run reached integration: calls=%d err=%v", calls, err)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"", "relative", paths.DefaultUserDataDirUnder(base), filepath.Join(paths.DefaultUserDataDirUnder(base), "nested"), base} {
		t.Setenv(paths.EnvUserData, data)
		if err := PrepareIsolatedDesktop(&fakePathSetter{}); err == nil {
			t.Fatalf("accepted non-isolated data dir: %q", data)
		}
	}

	// Migrated official data-location record protects the recorded directory, children, and ancestors.
	migratedBase := t.TempDir()
	migratedDir := filepath.Join(t.TempDir(), "custom-migrated-profile")
	if err := os.MkdirAll(filepath.Join(migratedBase, config.AppDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	recRaw, err := json.Marshal(map[string]string{"dataDir": migratedDir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migratedBase, config.AppDirName, "data-location.json"), recRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, badMigrated := range []string{migratedDir, filepath.Join(migratedDir, "child"), filepath.Dir(migratedDir)} {
		if _, err := ValidateIsolatedUserDataDir(badMigrated, migratedBase); err == nil {
			t.Fatalf("accepted path overlapping migrated official profile %q", badMigrated)
		}
	}
	// Corrupt data-location record fails closed.
	corruptBase := t.TempDir()
	if err := os.MkdirAll(filepath.Join(corruptBase, config.AppDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptBase, config.AppDirName, "data-location.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateIsolatedUserDataDir(t.TempDir(), corruptBase); err == nil {
		t.Fatal("accepted isolated run despite corrupt data-location.json")
	}
	// Rewriting APPDATA does not defeat OS-authoritative official dir protection.
	if sysBase, err := osAuthoritativeUserConfigDir(); err == nil && strings.TrimSpace(sysBase) != "" {
		fakeBase := t.TempDir()
		if _, err := ValidateIsolatedUserDataDir(paths.DefaultUserDataDirUnder(sysBase), fakeBase); err == nil {
			t.Fatal("accepted OS-authoritative official data dir when caller supplied rewritten config base")
		}
	}
	// Failing or empty authoritative config lookup must fail closed rather than skip protection.
	origAuthFn := authoritativeUserConfigDirFn
	t.Cleanup(func() { authoritativeUserConfigDirFn = origAuthFn })
	authoritativeUserConfigDirFn = func() (string, error) { return "", errors.New("authoritative lookup unavailable") }
	if _, err := ValidateIsolatedUserDataDir(t.TempDir(), base); err == nil {
		t.Fatal("accepted isolated run when authoritative config lookup returned error")
	}
	for _, blank := range []string{"", "   "} {
		blank := blank
		authoritativeUserConfigDirFn = func() (string, error) { return blank, nil }
		if _, err := ValidateIsolatedUserDataDir(t.TempDir(), base); err == nil {
			t.Fatalf("accepted isolated run when authoritative config lookup returned %q", blank)
		}
	}
	authCorrupt := t.TempDir()
	if err := os.MkdirAll(filepath.Join(authCorrupt, config.AppDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(authCorrupt, config.AppDirName, "data-location.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	authoritativeUserConfigDirFn = func() (string, error) { return authCorrupt, nil }
	if _, err := ValidateIsolatedUserDataDir(t.TempDir(), base); err == nil {
		t.Fatal("accepted isolated run despite corrupt authoritative data-location.json")
	}
	authoritativeUserConfigDirFn = origAuthFn

	// ValidatePathWithinRoot and ValidateIsolatedOwnedPath enforce write containment and protected trees.
	rootDir := filepath.Join(t.TempDir(), "root")
	outsideDir := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	validNested := filepath.Join(rootDir, "dsh-home", "data", "whale", "settings.json")
	if got, err := ValidatePathWithinRoot(validNested, rootDir); err != nil || !strings.HasSuffix(got, filepath.Join("dsh-home", "data", "whale", "settings.json")) {
		t.Fatalf("expected valid nested path inside root, got=%q err=%v", got, err)
	}
	if _, err := ValidatePathWithinRoot(filepath.Join(rootDir, "..", "escape.json"), rootDir); err == nil {
		t.Fatal("expected .. traversal outside root to be rejected")
	}
	if _, err := ValidatePathWithinRoot(filepath.Dir(rootDir), rootDir); err == nil {
		t.Fatal("expected parent directory of root to be rejected")
	}
	linkHome := filepath.Join(rootDir, "dsh-home")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkHome, outsideDir).CombinedOutput(); err != nil {
			t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
		}
	} else if err := os.Symlink(outsideDir, linkHome); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(linkHome) })
	if _, err := ValidatePathWithinRoot(linkHome, rootDir); err == nil {
		t.Fatalf("expected direct escaping link %q to be rejected", linkHome)
	}
	if _, err := ValidatePathWithinRoot(filepath.Join(linkHome, "data", "whale", "settings.json"), rootDir); err == nil {
		t.Fatalf("expected nested target under escaping link %q to be rejected", linkHome)
	}

	safeOwned := filepath.Join(t.TempDir(), "qa-workspace")
	if got, err := ValidateIsolatedOwnedPath(safeOwned, base); err != nil || got == "" {
		t.Fatalf("expected isolated temp workspace to pass, got=%q err=%v", got, err)
	}
	if _, err := ValidateIsolatedOwnedPath(filepath.VolumeName(safeOwned)+string(filepath.Separator), base); err == nil {
		t.Fatal("expected filesystem root to be rejected by ValidateIsolatedOwnedPath")
	}
	if homeDir, homeErr := os.UserHomeDir(); homeErr == nil && strings.TrimSpace(homeDir) != "" {
		if _, err := ValidateIsolatedOwnedPath(homeDir, base); err == nil {
			t.Fatalf("expected home root %q to be rejected", homeDir)
		}
	}
	if wd, wdErr := os.Getwd(); wdErr == nil && strings.TrimSpace(wd) != "" {
		if _, err := ValidateIsolatedOwnedPath(wd, base); err == nil {
			t.Fatalf("expected repository dir %q to be rejected", wd)
		}
		if _, err := ValidateIsolatedUserDataDir(wd, base); err == nil {
			t.Fatalf("expected repository dir %q to be rejected by ValidateIsolatedUserDataDir", wd)
		}
	}
	upstreamSim := filepath.Join(t.TempDir(), "upstream-electron-src")
	t.Setenv("WHALEISLE_ELECTRON_SOURCE", upstreamSim)
	if _, err := ValidateIsolatedOwnedPath(filepath.Join(upstreamSim, "README.md"), base); err == nil {
		t.Fatal("expected child inside WHALEISLE_ELECTRON_SOURCE to be rejected")
	}
	if _, err := ValidateIsolatedUserDataDir(filepath.Join(upstreamSim, "qa-profile"), base); err == nil {
		t.Fatal("expected child inside WHALEISLE_ELECTRON_SOURCE to be rejected by ValidateIsolatedUserDataDir")
	}
	if _, err := ValidateIsolatedOwnedPath(paths.DefaultUserDataDirUnder(base), base); err == nil {
		t.Fatal("expected installed data dir to be rejected by ValidateIsolatedOwnedPath")
	}

	// Failing or empty authoritative home lookup must fail closed in ValidateIsolatedOwnedPath.
	origHomeFn := authoritativeUserHomeDirFn
	t.Cleanup(func() { authoritativeUserHomeDirFn = origHomeFn })
	authoritativeUserHomeDirFn = func() (string, error) { return "", errors.New("home lookup unavailable") }
	if _, err := ValidateIsolatedOwnedPath(safeOwned, base); err == nil {
		t.Fatal("accepted isolated owned path when authoritative home lookup returned error")
	}
	for _, blank := range []string{"", "   "} {
		blank := blank
		authoritativeUserHomeDirFn = func() (string, error) { return blank, nil }
		if _, err := ValidateIsolatedOwnedPath(safeOwned, base); err == nil {
			t.Fatalf("accepted isolated owned path when authoritative home lookup returned %q", blank)
		}
	}
	authoritativeUserHomeDirFn = origHomeFn

	// Redirected APPDATA/HOME/USERPROFILE inside an owned sidebar root is permitted via
	// empty userConfigBase while host-authoritative config and home dirs remain blocked.
	sidebarRoot := filepath.Join(t.TempDir(), "sidebar-live-acceptance-unit")
	if err := os.MkdirAll(filepath.Join(sidebarRoot, "owned", "APPDATA"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", filepath.Join(sidebarRoot, "owned", "APPDATA"))
	t.Setenv("HOME", filepath.Join(sidebarRoot, "owned", "HOME"))
	t.Setenv("USERPROFILE", filepath.Join(sidebarRoot, "owned", "USERPROFILE"))
	if got, err := ValidateIsolatedOwnedPath(sidebarRoot, ""); err != nil || got == "" {
		t.Fatalf("expected sidebar owned root with redirected APPDATA/HOME to pass, got=%q err=%v", got, err)
	}
	if sysHome, err := osAuthoritativeUserHomeDir(); err == nil && strings.TrimSpace(sysHome) != "" {
		if _, err := ValidateIsolatedOwnedPath(sysHome, ""); err == nil {
			t.Fatalf("expected OS-authoritative home %q to be rejected even when APPDATA/HOME env redirected", sysHome)
		}
	}
	if sysBase, err := osAuthoritativeUserConfigDir(); err == nil && strings.TrimSpace(sysBase) != "" {
		if _, err := ValidateIsolatedOwnedPath(sysBase, ""); err == nil {
			t.Fatalf("expected OS-authoritative config dir %q to be rejected even when APPDATA env redirected", sysBase)
		}
	}

	t.Run("leaf-file-symlink-escape", func(t *testing.T) {
		outsideSecret := filepath.Join(outsideDir, "secret.json")
		if err := os.WriteFile(outsideSecret, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		leafLink := filepath.Join(rootDir, "leaf-escape.json")
		if err := os.Symlink(outsideSecret, leafLink); err != nil {
			t.Skipf("file symlink creation unavailable in environment: %v", err)
		}
		if _, err := ValidatePathWithinRoot(leafLink, rootDir); err == nil {
			t.Fatalf("expected escaping leaf file symlink %q to be rejected", leafLink)
		}
	})

	t.Run("fresh-process-env-override", func(t *testing.T) {
		wantHome, err := osAuthoritativeUserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		wantCfg, err := osAuthoritativeUserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		fakeRoot := filepath.Join(t.TempDir(), "nonexistent-redirect")
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperAuthoritativeDirsUnderRedirectedEnv$")
		env := append([]string{}, os.Environ()...)
		for _, k := range []string{"APPDATA", "LOCALAPPDATA", "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "TEMP", "TMP", "XDG_CONFIG_HOME"} {
			env = append(env, k+"="+filepath.Join(fakeRoot, k))
		}
		env = append(env, "GO_WANT_HELPER_AUTHORITATIVE_DIRS=1")
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cold helper process failed: %v\n%s", err, string(out))
		}
		var gotHome, gotCfg string
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "AUTH_HOME=") {
				gotHome = strings.TrimPrefix(line, "AUTH_HOME=")
			} else if strings.HasPrefix(line, "AUTH_CFG=") {
				gotCfg = strings.TrimPrefix(line, "AUTH_CFG=")
			}
		}
		if !sameOrInsideDir(wantHome, gotHome) || !sameOrInsideDir(gotHome, wantHome) {
			t.Fatalf("authoritative home changed under env redirect: got %q, want %q", gotHome, wantHome)
		}
		if !sameOrInsideDir(wantCfg, gotCfg) || !sameOrInsideDir(gotCfg, wantCfg) {
			t.Fatalf("authoritative config changed under env redirect: got %q, want %q", gotCfg, wantCfg)
		}
	})

	t.Run("isolated-tree-clean-containment", func(t *testing.T) {
		prof := filepath.Join(t.TempDir(), "isolated-profile")
		internalTarget := filepath.Join(prof, "dsh-home", "real-logs")
		if err := os.MkdirAll(internalTarget, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(prof, "logs-ok"), 0o700); err != nil {
			t.Fatal(err)
		}
		if got, err := ValidateIsolatedUserDataDir(prof, base); err != nil || got == "" {
			t.Fatalf("expected clean profile to pass, got=%q err=%v", got, err)
		}
		// An internal directory link resolving strictly inside the isolated root is allowed.
		internalLink := filepath.Join(prof, "logs-internal")
		if runtime.GOOS == "windows" {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", internalLink, internalTarget).CombinedOutput(); err == nil {
				t.Cleanup(func() { _ = os.Remove(internalLink) })
				if _, err := ValidateIsolatedUserDataDir(prof, base); err != nil {
					t.Fatalf("expected internal link inside profile to pass, err=%v", err)
				}
				_ = os.Remove(internalLink)
			} else {
				_ = out
			}
		} else if err := os.Symlink(internalTarget, internalLink); err == nil {
			t.Cleanup(func() { _ = os.Remove(internalLink) })
			if _, err := ValidateIsolatedUserDataDir(prof, base); err != nil {
				t.Fatalf("expected internal symlink inside profile to pass, err=%v", err)
			}
			_ = os.Remove(internalLink)
		}

		// A pre-existing escaping junction at profile/logs must be rejected by ValidateIsolatedUserDataDir.
		outsideLogs := filepath.Join(t.TempDir(), "outside-logs")
		if err := os.MkdirAll(outsideLogs, 0o700); err != nil {
			t.Fatal(err)
		}
		escapingLogs := filepath.Join(prof, "logs")
		if runtime.GOOS == "windows" {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", escapingLogs, outsideLogs).CombinedOutput(); err != nil {
				t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
			}
		} else if err := os.Symlink(outsideLogs, escapingLogs); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(escapingLogs) })
		if _, err := ValidateIsolatedUserDataDir(prof, base); err == nil {
			t.Fatalf("expected escaping profile/logs junction %q to be rejected", escapingLogs)
		}

		// ValidateIsolatedUserDataDir must also reject escaping leaf file symlinks like config.json.
		profFileEscape := filepath.Join(t.TempDir(), "isolated-file-escape")
		if err := os.MkdirAll(profFileEscape, 0o700); err != nil {
			t.Fatal(err)
		}
		outsideCfg := filepath.Join(t.TempDir(), "outside-config.json")
		if err := os.WriteFile(outsideCfg, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideCfg, filepath.Join(profFileEscape, "config.json")); err == nil {
			if _, err := ValidateIsolatedUserDataDir(profFileEscape, base); err == nil {
				t.Fatal("expected escaping profile/config.json symlink to be rejected")
			}
		}
	})

	t.Run("non-existent-path-case-strict-and-open-root", func(t *testing.T) {
		parent := t.TempDir()
		uncreatedRoot := filepath.Join(parent, "CaseRoot")
		uncreatedDiffCase := filepath.Join(parent, "caseroot", "logs", "app.log")
		if pathWithinCanonicalRoot(uncreatedRoot, uncreatedDiffCase) {
			t.Fatalf("expected non-existent root %q not to match differently-cased %q via string case-folding", uncreatedRoot, uncreatedDiffCase)
		}

		realRoot := filepath.Join(t.TempDir(), "open-root")
		if err := os.MkdirAll(realRoot, 0o700); err != nil {
			t.Fatal(err)
		}
		f, gotPath, err := OpenIsolatedFileWithinRoot(realRoot, filepath.Join("logs", "ok.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatalf("OpenIsolatedFileWithinRoot clean path failed: %v", err)
		}
		_, _ = f.WriteString("ok\n")
		_ = f.Close()
		if !strings.HasSuffix(gotPath, filepath.Join("logs", "ok.log")) {
			t.Fatalf("unexpected resolved path %q", gotPath)
		}

		// Escaping junction inside realRoot must fail at os.OpenRoot.
		outside := filepath.Join(t.TempDir(), "outside-junc")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		juncPath := filepath.Join(realRoot, "escape-junc")
		if runtime.GOOS == "windows" {
			if out, mkErr := exec.Command("cmd", "/c", "mklink", "/J", juncPath, outside).CombinedOutput(); mkErr == nil {
				t.Cleanup(func() { _ = os.Remove(juncPath) })
				if _, _, err := OpenIsolatedFileWithinRoot(realRoot, filepath.Join("escape-junc", "x.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
					t.Fatal("expected OpenIsolatedFileWithinRoot to reject junction escape")
				}
				_ = os.Remove(juncPath)
			} else {
				_ = out
			}
		} else if mkErr := os.Symlink(outside, juncPath); mkErr == nil {
			t.Cleanup(func() { _ = os.Remove(juncPath) })
			if _, _, err := OpenIsolatedFileWithinRoot(realRoot, filepath.Join("escape-junc", "x.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
				t.Fatal("expected OpenIsolatedFileWithinRoot to reject symlink escape")
			}
			_ = os.Remove(juncPath)
		}

		// OpenIsolatedDiagnosticFile allows independent temp dir and refuses repo/installed/protected targets.
		diagOK := filepath.Join(t.TempDir(), "diag-qa", "app.log")
		df, _, err := OpenIsolatedDiagnosticFile(diagOK, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatalf("OpenIsolatedDiagnosticFile clean temp dir failed: %v", err)
		}
		_, _ = df.WriteString("diag\n")
		_ = df.Close()

		for _, rawProt := range protectedRepoAndUpstreamRoots() {
			protFile := filepath.Join(rawProt, "should-not-write.log")
			if _, _, err := OpenIsolatedDiagnosticFile(protFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
				t.Fatalf("expected OpenIsolatedDiagnosticFile to refuse protected root file %q", protFile)
			}
		}
		if sysBase, err := osAuthoritativeUserConfigDir(); err == nil && strings.TrimSpace(sysBase) != "" {
			instFile := filepath.Join(paths.DefaultUserDataDirUnder(sysBase), "app.log")
			if _, _, err := OpenIsolatedDiagnosticFile(instFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
				t.Fatalf("expected OpenIsolatedDiagnosticFile to refuse installed app data file %q", instFile)
			}
		}

		// Handle binding TOCTOU regressions: switching an ancestor junction after validation or
		// open must never redirect writes into a protected directory on either Windows or POSIX.
		swapDirLink := func(linkPath, targetDir string) error {
			_ = os.Remove(linkPath)
			if runtime.GOOS == "windows" {
				if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput(); err != nil {
					return errors.New(strings.TrimSpace(string(out)))
				}
				return nil
			}
			return os.Symlink(targetDir, linkPath)
		}

		tmpRace := t.TempDir()
		safeTarget := filepath.Join(tmpRace, "safe-target")
		safeNested := filepath.Join(safeTarget, "nested")
		mockCfg := filepath.Join(tmpRace, "mock-cfg")
		mockHome := filepath.Join(tmpRace, "mock-home")
		protectedAppData := paths.DefaultUserDataDirUnder(mockCfg)
		protectedNested := filepath.Join(protectedAppData, "nested")
		protectedFixture := filepath.Join(protectedNested, "keep.txt")
		linkWork := filepath.Join(tmpRace, "work")
		linkPath := filepath.Join(linkWork, "link")
		for _, d := range []string{safeNested, mockHome, protectedNested, linkWork} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(protectedFixture, []byte("intact-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := swapDirLink(linkPath, safeTarget); err != nil {
			t.Skipf("directory link creation unavailable: %v", err)
		}
		t.Cleanup(func() {
			afterIsolatedRootOpenedHook = nil
			afterIsolatedRootValidatedHook = nil
			_ = os.Remove(linkPath)
		})

		origCfgFn := authoritativeUserConfigDirFn
		origHomeFn := authoritativeUserHomeDirFn
		authoritativeUserConfigDirFn = func() (string, error) { return mockCfg, nil }
		authoritativeUserHomeDirFn = func() (string, error) { return mockHome, nil }
		t.Cleanup(func() {
			authoritativeUserConfigDirFn = origCfgFn
			authoritativeUserHomeDirFn = origHomeFn
		})

		// 1) Switch ancestor junction work/link -> protectedAppData AFTER validation, BEFORE write:
		// protected dir must remain untouched and write must stay in already-bound safeTarget/nested.
		afterIsolatedRootValidatedHook = func() {
			_ = swapDirLink(linkPath, protectedAppData)
		}
		rf, _, err := OpenIsolatedDiagnosticFile(filepath.Join(linkPath, "nested", "diag.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatalf("OpenIsolatedDiagnosticFile with post-validation ancestor swap failed: %v", err)
		}
		_, _ = rf.WriteString("bound-diag\n")
		_ = rf.Close()
		afterIsolatedRootValidatedHook = nil

		if _, statErr := os.Stat(filepath.Join(protectedNested, "diag.log")); !os.IsNotExist(statErr) {
			t.Fatal("protected fixture directory received diagnostic file after post-validation ancestor swap")
		}
		if got, rerr := os.ReadFile(filepath.Join(safeNested, "diag.log")); rerr != nil || string(got) != "bound-diag\n" {
			t.Fatalf("expected bound write in safeNested %q, got=%q err=%v", safeNested, string(got), rerr)
		}

		_ = swapDirLink(linkPath, safeTarget)
		afterIsolatedRootValidatedHook = func() {
			_ = swapDirLink(linkPath, protectedAppData)
		}
		if err := WriteIsolatedDiagnosticFileAtomic(filepath.Join(linkPath, "nested", "atomic.json"), []byte(`{"ok":true}`), 0o600); err != nil {
			t.Fatalf("WriteIsolatedDiagnosticFileAtomic with post-validation ancestor swap failed: %v", err)
		}
		afterIsolatedRootValidatedHook = nil
		if _, statErr := os.Stat(filepath.Join(protectedNested, "atomic.json")); !os.IsNotExist(statErr) {
			t.Fatal("protected dir received atomic trace after post-validation ancestor swap")
		}
		if got, rerr := os.ReadFile(filepath.Join(safeNested, "atomic.json")); rerr != nil || string(got) != `{"ok":true}` {
			t.Fatalf("expected atomic write in safeNested %q, got=%q err=%v", safeNested, string(got), rerr)
		}

		_ = swapDirLink(linkPath, safeTarget)
		afterIsolatedRootValidatedHook = func() {
			_ = swapDirLink(linkPath, protectedAppData)
		}
		rfRoot, _, err := OpenIsolatedFileWithinRoot(filepath.Join(linkPath, "nested"), filepath.Join("sub", "app.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatalf("OpenIsolatedFileWithinRoot with post-validation ancestor swap failed: %v", err)
		}
		_, _ = rfRoot.WriteString("root-bound\n")
		_ = rfRoot.Close()
		afterIsolatedRootValidatedHook = nil
		if _, statErr := os.Stat(filepath.Join(protectedNested, "sub", "app.log")); !os.IsNotExist(statErr) {
			t.Fatal("protected dir received root log after post-validation ancestor swap")
		}
		if got, rerr := os.ReadFile(filepath.Join(safeNested, "sub", "app.log")); rerr != nil || string(got) != "root-bound\n" {
			t.Fatalf("expected root log write in safeNested %q, got=%q err=%v", safeNested, string(got), rerr)
		}

		// 1b) Inject a junction into a previously non-existent subpath AFTER validation: must be
		// rejected by walkVerifiedSubdirs and leave protectedNested untouched.
		injLink := filepath.Join(linkWork, "injected")
		_ = os.Remove(injLink)
		t.Cleanup(func() { _ = os.Remove(injLink) })
		afterIsolatedRootValidatedHook = func() {
			_ = swapDirLink(injLink, protectedAppData)
		}
		if _, _, err := OpenIsolatedDiagnosticFile(filepath.Join(injLink, "nested", "diag.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			t.Fatal("expected post-validation injected diagnostic junction to be rejected")
		}
		_ = os.Remove(injLink)
		if err := WriteIsolatedDiagnosticFileAtomic(filepath.Join(injLink, "nested", "atomic.json"), []byte("{}"), 0o600); err == nil {
			t.Fatal("expected post-validation injected atomic junction to be rejected")
		}
		_ = os.Remove(injLink)
		if _, _, err := OpenIsolatedFileWithinRoot(linkWork, filepath.Join("injected", "nested", "app.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			t.Fatal("expected post-validation injected root junction to be rejected")
		}
		afterIsolatedRootValidatedHook = nil
		_ = os.Remove(injLink)

		// 2) Flip ancestor junction AFTER OpenRoot, BEFORE canonical validation: must unconditionally
		// fail with identity mismatch and touch neither protectedNested nor safeNested.
		_ = swapDirLink(linkPath, protectedAppData)
		afterIsolatedRootOpenedHook = func() {
			_ = swapDirLink(linkPath, safeTarget)
		}
		if _, _, err := OpenIsolatedDiagnosticFile(filepath.Join(linkPath, "nested", "flip-diag.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			t.Fatal("expected OpenIsolatedDiagnosticFile to reject TOCTOU ancestor flip after OpenRoot")
		}
		_ = swapDirLink(linkPath, protectedAppData)
		if err := WriteIsolatedDiagnosticFileAtomic(filepath.Join(linkPath, "nested", "flip-atomic.json"), []byte("{}"), 0o600); err == nil {
			t.Fatal("expected WriteIsolatedDiagnosticFileAtomic to reject TOCTOU ancestor flip after OpenRoot")
		}
		_ = swapDirLink(linkPath, protectedAppData)
		if _, _, err := OpenIsolatedFileWithinRoot(filepath.Join(linkPath, "nested"), filepath.Join("sub", "flip-root.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			t.Fatal("expected OpenIsolatedFileWithinRoot to reject TOCTOU ancestor flip after OpenRoot")
		}
		afterIsolatedRootOpenedHook = nil
		for _, untouched := range []string{
			filepath.Join(safeNested, "flip-diag.log"),
			filepath.Join(safeNested, "flip-atomic.json"),
			filepath.Join(safeNested, "sub", "flip-root.log"),
			filepath.Join(protectedNested, "diag.log"),
			filepath.Join(protectedNested, "atomic.json"),
			filepath.Join(protectedNested, "sub", "app.log"),
			filepath.Join(protectedNested, "flip-diag.log"),
			filepath.Join(protectedNested, "flip-atomic.json"),
			filepath.Join(protectedNested, "sub", "flip-root.log"),
		} {
			if _, statErr := os.Stat(untouched); !os.IsNotExist(statErr) {
				t.Fatalf("unexpected file created inside protected or flipped dir: %s", untouched)
			}
		}
		if got, err := os.ReadFile(protectedFixture); err != nil || string(got) != "intact-secret" {
			t.Fatalf("protected fixture modified: %q err=%v", string(got), err)
		}
	})

	data := t.TempDir()
	t.Setenv(paths.EnvUserData, data)
	setter := &fakePathSetter{}
	if err := PrepareIsolatedDesktop(setter); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(setter.name, product.Name+" Isolated ") || setter.userData != filepath.Join(data, "native") {
		t.Fatalf("unexpected isolated setter outputs: %+v", setter)
	}
	if roots := DesktopComponentRoots(); !reflect.DeepEqual(roots, []string{data}) {
		t.Fatalf("roots = %#v", roots)
	}
	for _, tc := range []struct {
		isolated, visible        string
		wantIsolated, wantHidden bool
	}{
		{"", "", false, false},
		{"", "1", false, false},
		{"1", "", true, true},
		{"1", "1", true, false},
		{"1", "0", true, true},
	} {
		t.Setenv("WHALEISLE_ISOLATED", tc.isolated)
		t.Setenv("WHALEISLE_ISOLATED_VISIBLE", tc.visible)
		if IsolatedDesktopRun() != tc.wantIsolated || IsolatedDesktopHidden() != tc.wantHidden {
			t.Fatalf("isolated=%q visible=%q got %v/%v", tc.isolated, tc.visible, IsolatedDesktopRun(), IsolatedDesktopHidden())
		}
	}
}

func TestPortableManifestValidationAndContainment(t *testing.T) {
	prev := SetPortableDesktopRoot("")
	t.Cleanup(func() { SetPortableDesktopRoot(prev) })
	t.Setenv(paths.EnvUserData, "")
	t.Setenv(paths.EnvVendor, "")
	t.Setenv("WHALEISLE_ISOLATED", "")

	root := t.TempDir()
	if err := PreparePortableDesktopAt(filepath.Join(root, "whaleisle.exe")); err != nil {
		t.Fatal(err)
	}
	if IsolatedDesktopRun() {
		t.Fatal("missing manifest activated isolation")
	}

	private := filepath.Join(root, "data")
	if err := PortableContainedPath(private, filepath.Join(private, "config.json"), true); err != nil {
		t.Fatalf("fresh child rejected: %v", err)
	}
	if err := PortableContainedPath(private, root, false); err == nil {
		t.Fatal("outside path accepted")
	}

	raw, _ := json.Marshal(PortableDesktopManifest{2, "installed", "../x", "runtime", "WhaleIsle.exe"})
	if err := os.WriteFile(filepath.Join(root, "portable-package.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PreparePortableDesktopAt(filepath.Join(root, "WhaleIsle.exe")); err == nil {
		t.Fatal("invalid schema accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "data")); !os.IsNotExist(err) || PortableDesktopRoot() != "" {
		t.Fatal("invalid manifest initialized data")
	}
}

func TestLauncherUpdateProbeIsNonBlockingAndDeduplicates(t *testing.T) {
	var requests atomic.Int32
	requested := make(chan struct{}, 4)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		requested <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(desktopupdate.Feed{Version: "1.0.0", URL: "https://example.invalid/desktop.zip"})
	}))
	defer srv.Close()
	defer unblock()
	t.Setenv(desktopupdate.EnvFeedURL, srv.URL)

	c := NewController(nil)
	c.SetUpdateAvailableForTest(true)
	c.CheckUpdate(nil, "1.0.0")
	c.CheckUpdate(nil, "1.0.0")

	select {
	case <-requested:
	case <-time.After(3 * time.Second):
		t.Fatal("update check never issued HTTP request")
	}
	if !c.UpdateProbeState().CheckBusy {
		t.Fatal("expected CheckBusy while HTTP blocked")
	}
	select {
	case <-requested:
		t.Fatal("duplicate check started second HTTP call")
	case <-time.After(60 * time.Millisecond):
	}
	unblock()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := c.UpdateProbeState()
		if !st.CheckBusy {
			if st.Available || !strings.Contains(st.Message, string(desktopupdate.StatusUpToDate)) {
				t.Fatalf("unexpected probe state: %+v", st)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for probe completion")
}

func TestCommitDraftsDifferentialGuardAndStartupSelection(t *testing.T) {
	c := NewController(nil)
	cfg := config.Defaults()
	cfg.Workspace = "C:/ws1"
	snap := c.PanelState(&cfg, "")
	if snap.Drafts.Workspace != "C:/ws1" {
		t.Fatalf("seeded workspace = %q", snap.Drafts.Workspace)
	}
	before := snap.Drafts
	next := before
	next.QuitAfterStart = !before.QuitAfterStart
	// Reset workspace asynchronously, simulating Start or concurrent reset.
	c.ResetWorkspaceDraft("C:/ws2")
	next.Workspace = "C:/stale-input"
	c.CommitDrafts(&before, next)
	after := c.PanelState(&cfg, "")
	if after.Drafts.Workspace != "C:/ws2" {
		t.Fatalf("stale workspace draft overwrote newer reset: %q", after.Drafts.Workspace)
	}
	if after.Drafts.QuitAfterStart != next.QuitAfterStart {
		t.Fatal("changed quit toggle did not commit")
	}

	// Startup blank-session claim consumes once per binding and retires on panel open.
	type winKey struct{}
	w := &winKey{}
	sess := session.New()
	d := &stubSelectionDeps{env: HostEnv{
		HasSessions: true,
		MainWindow:  w,
		BootStatus:  harness.Status{Generation: 9},
	}}
	sc := NewController(d)
	receipt := session.InitialWorkspaceSession{Binding: 4, HostGeneration: 9, WorkspaceID: "default"}
	if sc.ClaimStartupSelection(w, sess, receipt) {
		t.Fatal("claimed before Ready")
	}
	receipt.Ready = true
	if !sc.ClaimStartupSelection(w, sess, receipt) {
		t.Fatal("failed to claim ready startup blank session")
	}
	if sc.ClaimStartupSelection(w, sess, receipt) {
		t.Fatal("claimed same binding twice")
	}
	receipt.Binding++
	d.envMu.Lock()
	d.env.ExclusivePanelOpen = true
	d.envMu.Unlock()
	if sc.ClaimStartupSelection(w, sess, receipt) {
		t.Fatal("claimed while exclusive panel open")
	}
}

func TestHelperAuthoritativeDirsUnderRedirectedEnv(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_AUTHORITATIVE_DIRS") != "1" {
		return
	}
	home, err := osAuthoritativeUserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		t.Fatalf("osAuthoritativeUserHomeDir: %q err=%v", home, err)
	}
	cfg, err := osAuthoritativeUserConfigDir()
	if err != nil || strings.TrimSpace(cfg) == "" {
		t.Fatalf("osAuthoritativeUserConfigDir: %q err=%v", cfg, err)
	}
	_, _ = os.Stdout.WriteString("AUTH_HOME=" + home + "\nAUTH_CFG=" + cfg + "\n")
}
