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
	desktopmarket "whaleisle/internal/desktop/market"
	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/product"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

type fakePathSetter struct {
	name         string
	userData     string
	cache        string
	logs         string
	userDataRoot *os.Root
}

func (f *fakePathSetter) SetName(n string)           { f.name = n }
func (f *fakePathSetter) SetUserDataPath(p string)   { f.userData = p }
func (f *fakePathSetter) SetCachePath(p string)      { f.cache = p }
func (f *fakePathSetter) SetLogsPath(p string)       { f.logs = p }
func (f *fakePathSetter) SetUserDataRoot(r *os.Root) { f.userDataRoot = r }

type stubSelectionDeps struct {
	envMu                sync.Mutex
	env                  HostEnv
	withTaskProtection   func(WindowRef, string, func() error) bool
	onTaskRestartPending func(bool)
	stopCalls            atomic.Int32
	syncCalls            atomic.Int32
	startCalls           atomic.Int32
}

func (s *stubSelectionDeps) setEnv(fn func(*HostEnv)) {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	fn(&s.env)
}

func (s *stubSelectionDeps) Env() HostEnv {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	return s.env
}
func (s *stubSelectionDeps) LifecycleContext() context.Context    { return context.Background() }
func (s *stubSelectionDeps) Updater() *updater.Center             { return nil }
func (s *stubSelectionDeps) MarketBusy() bool                     { return false }
func (s *stubSelectionDeps) TryAcquireRepairSlot() (func(), bool) { return func() {}, true }
func (s *stubSelectionDeps) TrySetTaskRestartPending(pending bool) bool {
	if s.onTaskRestartPending != nil {
		s.onTaskRestartPending(pending)
	}
	return true
}
func (s *stubSelectionDeps) ConfigureGenericComponents()          {}
func (s *stubSelectionDeps) SyncHarnessFromConfig()               { s.syncCalls.Add(1) }
func (s *stubSelectionDeps) StartHarnessWithConfig(config.Config) { s.startCalls.Add(1) }
func (s *stubSelectionDeps) RestartSupervisorIfPresent()          {}
func (s *stubSelectionDeps) StopSupervisorIfPresent()             { s.stopCalls.Add(1) }
func (s *stubSelectionDeps) WithTaskProtection(win WindowRef, reason string, fn func() error) bool {
	if s.withTaskProtection != nil {
		return s.withTaskProtection(win, reason, fn)
	}
	return false
}
func (s *stubSelectionDeps) CloseTaskProtectedResources() error { return nil }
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

		// Handle binding TOCTOU regressions, hard-link protection, legacy Electron profile rejection,
		// and bound isolated profile guarantees.
		mustSwapDirLink := func(t *testing.T, linkPath, targetDir string) error {
			t.Helper()
			if rmErr := os.Remove(linkPath); rmErr != nil && !os.IsNotExist(rmErr) {
				return rmErr
			}
			if runtime.GOOS == "windows" {
				if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput(); err != nil {
					return errors.New(strings.TrimSpace(string(out)))
				}
			} else if err := os.Symlink(targetDir, linkPath); err != nil {
				return err
			}
			linkSt, err := os.Stat(linkPath)
			if err != nil {
				return err
			}
			targetSt, err := os.Stat(targetDir)
			if err != nil {
				return err
			}
			if !os.SameFile(linkSt, targetSt) {
				return errors.New("swapped link identity mismatch")
			}
			resolvedLink, err := ResolveCanonicalPath(linkPath)
			if err != nil {
				return err
			}
			resolvedTarget, err := ResolveCanonicalPath(targetDir)
			if err != nil {
				return err
			}
			if resolvedLink != resolvedTarget {
				return errors.New("swapped link canonical target mismatch")
			}
			return nil
		}

		tmpRace := t.TempDir()
		safeTarget := filepath.Join(tmpRace, "safe-target")
		safeNested := filepath.Join(safeTarget, "nested")
		mockCfg := filepath.Join(tmpRace, "mock-cfg")
		mockHome := filepath.Join(tmpRace, "mock-home")
		protectedAppData := paths.DefaultUserDataDirUnder(mockCfg)
		protectedElectron := filepath.Join(mockCfg, config.ElectronDataDirName)
		protectedNested := filepath.Join(protectedAppData, "nested")
		protectedFixture := filepath.Join(protectedNested, "keep.txt")
		linkWork := filepath.Join(tmpRace, "work")
		linkPath := filepath.Join(linkWork, "link")
		for _, d := range []string{safeNested, mockHome, protectedNested, protectedElectron, linkWork} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(protectedFixture, []byte("intact-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := mustSwapDirLink(t, linkPath, safeTarget); err != nil {
			t.Skipf("directory link creation unavailable: %v", err)
		}
		t.Cleanup(func() {
			afterIsolatedRootOpenedHook = nil
			afterIsolatedRootValidatedHook = nil
			paths.ClearBoundIsolatedUserData()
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

		// High 3: Electron legacy profile directory must be rejected across all isolated APIs.
		for _, elecTarget := range []string{protectedElectron, filepath.Join(protectedElectron, "sub")} {
			if _, err := ValidateIsolatedUserDataDir(elecTarget, mockCfg); err == nil {
				t.Fatalf("ValidateIsolatedUserDataDir accepted legacy Electron profile %q", elecTarget)
			}
			if _, err := ValidateIsolatedOwnedPath(elecTarget, mockCfg); err == nil {
				t.Fatalf("ValidateIsolatedOwnedPath accepted legacy Electron profile %q", elecTarget)
			}
			diagFile := filepath.Join(elecTarget, "app.log")
			if _, err := ValidateIsolatedDiagnosticPath(diagFile); err == nil {
				t.Fatalf("ValidateIsolatedDiagnosticPath accepted legacy Electron profile target %q", diagFile)
			}
			if _, _, err := OpenIsolatedDiagnosticFile(diagFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
				t.Fatalf("OpenIsolatedDiagnosticFile accepted legacy Electron profile target %q", diagFile)
			}
			if err := WriteIsolatedDiagnosticFileAtomic(diagFile, []byte("{}"), 0o600); err == nil {
				t.Fatalf("WriteIsolatedDiagnosticFileAtomic accepted legacy Electron profile target %q", diagFile)
			}
			if _, _, err := OpenIsolatedFileWithinRoot(elecTarget, "app.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
				t.Fatalf("OpenIsolatedFileWithinRoot accepted legacy Electron profile %q", elecTarget)
			}
		}

		// High 1: Hard-linked targets to a protected file must never be truncated or appended in place,
		// and atomic trace writes must only rename-replace (leaving the protected hard-linked inode intact).
		hlDiag := filepath.Join(safeNested, "hardlinked-diag.log")
		if hlErr := os.Link(protectedFixture, hlDiag); hlErr == nil {
			t.Cleanup(func() { _ = os.Remove(hlDiag) })
			if _, _, err := OpenIsolatedDiagnosticFile(hlDiag, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
				t.Fatal("expected OpenIsolatedDiagnosticFile to refuse truncating hard-linked protected file")
			}
			if _, _, err := OpenIsolatedFileWithinRoot(safeNested, "hardlinked-diag.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				t.Fatal("expected OpenIsolatedFileWithinRoot to refuse appending hard-linked protected file")
			}
			if got, err := os.ReadFile(protectedFixture); err != nil || string(got) != "intact-secret" {
				t.Fatalf("hard-linked protected fixture mutated by open: %q err=%v", string(got), err)
			}
			if err := WriteIsolatedDiagnosticFileAtomic(hlDiag, []byte(`{"atomic":true}`), 0o600); err != nil {
				t.Fatalf("WriteIsolatedDiagnosticFileAtomic rename over hard link failed: %v", err)
			}
			if got, err := os.ReadFile(protectedFixture); err != nil || string(got) != "intact-secret" {
				t.Fatalf("hard-linked protected fixture mutated by atomic rename: %q err=%v", string(got), err)
			}
			if got, err := os.ReadFile(hlDiag); err != nil || string(got) != `{"atomic":true}` {
				t.Fatalf("expected atomic rename content in %q, got=%q err=%v", hlDiag, string(got), err)
			}
			_ = os.Remove(hlDiag)
		}

		// 1) Switch ancestor junction work/link -> protectedAppData AFTER validation, BEFORE write:
		// protected dir must remain untouched and write must stay in already-bound safeTarget/nested.
		var swapRan bool
		var swapErr error
		setValidatedSwapHook := func(target string) {
			swapRan = false
			swapErr = nil
			afterIsolatedRootValidatedHook = func() {
				swapRan = true
				swapErr = mustSwapDirLink(t, linkPath, target)
			}
		}
		assertValidatedSwapHook := func(label string) {
			afterIsolatedRootValidatedHook = nil
			if !swapRan || swapErr != nil {
				t.Fatalf("%s hook did not perform verified swap (ran=%v err=%v)", label, swapRan, swapErr)
			}
		}

		if err := mustSwapDirLink(t, linkPath, safeTarget); err != nil {
			t.Fatal(err)
		}
		setValidatedSwapHook(protectedAppData)
		rf, _, err := OpenIsolatedDiagnosticFile(filepath.Join(linkPath, "nested", "diag.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		assertValidatedSwapHook("OpenIsolatedDiagnosticFile")
		if err != nil {
			t.Fatalf("OpenIsolatedDiagnosticFile with post-validation ancestor swap failed: %v", err)
		}
		_, _ = rf.WriteString("bound-diag\n")
		_ = rf.Close()

		if _, statErr := os.Stat(filepath.Join(protectedNested, "diag.log")); !os.IsNotExist(statErr) {
			t.Fatal("protected fixture directory received diagnostic file after post-validation ancestor swap")
		}
		if got, rerr := os.ReadFile(filepath.Join(safeNested, "diag.log")); rerr != nil || string(got) != "bound-diag\n" {
			t.Fatalf("expected bound write in safeNested %q, got=%q err=%v", safeNested, string(got), rerr)
		}

		if err := mustSwapDirLink(t, linkPath, safeTarget); err != nil {
			t.Fatal(err)
		}
		setValidatedSwapHook(protectedAppData)
		err = WriteIsolatedDiagnosticFileAtomic(filepath.Join(linkPath, "nested", "atomic.json"), []byte(`{"ok":true}`), 0o600)
		assertValidatedSwapHook("WriteIsolatedDiagnosticFileAtomic")
		if err != nil {
			t.Fatalf("WriteIsolatedDiagnosticFileAtomic with post-validation ancestor swap failed: %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(protectedNested, "atomic.json")); !os.IsNotExist(statErr) {
			t.Fatal("protected dir received atomic trace after post-validation ancestor swap")
		}
		if got, rerr := os.ReadFile(filepath.Join(safeNested, "atomic.json")); rerr != nil || string(got) != `{"ok":true}` {
			t.Fatalf("expected atomic write in safeNested %q, got=%q err=%v", safeNested, string(got), rerr)
		}

		if err := mustSwapDirLink(t, linkPath, safeTarget); err != nil {
			t.Fatal(err)
		}
		setValidatedSwapHook(protectedAppData)
		rfRoot, _, err := OpenIsolatedFileWithinRoot(filepath.Join(linkPath, "nested"), filepath.Join("sub", "app.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		assertValidatedSwapHook("OpenIsolatedFileWithinRoot")
		if err != nil {
			t.Fatalf("OpenIsolatedFileWithinRoot with post-validation ancestor swap failed: %v", err)
		}
		_, _ = rfRoot.WriteString("root-bound\n")
		_ = rfRoot.Close()
		if _, statErr := os.Stat(filepath.Join(protectedNested, "sub", "app.log")); !os.IsNotExist(statErr) {
			t.Fatal("protected dir received root log after post-validation ancestor swap")
		}
		if got, rerr := os.ReadFile(filepath.Join(safeNested, "sub", "app.log")); rerr != nil || string(got) != "root-bound\n" {
			t.Fatalf("expected root log write in safeNested %q, got=%q err=%v", safeNested, string(got), rerr)
		}

		// High 2: PrepareIsolatedDesktop + paths.Ensure* + ClaimDesktopProfile bind canonical
		// identity and handle through the swap, never writing into protectedAppData.
		if err := mustSwapDirLink(t, linkPath, safeTarget); err != nil {
			t.Fatal(err)
		}
		boundEnvDir := filepath.Join(linkPath, "nested")
		t.Setenv("WHALEISLE_ISOLATED", "1")
		t.Setenv(paths.EnvUserData, boundEnvDir)
		setValidatedSwapHook(protectedAppData)
		prepSetter := &fakePathSetter{}
		prepErr := PrepareIsolatedDesktop(prepSetter)
		assertValidatedSwapHook("PrepareIsolatedDesktop")
		if prepErr != nil {
			t.Fatalf("PrepareIsolatedDesktop with post-validation ancestor swap failed: %v", prepErr)
		}
		wantCanonProfile, rErr := ResolveCanonicalPath(safeNested)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if prepSetter.userData != filepath.Join(wantCanonProfile, "native") {
			t.Fatalf("setter userData = %q, want canonical %q", prepSetter.userData, filepath.Join(wantCanonProfile, "native"))
		}
		if nr, ok := paths.BoundIsolatedNativeRoot(); !ok || nr == nil || prepSetter.userDataRoot != nr {
			t.Fatalf("expected setter userDataRoot to match BoundIsolatedNativeRoot (ok=%v nr=%v got=%v)", ok, nr, prepSetter.userDataRoot)
		}
		if err := WriteIsolatedFileWithinRootAtomic(safeNested, "sub/within-atomic.json", []byte(`{"ok":true}`), 0o600); err != nil {
			t.Fatalf("WriteIsolatedFileWithinRootAtomic: %v", err)
		}
		if err := os.Link(protectedFixture, filepath.Join(safeNested, "sub", "within-atomic.json")); err == nil {
			t.Fatal("expected WriteIsolatedFileWithinRootAtomic target to already exist as unique file; test fixture setup")
		}
		if err := WriteIsolatedFileWithinRootAtomic(safeNested, "sub/within-hl.json", []byte(`before`), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(safeNested, "sub", "within-hl.json"))
		if err := os.Link(protectedFixture, filepath.Join(safeNested, "sub", "within-hl.json")); err == nil {
			if wErr := WriteIsolatedFileWithinRootAtomic(safeNested, "sub/within-hl.json", []byte(`replaced`), 0o600); wErr != nil {
				t.Fatalf("WriteIsolatedFileWithinRootAtomic over hardlink: %v", wErr)
			}
			if got, rErr := os.ReadFile(protectedFixture); rErr != nil || string(got) != "intact-secret" {
				t.Fatalf("hard-linked protected fixture mutated by WriteIsolatedFileWithinRootAtomic: %q err=%v", string(got), rErr)
			}
		}
		if err := WriteIsolatedFileWithinRootAtomic(linkPath, "escaped.json", []byte(`{}`), 0o600); err == nil {
			t.Fatal("expected WriteIsolatedFileWithinRootAtomic to reject swapped junction root")
		}
		if paths.UserDataDir() != wantCanonProfile {
			t.Fatalf("paths.UserDataDir() = %q, want bound canonical %q", paths.UserDataDir(), wantCanonProfile)
		}
		if err := paths.EnsureUserData(); err != nil {
			t.Fatalf("paths.EnsureUserData: %v", err)
		}
		if err := paths.EnsureDshHome(); err != nil {
			t.Fatalf("paths.EnsureDshHome: %v", err)
		}
		if err := paths.EnsureRuntimeDir(); err != nil {
			t.Fatalf("paths.EnsureRuntimeDir: %v", err)
		}
		relClaim, claimErr := ClaimDesktopProfile()
		if claimErr != nil {
			t.Fatalf("ClaimDesktopProfile: %v", claimErr)
		}
		relClaim()
		paths.ClearBoundIsolatedUserData()
		for _, sub := range []string{"native", "dsh-home", "runtime"} {
			if _, statErr := os.Stat(filepath.Join(protectedNested, sub)); !os.IsNotExist(statErr) {
				t.Fatalf("PrepareIsolatedDesktop/Ensure touched protected dir %q subdir %s", protectedNested, sub)
			}
			if st, statErr := os.Stat(filepath.Join(safeNested, sub)); statErr != nil || !st.IsDir() {
				t.Fatalf("expected subdir %s inside safeNested %q: %v", sub, safeNested, statErr)
			}
		}
		if _, statErr := os.Stat(filepath.Join(protectedNested, "lockfile")); !os.IsNotExist(statErr) {
			t.Fatal("ClaimDesktopProfile created lockfile inside protectedNested after ancestor swap")
		}
		if runtime.GOOS == "windows" {
			t.Run("windows-claim-profile-guards", func(t *testing.T) {
				// 1) Hard-linked lockfile to external sentinel must fail without falling back to native/lockfile.
				hlRoot := t.TempDir()
				t.Cleanup(paths.ClearBoundIsolatedUserData)
				hlProfile := filepath.Join(hlRoot, "hl-profile")
				if err := os.MkdirAll(hlProfile, 0o700); err != nil {
					t.Fatal(err)
				}
				sentinel := filepath.Join(hlRoot, "sentinel.txt")
				if err := os.WriteFile(sentinel, []byte("sentinel-keep"), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("WHALEISLE_ISOLATED", "1")
				t.Setenv(paths.EnvUserData, hlProfile)
				if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
					t.Fatalf("PrepareIsolatedDesktop(hardlink): %v", err)
				}
				hlCanon, err := ResolveCanonicalPath(hlProfile)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Link(sentinel, filepath.Join(hlCanon, "lockfile")); err != nil {
					t.Fatalf("os.Link sentinel->lockfile: %v", err)
				}
				if rel, err := ClaimDesktopProfile(); err == nil {
					rel()
					t.Fatal("ClaimDesktopProfile succeeded on hard-linked lockfile")
				}
				if _, statErr := os.Stat(filepath.Join(hlCanon, "native", "lockfile")); !os.IsNotExist(statErr) {
					t.Fatal("ClaimDesktopProfile fell back to native/lockfile on hard-linked lockfile")
				}
				if got, err := os.ReadFile(sentinel); err != nil || string(got) != "sentinel-keep" {
					t.Fatalf("sentinel tampered via lockfile hard link: got=%q err=%v", string(got), err)
				}
				paths.ClearBoundIsolatedUserData()

				// 2) Directory named lockfile must fail without falling back to native/lockfile.
				dirRoot := t.TempDir()
				t.Cleanup(paths.ClearBoundIsolatedUserData)
				dirProfile := filepath.Join(dirRoot, "dir-profile")
				if err := os.MkdirAll(dirProfile, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("WHALEISLE_ISOLATED", "1")
				t.Setenv(paths.EnvUserData, dirProfile)
				if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
					t.Fatalf("PrepareIsolatedDesktop(dir-lockfile): %v", err)
				}
				dirCanon, err := ResolveCanonicalPath(dirProfile)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(dirCanon, "lockfile"), 0o700); err != nil {
					t.Fatalf("os.Mkdir lockfile dir: %v", err)
				}
				if rel, err := ClaimDesktopProfile(); err == nil {
					rel()
					t.Fatal("ClaimDesktopProfile succeeded when lockfile is a directory")
				}
				if _, statErr := os.Stat(filepath.Join(dirCanon, "native", "lockfile")); !os.IsNotExist(statErr) {
					t.Fatal("ClaimDesktopProfile fell back to native/lockfile when lockfile is a directory")
				}
				paths.ClearBoundIsolatedUserData()

				// 3a) Diverged direct junction and ancestor junction against bound *os.Root must fail
				// without creating any lockfile inside victim directories.
				swapRoot := t.TempDir()
				t.Cleanup(paths.ClearBoundIsolatedUserData)
				realProfile := filepath.Join(swapRoot, "real-profile")
				victimDirect := filepath.Join(swapRoot, "victim-direct")
				victimSub := filepath.Join(swapRoot, "victim-parent", "sub")
				junctionDir := filepath.Join(swapRoot, "junction-dir")
				ancLink := filepath.Join(swapRoot, "anc-link")
				for _, d := range []string{realProfile, victimDirect, victimSub} {
					if err := os.MkdirAll(d, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := mustSwapDirLink(t, junctionDir, victimDirect); err != nil {
					t.Fatalf("swap %q -> %q: %v", junctionDir, victimDirect, err)
				}
				if err := mustSwapDirLink(t, ancLink, filepath.Join(swapRoot, "victim-parent")); err != nil {
					t.Fatalf("swap %q -> victim-parent: %v", ancLink, err)
				}
				t.Cleanup(func() {
					_ = os.Remove(junctionDir)
					_ = os.Remove(ancLink)
				})
				realRoot, err := os.OpenRoot(realProfile)
				if err != nil {
					t.Fatal(err)
				}
				realInfo, err := realRoot.Stat(".")
				if err != nil {
					_ = realRoot.Close()
					t.Fatal(err)
				}
				paths.SetBoundIsolatedUserData(junctionDir, junctionDir, realRoot, realInfo, nil)
				t.Setenv("WHALEISLE_ISOLATED", "1")
				t.Setenv(paths.EnvUserData, junctionDir)
				if rel, err := ClaimDesktopProfile(); err == nil {
					rel()
					t.Fatal("ClaimDesktopProfile succeeded on direct junction against bound root")
				}
				if _, statErr := os.Stat(filepath.Join(victimDirect, "lockfile")); !os.IsNotExist(statErr) {
					t.Fatal("ClaimDesktopProfile created lockfile inside victimDirect")
				}

				realRoot2, err := os.OpenRoot(realProfile)
				if err != nil {
					t.Fatal(err)
				}
				realInfo2, err := realRoot2.Stat(".")
				if err != nil {
					_ = realRoot2.Close()
					t.Fatal(err)
				}
				ancSub := filepath.Join(ancLink, "sub")
				paths.SetBoundIsolatedUserData(ancSub, ancSub, realRoot2, realInfo2, nil)
				t.Setenv(paths.EnvUserData, ancSub)
				if rel, err := ClaimDesktopProfile(); err == nil {
					rel()
					t.Fatal("ClaimDesktopProfile succeeded on ancestor junction against bound root")
				}
				if _, statErr := os.Stat(filepath.Join(victimSub, "lockfile")); !os.IsNotExist(statErr) {
					t.Fatal("ClaimDesktopProfile created lockfile inside victimSub via ancestor junction")
				}
				paths.ClearBoundIsolatedUserData()

				// 3b) Post-PrepareIsolatedDesktop "native" fallback junction swap under real ErrSharedProfileBusy
				// must reject the "native" junction without creating lockfile inside victimNative.
				busyRoot := t.TempDir()
				t.Cleanup(paths.ClearBoundIsolatedUserData)
				isoProfile := filepath.Join(busyRoot, "iso-profile")
				victimNative := filepath.Join(busyRoot, "victim-native")
				for _, d := range []string{isoProfile, victimNative} {
					if err := os.MkdirAll(d, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("WHALEISLE_ISOLATED", "1")
				t.Setenv(paths.EnvUserData, isoProfile)
				if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
					t.Fatalf("PrepareIsolatedDesktop(native-busy-swap): %v", err)
				}
				isoCanon, err := ResolveCanonicalPath(isoProfile)
				if err != nil {
					t.Fatal(err)
				}
				rel1, err := ClaimDesktopProfile()
				if err != nil {
					t.Fatalf("initial ClaimDesktopProfile: %v", err)
				}
				t.Cleanup(rel1)
				nativeSub := filepath.Join(isoCanon, "native")
				if err := os.RemoveAll(nativeSub); err != nil {
					t.Fatalf("remove native subdir: %v", err)
				}
				if err := mustSwapDirLink(t, nativeSub, victimNative); err != nil {
					t.Fatalf("swap %q -> %q: %v", nativeSub, victimNative, err)
				}
				t.Cleanup(func() { _ = os.Remove(nativeSub) })
				if rel2, err := ClaimDesktopProfile(); err == nil {
					rel2()
					t.Fatal("ClaimDesktopProfile fallback succeeded on native junction")
				}
				if _, statErr := os.Stat(filepath.Join(victimNative, "lockfile")); !os.IsNotExist(statErr) {
					t.Fatal("ClaimDesktopProfile created lockfile inside victimNative via fallback")
				}
				rel1()
				paths.ClearBoundIsolatedUserData()
			})
		}

		// 1b) Inject a junction into a previously non-existent subpath AFTER validation: must be
		// rejected by walkVerifiedSubdirs and leave protectedNested untouched.
		injWork := filepath.Join(tmpRace, "inj-work")
		if err := os.MkdirAll(injWork, 0o700); err != nil {
			t.Fatal(err)
		}
		injLink := filepath.Join(injWork, "injected")
		_ = os.Remove(injLink)
		t.Cleanup(func() { _ = os.Remove(injLink) })
		afterIsolatedRootValidatedHook = func() {
			swapRan = true
			swapErr = mustSwapDirLink(t, injLink, protectedAppData)
		}
		swapRan, swapErr = false, nil
		if _, _, err := OpenIsolatedDiagnosticFile(filepath.Join(injLink, "nested", "diag.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			t.Fatal("expected post-validation injected diagnostic junction to be rejected")
		}
		if !swapRan || swapErr != nil {
			t.Fatalf("injected diag junction swap did not execute: ran=%v err=%v", swapRan, swapErr)
		}
		_ = os.Remove(injLink)
		swapRan, swapErr = false, nil
		if err := WriteIsolatedDiagnosticFileAtomic(filepath.Join(injLink, "nested", "atomic.json"), []byte("{}"), 0o600); err == nil {
			t.Fatal("expected post-validation injected atomic junction to be rejected")
		}
		if !swapRan || swapErr != nil {
			t.Fatalf("injected atomic junction swap did not execute: ran=%v err=%v", swapRan, swapErr)
		}
		_ = os.Remove(injLink)
		swapRan, swapErr = false, nil
		if _, _, err := OpenIsolatedFileWithinRoot(injWork, filepath.Join("injected", "nested", "app.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			t.Fatal("expected post-validation injected root junction to be rejected")
		}
		afterIsolatedRootValidatedHook = nil
		if !swapRan || swapErr != nil {
			t.Fatalf("injected root junction swap did not execute: ran=%v err=%v", swapRan, swapErr)
		}
		_ = os.Remove(injLink)

		// 2) Flip ancestor junction AFTER OpenRoot, BEFORE canonical validation: must unconditionally
		// fail with identity mismatch and touch neither protectedNested nor safeNested.
		var flipRan bool
		var flipErr error
		setOpenedFlipHook := func() {
			flipRan = false
			flipErr = nil
			afterIsolatedRootOpenedHook = func() {
				flipRan = true
				flipErr = mustSwapDirLink(t, linkPath, safeTarget)
			}
		}
		assertOpenedFlip := func(label string) {
			afterIsolatedRootOpenedHook = nil
			if !flipRan || flipErr != nil {
				t.Fatalf("%s opened-hook did not swap linkPath (ran=%v err=%v)", label, flipRan, flipErr)
			}
		}

		if err := mustSwapDirLink(t, linkPath, protectedAppData); err != nil {
			t.Fatal(err)
		}
		setOpenedFlipHook()
		_, _, errDiag := OpenIsolatedDiagnosticFile(filepath.Join(linkPath, "nested", "flip-diag.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		assertOpenedFlip("OpenIsolatedDiagnosticFile")
		if errDiag == nil {
			t.Fatal("expected OpenIsolatedDiagnosticFile to reject TOCTOU ancestor flip after OpenRoot")
		}

		if err := mustSwapDirLink(t, linkPath, protectedAppData); err != nil {
			t.Fatal(err)
		}
		setOpenedFlipHook()
		errAtomic := WriteIsolatedDiagnosticFileAtomic(filepath.Join(linkPath, "nested", "flip-atomic.json"), []byte("{}"), 0o600)
		assertOpenedFlip("WriteIsolatedDiagnosticFileAtomic")
		if errAtomic == nil {
			t.Fatal("expected WriteIsolatedDiagnosticFileAtomic to reject TOCTOU ancestor flip after OpenRoot")
		}

		if err := mustSwapDirLink(t, linkPath, protectedAppData); err != nil {
			t.Fatal(err)
		}
		setOpenedFlipHook()
		_, _, errRoot := OpenIsolatedFileWithinRoot(filepath.Join(linkPath, "nested"), filepath.Join("sub", "flip-root.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		assertOpenedFlip("OpenIsolatedFileWithinRoot")
		if errRoot == nil {
			t.Fatal("expected OpenIsolatedFileWithinRoot to reject TOCTOU ancestor flip after OpenRoot")
		}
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
	t.Cleanup(paths.ClearBoundIsolatedUserData)
	t.Setenv(paths.EnvUserData, data)
	setter := &fakePathSetter{}
	if err := PrepareIsolatedDesktop(setter); err != nil {
		t.Fatal(err)
	}
	wantCanonData, err := ResolveCanonicalPath(data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(setter.name, product.Name+" Isolated ") || setter.userData != filepath.Join(wantCanonData, "native") {
		t.Fatalf("unexpected isolated setter outputs: %+v", setter)
	}
	if roots := DesktopComponentRoots(); !reflect.DeepEqual(roots, []string{wantCanonData}) {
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

func TestPortableInitBindsRootAndPreservesHardLinkedConfig(t *testing.T) {
	prev := SetPortableDesktopRoot("")
	t.Cleanup(func() { SetPortableDesktopRoot(prev) })
	t.Setenv(paths.EnvUserData, "")
	t.Setenv(paths.EnvVendor, "")
	t.Setenv("WHALEISLE_ISOLATED", "")
	for _, key := range []string{"PATH", "NPM_CONFIG_USERCONFIG", "NPM_CONFIG_GLOBALCONFIG", "NPM_CONFIG_STORE_DIR"} {
		t.Setenv(key, os.Getenv(key))
	}

	baseTmp := t.TempDir()
	t.Cleanup(paths.ClearBoundIsolatedUserData)
	root := filepath.Join(baseTmp, "bundle")
	if err := os.MkdirAll(filepath.Join(root, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	pnpm := filepath.Join(root, "runtime", "pnpm", "pnpm.exe")
	nodeExe := filepath.Join(root, "runtime", "node", "node.exe")
	vendor := filepath.Join(root, "runtime", "vendor")
	for _, rel := range []string{
		pnpm, nodeExe,
		filepath.Join(vendor, "host-session-runtime.json"),
		filepath.Join(vendor, "harness-upstream.json"),
		filepath.Join(vendor, "deepseek-harness", "apps", "cli", "lib", "bin.js"),
		filepath.Join(vendor, "deepseek-harness", "apps", "web", "dist", "index.html"),
		filepath.Join(vendor, "deepseek-harness", "packages", "core", "session", "lib", "index.js"),
		filepath.Join(vendor, "deepseek-harness", "packages", "session", "session-persistence", "lib", "index.js"),
		filepath.Join(vendor, "deepseek-harness", "packages", "client", "ui-visual-replies", "lib", "index.js"),
	} {
		if err := os.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rel, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifestRaw, _ := json.Marshal(PortableDesktopManifest{SchemaVersion: 1, Kind: "whaleisle-isolated-portable", UserData: "data", Runtime: "runtime", Entry: "WhaleIsle.exe"})
	if err := os.WriteFile(filepath.Join(root, "portable-package.json"), manifestRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Hard-linked config sentinel: portable init binds *os.Root before creating/updating config or workspace.
	origResolve := portableHarnessResolve
	portableHarnessResolve = func(harness.LaunchOptions, int) (harness.Plan, error) {
		return harness.Plan{}, nil
	}
	t.Cleanup(func() { portableHarnessResolve = origResolve })

	sentinel := filepath.Join(baseTmp, "external-sentinel.json")
	if err := os.WriteFile(sentinel, []byte(`{"sentinel":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PreparePortableDesktopAt(filepath.Join(root, "WhaleIsle.exe")); err != nil {
		t.Fatalf("PreparePortableDesktopAt: %v", err)
	}
	canonData, boundRoot, _, ok := paths.BoundIsolatedUserData()
	if !ok || boundRoot == nil {
		t.Fatal("PreparePortableDesktopAt did not bind isolated profile root")
	}
	nativeRoot, nativeOK := paths.BoundIsolatedNativeRoot()
	if !nativeOK || nativeRoot == nil {
		t.Fatal("PreparePortableDesktopAt did not bind native sub-root")
	}
	setter := &fakePathSetter{}
	if err := PrepareIsolatedDesktop(setter); err != nil {
		t.Fatalf("PrepareIsolatedDesktop after portable bind: %v", err)
	}
	if setter.userDataRoot != nativeRoot {
		t.Fatalf("PrepareIsolatedDesktop did not reuse bound nativeRoot (got=%v want=%v)", setter.userDataRoot, nativeRoot)
	}
	// Verify store writes through boundRoot preserve hard-link isolation.
	if err := boundRoot.Remove(config.FileName); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(sentinel, filepath.Join(canonData, config.FileName)); err != nil {
		t.Fatal(err)
	}
	store, err := config.OpenInRoot(canonData, boundRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(c *config.Config) { c.Theme = "dark" }); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != `{"sentinel":true}` {
		t.Fatalf("portable hard-linked sentinel mutated: %q err=%v", string(got), err)
	}
}

func TestPortableRejectsProtectedLocationBeforeCreatingDataDir(t *testing.T) {
	prev := SetPortableDesktopRoot("")
	t.Cleanup(func() { SetPortableDesktopRoot(prev) })
	t.Setenv(paths.EnvUserData, "")
	t.Setenv(paths.EnvVendor, "")
	t.Setenv("WHALEISLE_ISOLATED", "")
	t.Cleanup(paths.ClearBoundIsolatedUserData)

	origResolve := portableHarnessResolve
	portableHarnessResolve = func(harness.LaunchOptions, int) (harness.Plan, error) {
		return harness.Plan{}, nil
	}
	t.Cleanup(func() { portableHarnessResolve = origResolve })

	fakeCfgBase := t.TempDir()
	origCfgFn := authoritativeUserConfigDirFn
	authoritativeUserConfigDirFn = func() (string, error) { return fakeCfgBase, nil }
	t.Cleanup(func() { authoritativeUserConfigDirFn = origCfgFn })

	// Place the portable bundle inside the simulated installed user-data directory, without a pre-existing data/ dir.
	root := filepath.Join(paths.DefaultUserDataDirUnder(fakeCfgBase), "portable-candidate")
	pnpm := filepath.Join(root, "runtime", "pnpm", "pnpm.exe")
	nodeExe := filepath.Join(root, "runtime", "node", "node.exe")
	vendor := filepath.Join(root, "runtime", "vendor")
	for _, rel := range []string{
		pnpm, nodeExe,
		filepath.Join(vendor, "host-session-runtime.json"),
		filepath.Join(vendor, "harness-upstream.json"),
		filepath.Join(vendor, "deepseek-harness", "apps", "cli", "lib", "bin.js"),
		filepath.Join(vendor, "deepseek-harness", "apps", "web", "dist", "index.html"),
		filepath.Join(vendor, "deepseek-harness", "packages", "core", "session", "lib", "index.js"),
		filepath.Join(vendor, "deepseek-harness", "packages", "session", "session-persistence", "lib", "index.js"),
		filepath.Join(vendor, "deepseek-harness", "packages", "client", "ui-visual-replies", "lib", "index.js"),
	} {
		if err := os.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rel, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifestRaw, _ := json.Marshal(PortableDesktopManifest{SchemaVersion: 1, Kind: "whaleisle-isolated-portable", UserData: "data", Runtime: "runtime", Entry: "WhaleIsle.exe"})
	if err := os.WriteFile(filepath.Join(root, "portable-package.json"), manifestRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	err := PreparePortableDesktopAt(filepath.Join(root, "WhaleIsle.exe"))
	if err == nil {
		t.Fatal("PreparePortableDesktopAt succeeded inside protected directory")
	}
	if _, statErr := os.Lstat(filepath.Join(root, "data")); !os.IsNotExist(statErr) {
		t.Fatalf("data directory was created despite protected-path rejection: statErr=%v", statErr)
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

func TestStartupDiagnosticsReceiptReflectsSupervisorIdentity(t *testing.T) {
	prev := SetPortableDesktopRoot("")
	t.Cleanup(func() { SetPortableDesktopRoot(prev) })
	t.Cleanup(paths.ClearBoundIsolatedUserData)
	t.Setenv("WHALEISLE_ISOLATED", "")

	dataDir := t.TempDir()
	t.Setenv(paths.EnvUserData, dataDir)
	cfgStore, err := config.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.WebProfileDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"dependencies":{"demo-plugin":"1.0.0"},"dsh":{"profile":{"bundles":["demo-plugin"]}}}`
	if err := os.WriteFile(filepath.Join(paths.WebProfileDir(), "package.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	d := &stubSelectionDeps{env: HostEnv{
		ConfigStore: cfgStore,
		BootStatus:  harness.Status{State: harness.Stopped, Generation: 1},
	}}
	c := NewController(d)

	repNil, _ := c.StartupDiagnostics(true, nil)
	if !repNil.InventoryReady || repNil.Receipt == "" {
		t.Fatalf("expected ready diagnostics for nil supervisor, got %+v", repNil)
	}

	supA := &harness.Supervisor{}
	supB := &harness.Supervisor{}
	d.setEnv(func(e *HostEnv) {
		e.HasSupervisor = true
		e.SupervisorID = supA
	})
	repA1, _ := c.StartupDiagnostics(true, nil)
	repA2, _ := c.StartupDiagnostics(true, nil)
	if repA1.Receipt != repA2.Receipt {
		t.Fatalf("same supervisor produced different receipts: %q vs %q", repA1.Receipt, repA2.Receipt)
	}
	if repA1.Receipt == repNil.Receipt {
		t.Fatal("nil supervisor and non-nil supervisor produced identical receipts")
	}

	d.setEnv(func(e *HostEnv) {
		e.SupervisorID = supB
	})
	repB, _ := c.StartupDiagnostics(true, nil)
	if repB.Receipt == repA1.Receipt {
		t.Fatal("distinct supervisor instances produced identical receipts")
	}
}

func TestChangeStartupPluginsOfflineAndSupervisorIdentityGuards(t *testing.T) {
	setupEnv := func(t *testing.T) (*config.Store, *stubSelectionDeps, *Controller) {
		t.Helper()
		prev := SetPortableDesktopRoot("")
		t.Cleanup(func() { SetPortableDesktopRoot(prev) })
		t.Cleanup(paths.ClearBoundIsolatedUserData)
		t.Setenv("WHALEISLE_ISOLATED", "")

		dataDir := t.TempDir()
		t.Setenv(paths.EnvUserData, dataDir)
		cfgStore, err := config.Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(paths.WebProfileDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		manifest := `{"dependencies":{"demo-plugin":"1.0.0"},"dsh":{"profile":{"bundles":["demo-plugin"]}}}`
		if err := os.WriteFile(filepath.Join(paths.WebProfileDir(), "package.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}

		d := &stubSelectionDeps{env: HostEnv{
			ConfigStore: cfgStore,
			BootStatus:  harness.Status{State: harness.Stopped},
		}}
		c := NewController(d)
		return cfgStore, d, c
	}

	runChange := func(t *testing.T, d *stubSelectionDeps, c *Controller, receipt string, names []string, enabled, remove, retry bool, beforeCommit func()) (bool, error) {
		t.Helper()
		done := make(chan struct{}, 1)
		d.onTaskRestartPending = func(pending bool) {
			if !pending {
				select {
				case done <- struct{}{}:
				default:
				}
			}
		}
		var cbErr error
		var did atomic.Bool
		d.withTaskProtection = func(_ WindowRef, _ string, fn func() error) bool {
			if beforeCommit != nil {
				beforeCommit()
			}
			cbErr = fn()
			ok := cbErr == nil
			did.Store(ok)
			return ok
		}
		c.ChangeStartupPlugins(receipt, names, enabled, remove, retry)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for ChangeStartupPlugins goroutine")
		}
		return did.Load(), cbErr
	}

	t.Run("offline-disable-and-enable-without-supervisor", func(t *testing.T) {
		cfgStore, d, c := setupEnv(t)

		rep, busy := c.StartupDiagnostics(true, nil)
		if busy || !rep.InventoryReady {
			t.Fatalf("unexpected diagnostics state: busy=%v report=%+v", busy, rep)
		}
		did, cbErr := runChange(t, d, c, rep.Receipt, []string{"demo-plugin"}, false, false, false, nil)
		if !did || cbErr != nil {
			t.Fatalf("offline disable failed: did=%v err=%v note=%q", did, cbErr, c.PanelState(nil, "").Note)
		}
		if got := cfgStore.Get().DisabledPlugins; !reflect.DeepEqual(got, []string{"demo-plugin"}) {
			t.Fatalf("DisabledPlugins after offline disable = %v, want [demo-plugin]", got)
		}
		if d.startCalls.Load() != 0 {
			t.Fatalf("expected no harness restart when offline, got %d", d.startCalls.Load())
		}
		if note := c.PanelState(nil, "").Note; !strings.Contains(note, i18n.T(i18n.KeyCmdUpdatedPlugins)) || !strings.Contains(note, "demo-plugin") {
			t.Fatalf("unexpected note after offline disable: %q", note)
		}

		// Re-enable offline without supervisor.
		rep2, _ := c.StartupDiagnostics(true, nil)
		did, cbErr = runChange(t, d, c, rep2.Receipt, []string{"demo-plugin"}, true, false, false, nil)
		if !did || cbErr != nil {
			t.Fatalf("offline enable failed: did=%v err=%v note=%q", did, cbErr, c.PanelState(nil, "").Note)
		}
		if got := cfgStore.Get().DisabledPlugins; len(got) != 0 {
			t.Fatalf("DisabledPlugins after offline enable = %v, want empty", got)
		}
		if d.startCalls.Load() != 0 {
			t.Fatalf("expected no harness restart when offline, got %d", d.startCalls.Load())
		}
	})

	t.Run("offline-uninstall-without-supervisor", func(t *testing.T) {
		cfgStore, d, c := setupEnv(t)
		if err := cfgStore.Update(func(cfg *config.Config) { cfg.DisabledPlugins = []string{"demo-plugin"} }); err != nil {
			t.Fatal(err)
		}
		var uninstalled []string
		origUninstall := offlinePluginUninstallFn
		t.Cleanup(func() { offlinePluginUninstallFn = origUninstall })
		offlinePluginUninstallFn = func(_ context.Context, name string, _ desktopmarket.InstallOptions) error {
			uninstalled = append(uninstalled, name)
			return nil
		}

		rep, _ := c.StartupDiagnostics(true, nil)
		did, cbErr := runChange(t, d, c, rep.Receipt, []string{"demo-plugin"}, false, true, false, nil)
		if !did || cbErr != nil {
			t.Fatalf("offline uninstall failed: did=%v err=%v note=%q", did, cbErr, c.PanelState(nil, "").Note)
		}
		if !reflect.DeepEqual(uninstalled, []string{"demo-plugin"}) {
			t.Fatalf("uninstalled = %v, want [demo-plugin]", uninstalled)
		}
		if got := cfgStore.Get().DisabledPlugins; len(got) != 0 {
			t.Fatalf("DisabledPlugins after offline uninstall = %v, want empty", got)
		}
		if d.startCalls.Load() != 0 {
			t.Fatalf("expected no harness restart on offline uninstall, got %d", d.startCalls.Load())
		}
		if note := c.PanelState(nil, "").Note; !strings.Contains(note, i18n.T(i18n.KeyCmdUpdatedPlugins)) {
			t.Fatalf("unexpected note after offline uninstall: %q", note)
		}
	})

	t.Run("reject-nil-to-supA-during-confirm", func(t *testing.T) {
		cfgStore, d, c := setupEnv(t)
		rep, _ := c.StartupDiagnostics(true, nil)
		did, cbErr := runChange(t, d, c, rep.Receipt, []string{"demo-plugin"}, false, false, false, func() {
			d.setEnv(func(e *HostEnv) {
				e.HasSupervisor = true
				e.SupervisorID = "supA"
			})
		})
		if did || cbErr == nil {
			t.Fatalf("expected nil->supA change to be rejected, got did=%v err=%v", did, cbErr)
		}
		if got := cfgStore.Get().DisabledPlugins; len(got) != 0 {
			t.Fatalf("config mutated despite nil->supA rejection: %v", got)
		}
		if d.stopCalls.Load() != 0 || d.startCalls.Load() != 0 {
			t.Fatalf("unexpected supervisor side effects: stop=%d start=%d", d.stopCalls.Load(), d.startCalls.Load())
		}
	})

	t.Run("reject-supA-to-nil-during-confirm", func(t *testing.T) {
		cfgStore, d, c := setupEnv(t)
		d.setEnv(func(e *HostEnv) {
			e.HasSupervisor = true
			e.SupervisorID = "supA"
			e.BootStatus = harness.Status{State: harness.Ready, Generation: 2}
		})
		rep, _ := c.StartupDiagnostics(true, nil)
		did, cbErr := runChange(t, d, c, rep.Receipt, []string{"demo-plugin"}, false, false, false, func() {
			d.setEnv(func(e *HostEnv) {
				e.HasSupervisor = false
				e.SupervisorID = nil
				e.BootStatus = harness.Status{State: harness.Stopped}
			})
		})
		if did || cbErr == nil {
			t.Fatalf("expected supA->nil change to be rejected, got did=%v err=%v", did, cbErr)
		}
		if got := cfgStore.Get().DisabledPlugins; len(got) != 0 {
			t.Fatalf("config mutated despite supA->nil rejection: %v", got)
		}
		if d.stopCalls.Load() != 0 || d.startCalls.Load() != 0 {
			t.Fatalf("unexpected supervisor side effects: stop=%d start=%d", d.stopCalls.Load(), d.startCalls.Load())
		}
	})

	t.Run("reject-supA-to-supB-during-confirm", func(t *testing.T) {
		cfgStore, d, c := setupEnv(t)
		d.setEnv(func(e *HostEnv) {
			e.HasSupervisor = true
			e.SupervisorID = "supA"
			e.BootStatus = harness.Status{State: harness.Ready, Generation: 2}
		})
		rep, _ := c.StartupDiagnostics(true, nil)
		did, cbErr := runChange(t, d, c, rep.Receipt, []string{"demo-plugin"}, false, false, false, func() {
			d.setEnv(func(e *HostEnv) {
				e.HasSupervisor = true
				e.SupervisorID = "supB"
				e.BootStatus = harness.Status{State: harness.Ready, Generation: 2}
			})
		})
		if did || cbErr == nil {
			t.Fatalf("expected supA->supB change to be rejected, got did=%v err=%v", did, cbErr)
		}
		if got := cfgStore.Get().DisabledPlugins; len(got) != 0 {
			t.Fatalf("config mutated despite supA->supB rejection: %v", got)
		}
		if d.stopCalls.Load() != 0 || d.startCalls.Load() != 0 {
			t.Fatalf("unexpected supervisor side effects: stop=%d start=%d", d.stopCalls.Load(), d.startCalls.Load())
		}
	})

	t.Run("reject-config-store-replaced-during-confirm", func(t *testing.T) {
		cfgStore, d, c := setupEnv(t)
		otherStore, err := config.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		rep, _ := c.StartupDiagnostics(true, nil)
		did, cbErr := runChange(t, d, c, rep.Receipt, []string{"demo-plugin"}, false, false, false, func() {
			d.setEnv(func(e *HostEnv) {
				e.ConfigStore = otherStore
			})
		})
		if did || cbErr == nil || cbErr.Error() != i18n.T(i18n.KeyCmdStartupRuntimeChanged) {
			t.Fatalf("expected runtime-changed error on ConfigStore swap, got did=%v err=%v", did, cbErr)
		}
		if got := cfgStore.Get().DisabledPlugins; len(got) != 0 {
			t.Fatalf("original config mutated despite ConfigStore swap: %v", got)
		}
	})

	t.Run("online-disable-same-supervisor-succeeds-and-restarts", func(t *testing.T) {
		cfgStore, d, c := setupEnv(t)
		supA := &harness.Supervisor{}
		d.setEnv(func(e *HostEnv) {
			e.HasSupervisor = true
			e.SupervisorID = supA
			e.BootStatus = harness.Status{State: harness.Ready, Generation: 4}
		})
		rep, _ := c.StartupDiagnostics(true, nil)
		did, cbErr := runChange(t, d, c, rep.Receipt, []string{"demo-plugin"}, false, false, false, nil)
		if !did || cbErr != nil {
			t.Fatalf("online disable with same supervisor failed: did=%v err=%v note=%q", did, cbErr, c.PanelState(nil, "").Note)
		}
		if got := cfgStore.Get().DisabledPlugins; !reflect.DeepEqual(got, []string{"demo-plugin"}) {
			t.Fatalf("DisabledPlugins after online disable = %v, want [demo-plugin]", got)
		}
		if d.stopCalls.Load() != 1 || d.syncCalls.Load() != 1 || d.startCalls.Load() != 1 {
			t.Fatalf("expected stop=1 sync=1 start=1, got stop=%d sync=%d start=%d", d.stopCalls.Load(), d.syncCalls.Load(), d.startCalls.Load())
		}
		if note := c.PanelState(nil, "").Note; !strings.Contains(note, i18n.T(i18n.KeyCmdUpdatedPlugins)) {
			t.Fatalf("unexpected note after online disable: %q", note)
		}
	})
}

func TestValidateIsolatedTreeCleanExemptsVendorRuntimeLinks(t *testing.T) {
	// The Host loader deploys its packages as junctions under the profile's
	// node_modules pointing into the vendor tree. Without the exemption the
	// second isolated launch rejects its own profile and the instance can never
	// restart. A junction anywhere outside root that is NOT the vendor tree must
	// still fail.
	vendor := filepath.Join(t.TempDir(), "vendor")
	pkg := filepath.Join(vendor, "dsh-acp-agents")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHALEISLE_VENDOR", vendor)

	root := t.TempDir()
	modules := filepath.Join(root, "node_modules")
	if err := os.MkdirAll(modules, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(modules, "dsh-acp-agents")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, pkg).CombinedOutput(); err != nil {
			t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
		}
	} else if err := os.Symlink(pkg, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := ValidateIsolatedTreeClean(root); err != nil {
		t.Fatalf("vendor runtime link must be accepted, err=%v", err)
	}

	outside := t.TempDir()
	escape := filepath.Join(root, "logs")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", escape, outside).CombinedOutput(); err != nil {
			t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
		}
	} else if err := os.Symlink(outside, escape); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := ValidateIsolatedTreeClean(root); err == nil {
		t.Fatalf("non-vendor escaping junction %q must still be rejected", escape)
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
