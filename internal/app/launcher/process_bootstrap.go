package launcherctl

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"time"

	"whaleisle/internal/config"
	"whaleisle/internal/credentials"
	"whaleisle/internal/desktop/imgcache"
	"whaleisle/internal/desktop/media"
	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/paths"
	"whaleisle/internal/recovery"
	"whaleisle/internal/store/session"
)

// EnvGateExercisePet enables the desktop pet gate check in isolated QA runs.
const EnvGateExercisePet = "WHALEISLE_GATE_EXERCISE_PET"

// LaunchArgs captures parsed process command-line flags needed by shell startup.
type LaunchArgs struct {
	Args                []string
	Background          bool
	OpenSettings        bool
	ManagedLauncherStop bool
}

// ParseLaunchArgs inspects os.Args without requiring UI packages to import os.
func ParseLaunchArgs() LaunchArgs {
	args := slices.Clone(os.Args)
	return LaunchArgs{
		Args:                args,
		Background:          slices.Contains(args, "--background"),
		OpenSettings:        slices.Contains(args, "--settings"),
		ManagedLauncherStop: len(args) > 1 && args[1] == "--managed-launcher-stop",
	}
}

// DesktopPetGateEnabled reports whether the desktop pet companion should be
// armed for the current process. Isolated QA runs normally suppress it unless
// WHALEISLE_GATE_EXERCISE_PET=1 is set explicitly by the zero-WebView2 gate.
func DesktopPetGateEnabled() bool {
	return !IsolatedDesktopRun() || os.Getenv(EnvGateExercisePet) == "1"
}

// RunCatalogTrustProbeIfRequested handles the offline catalog trust probe CLI
// flag if present in os.Args. When it returns true the caller should exit
// immediately (non-zero failures exit the process directly with standard codes).
func RunCatalogTrustProbeIfRequested(buildVersion string) bool {
	if len(os.Args) <= 1 || os.Args[1] != desktopupdate.NativeCatalogTrustProbe {
		return false
	}
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "The offline catalog trust report does not take arguments")
		os.Exit(2)
	}
	if err := desktopupdate.WriteNativeCatalogTrustReport(os.Stdout, buildVersion); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return true
}

// StartStackDump enables periodic goroutine stack dumps when
// WHALEISLE_STACK_DUMP is configured. Isolated runs validate and open dump
// files through the isolated diagnostic file policy.
func StartStackDump() error {
	dump := strings.TrimSpace(os.Getenv("WHALEISLE_STACK_DUMP"))
	if dump == "" {
		return nil
	}
	probeTarget := fmt.Sprintf("%s.%d.0", dump, os.Getpid())
	if IsolatedDesktopRun() {
		if _, err := ValidateIsolatedDiagnosticPath(probeTarget); err != nil {
			return fmt.Errorf("stack dump path %q: %w", probeTarget, err)
		}
	}
	go func() {
		for i := 0; i < 10; i++ {
			time.Sleep(20 * time.Second)
			target := fmt.Sprintf("%s.%d.%d", dump, os.Getpid(), i)
			var (
				f   *os.File
				err error
			)
			if IsolatedDesktopRun() {
				f, _, err = OpenIsolatedDiagnosticFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			} else {
				f, err = os.Create(target)
			}
			if err == nil {
				_ = pprof.Lookup("goroutine").WriteTo(f, 2)
				_ = f.Close()
			}
		}
	}()
	return nil
}

// ProfileHandle binds the resolved user-data directory and optional isolated
// os.Root handle so cmd/whaleisle never has to import os directly for profile I/O.
type ProfileHandle struct {
	UserData string
	Root     *os.Root
}

// ResolveProfileHandle returns the active user-data directory and, in isolated
// desktop runs, the verified bound *os.Root handle. Returns false when an
// isolated run lacks its bound root handle.
func ResolveProfileHandle() (ProfileHandle, bool) {
	userData := paths.UserDataDir()
	if !paths.IsolatedDesktopRun() {
		return ProfileHandle{UserData: userData}, true
	}
	boundCanon, root, _, ok := paths.BoundIsolatedUserData()
	if !ok || root == nil {
		return ProfileHandle{}, false
	}
	return ProfileHandle{UserData: boundCanon, Root: root}, true
}

// InitCaches initializes the remote image cache, media cache, and attachment
// cache rooted at this profile handle. Returns the image cache if created so
// the UI layer can wire chat.SetRemoteImageCache without introducing UI imports
// into internal/app/launcher.
func (p ProfileHandle) InitCaches() *imgcache.Cache {
	if p.Root != nil {
		var (
			cache      *imgcache.Cache
			cacheFetch func(context.Context, string) (string, error)
		)
		if imgRoot, imgDir, imgErr := paths.OpenBoundIsolatedSubdir(filepath.Join("cache", "images"), true); imgErr != nil {
			log.Println("imgcache:", imgErr)
		} else {
			paths.RegisterBoundIsolatedRoot(imgRoot)
			cache = imgcache.NewInRoot(imgDir, imgRoot)
			cacheFetch = cache.Fetch
		}
		mediaRoot, mediaDir, mediaErr := paths.OpenBoundIsolatedSubdir(filepath.Join("cache", "media"), true)
		if mediaErr != nil {
			log.Println("media:", mediaErr)
			media.Init(media.Config{})
		} else {
			paths.RegisterBoundIsolatedRoot(mediaRoot)
			media.Init(media.Config{CacheDir: mediaDir, CacheRoot: mediaRoot, Fetch: cacheFetch})
		}
		if attRoot, attDir, attErr := paths.OpenBoundIsolatedSubdir(filepath.Join("cache", "attachments"), true); attErr != nil {
			log.Println("attachments:", attErr)
			session.SetAttachmentCacheRoot("", nil)
		} else {
			paths.RegisterBoundIsolatedRoot(attRoot)
			session.SetAttachmentCacheRoot(attDir, attRoot)
		}
		return cache
	}

	imgDir := imgcache.Dir(p.UserData)
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		log.Println("imgcache:", err)
		media.Init(media.Config{CacheDir: filepath.Join(p.UserData, "cache", "media")})
		return nil
	}
	cache := imgcache.New(imgDir)
	media.Init(media.Config{CacheDir: filepath.Join(p.UserData, "cache", "media"), Fetch: cache.Fetch})
	attDir := filepath.Join(p.UserData, "cache", "attachments")
	session.SetAttachmentCacheDir(attDir)
	return cache
}

// OpenConfig opens config.json under this profile handle.
func (p ProfileHandle) OpenConfig() (*config.Store, error) {
	if p.Root != nil {
		return config.OpenInRoot(p.UserData, p.Root)
	}
	return config.Open(p.UserData)
}

// LoadCredentials reads credentials under this profile handle.
func (p ProfileHandle) LoadCredentials() (credentials.Credentials, error) {
	return credentials.LoadInRoot(p.UserData, p.Root)
}

// HasMarker reports whether the named marker file exists under this profile.
func (p ProfileHandle) HasMarker(name string) bool {
	if p.Root != nil {
		_, err := p.Root.Stat(name)
		return err == nil
	}
	_, err := os.Stat(filepath.Join(p.UserData, name))
	return err == nil
}

// OpenStartupRecovery opens the startup recovery store under this profile handle.
func (p ProfileHandle) OpenStartupRecovery(ctrl *Controller, cfg *config.Store, buildVersion string) {
	if ctrl == nil {
		return
	}
	ctrl.OpenStartupRecoveryInRoot(p.UserData, p.Root, cfg, buildVersion)
}

// OpenRecoveryStore opens the resume recovery store under this profile handle
// and reports whether a persisted resume file already exists alongside its
// initial snapshot.
func (p ProfileHandle) OpenRecoveryStore() (store *recovery.Store, saved recovery.State, exists bool, err error) {
	if p.Root != nil {
		store, err = recovery.OpenInRoot(p.UserData, p.Root)
	} else {
		store, err = recovery.Open(p.UserData)
	}
	if err != nil {
		return nil, recovery.State{}, false, err
	}
	saved = store.Snapshot()
	var statErr error
	if p.Root != nil {
		_, statErr = p.Root.Stat(recovery.FileName)
	} else {
		_, statErr = os.Stat(store.Path())
	}
	return store, saved, statErr == nil, nil
}

// WriteProfileMarker creates a once-per-profile marker file (ignoring EEXIST).
// Failures are logged only; markers are a convenience, never a hard failure.
func WriteProfileMarker(dir, name string) {
	if paths.IsolatedDesktopRun() {
		root, _, err := paths.OpenBoundIsolatedSubdir("", false)
		if err != nil {
			log.Println("welcome marker:", err)
			return
		}
		defer root.Close()
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if !errors.Is(err, os.ErrExist) {
				log.Println("welcome marker:", err)
			}
			return
		}
		_ = f.Close()
		return
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Println("welcome marker:", err)
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if !errors.Is(err, os.ErrExist) {
			log.Println("welcome marker:", err)
		}
		return
	}
	_ = f.Close()
}
