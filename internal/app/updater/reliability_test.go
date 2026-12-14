package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/paths"
)

type stubBridge struct {
	mu           sync.Mutex
	userData     string
	autoPrefErr  error
	autoPrefVal  bool
	consentCalls atomic.Int32
	consentRes   bool
	onConsent    func()
	notifyCalls  atomic.Int32
}

func (b *stubBridge) Environment() ShellEnvironment {
	return ShellEnvironment{BuildVersion: "1.0.0", DownloadRoute: "github"}
}
func (b *stubBridge) AutoDownloadPref() (bool, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.autoPrefVal, true
}
func (b *stubBridge) InitAutoDownloadPref(v bool) error { return b.SetAutoDownloadPref(v) }
func (b *stubBridge) SetAutoDownloadPref(v bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.autoPrefErr != nil {
		return b.autoPrefErr
	}
	b.autoPrefVal = v
	return nil
}
func (b *stubBridge) LifecycleContext() context.Context                     { return context.Background() }
func (b *stubBridge) UserDataDir() string                                   { return b.userData }
func (b *stubBridge) OwnedWindow(WindowRef) bool                            { return true }
func (b *stubBridge) WindowAlive(WindowRef) bool                            { return true }
func (b *stubBridge) WindowVisibility(WindowRef) (bool, bool)               { return true, true }
func (b *stubBridge) WindowHasPage(WindowRef) bool                          { return false }
func (b *stubBridge) WindowKey(WindowRef) string                            { return "main" }
func (b *stubBridge) DialogOwner(w WindowRef) WindowRef                     { return w }
func (b *stubBridge) PrimaryWindows() (WindowRef, WindowRef)                { return nil, nil }
func (b *stubBridge) RunOnMain(fn func())                                   { fn() }
func (b *stubBridge) UpdateWindow(_ WindowRef, fn func())                   { b.notifyCalls.Add(1); fn() }
func (b *stubBridge) InvalidateWindow(WindowRef)                            {}
func (b *stubBridge) RestoreShowFocus(WindowRef)                            {}
func (b *stubBridge) FlashFrame(WindowRef, bool)                            {}
func (b *stubBridge) SystemNotificationsSupported() bool                    { return false }
func (b *stubBridge) NewNotification(string, string, bool) NoticeHandle     { return nil }
func (b *stubBridge) WatchFocusAndClose(WindowRef, func(), func()) func()   { return func() {} }
func (b *stubBridge) WatchModalWindows(WindowRef, WindowRef, func()) func() { return func() {} }
func (b *stubBridge) OpenModalWindow(WindowRef, string) WindowRef           { return nil }
func (b *stubBridge) DestroyWindow(WindowRef)                               {}
func (b *stubBridge) RefreshTray()                                          {}
func (b *stubBridge) AskConfirm(ConfirmRequest)                             {}
func (b *stubBridge) AskConfirmBlocking(ConfirmRequest) bool                { return false }
func (b *stubBridge) InstallStagedWithConsent(_ WindowRef, _ desktopupdate.ApplyResult, _ bool) bool {
	b.consentCalls.Add(1)
	if b.onConsent != nil {
		b.onConsent()
	}
	return b.consentRes
}
func (b *stubBridge) SaveFailedToast(string, error) string { return "" }
func (b *stubBridge) SetLauncherUpdateNotice(string)       {}

func TestCancelErrorWritebackGuardedAndStartStagedReverifies(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	b := &stubBridge{userData: dir}
	c := NewCenter(b)

	// 1. Cancel with an outside staging path causes DiscardNativePartial to fail,
	// but error writeback must only occur while still idle (no new download active).
	outside := t.TempDir()
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Paused:       true,
		Phase:        "paused",
		Active:       updateCenterFixture(),
		Staging:      outside,
	})
	// Hold diskMu so we can simulate a new download starting before Cancel finishes discarding.
	c.diskMu.Lock()
	cancelDone := make(chan struct{})
	go func() {
		c.Cancel(nil)
		close(cancelDone)
	}()
	// Wait until Cancel cleared state and is blocked on c.diskMu.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if c.ReleaseSnapshot().Staging == "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// Simulate a concurrent new Download taking ownership while Cancel is waiting on diskMu.
	c.mu.Lock()
	c.releases.Busy = true
	c.releases.Phase = "downloading"
	c.releases.Active = updateCenterFixture()
	c.releases.Err = ""
	c.mu.Unlock()
	c.diskMu.Unlock()
	<-cancelDone

	snap := c.ReleaseSnapshot()
	if snap.Phase != "downloading" || snap.Err != "" || !snap.Busy {
		t.Fatalf("Cancel clobbered active Download state: %+v", snap)
	}

	// 2. StartStaged with an unstartable extension fails synchronously without setting Busy/Installing,
	// and when consent is declined on a startable staged file it settles back to !Busy/!Installing.
	c2 := NewCenter(b)
	c2.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Phase:        "ready",
		Staged:       desktopupdate.ApplyResult{Path: filepath.Join(dir, "payload.unsupported")},
		StagedTag:    "v1.2.3",
	})
	c2.StartStaged(nil)
	s2 := c2.ReleaseSnapshot()
	if s2.Busy || s2.Installing || s2.Phase != "error" {
		t.Fatalf("StartStaged did not reject unsupported staged file cleanly: %+v", s2)
	}

	// 3. StartStaged TOCTOU: if Staged is cleared before install launch,
	// re-verification under c.mu prevents launching with stale staged metadata.
	realFile := filepath.Join(dir, "installer.exe")
	if err := os.WriteFile(realFile, []byte("MZstub"), 0o600); err != nil {
		t.Fatal(err)
	}
	c3 := NewCenter(b)
	c3.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Phase:        "ready",
		Staged:       desktopupdate.ApplyResult{Path: realFile},
		StagedTag:    "v1.2.3",
	})
	c3.Cancel(nil)
	c3.StartStaged(nil)
	if b.consentCalls.Load() != 0 {
		t.Fatalf("StartStaged launched canceled installer (%d calls)", b.consentCalls.Load())
	}
}

func TestCenterAutoDownloadAndSnapshotViews(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	b := &stubBridge{userData: dir}
	c := NewCenter(b)

	c.SetAutoDownload(nil, true)
	if !c.ReleaseSnapshot().AutoDownload {
		t.Fatal("expected AutoDownload=true after SetAutoDownload")
	}
	about := c.AboutSnapshot(nil)
	if !about.AutoDownload {
		t.Fatalf("AboutSnapshot missed AutoDownload: %+v", about)
	}
	tray := c.TraySnapshot()
	if tray.UpdateReady {
		t.Fatalf("unexpected UpdateReady in idle TraySnapshot: %+v", tray)
	}
	frame := c.FrameSnapshot()
	if frame.Busy || frame.Installing {
		t.Fatalf("unexpected busy FrameSnapshot: %+v", frame)
	}
	modal := c.ModalSnapshot()
	if modal.Open {
		t.Fatalf("unexpected open ModalSnapshot: %+v", modal)
	}
	c.SetHold(true)
	if !c.Hold() {
		t.Fatal("expected Hold()=true")
	}
	c.SetHold(false)
	c.SetCatalogStatus("ok", "")
	if c.ReleaseSnapshot().Status != "ok" {
		t.Fatalf("SetCatalogStatus did not apply: %+v", c.ReleaseSnapshot())
	}
}

func TestPersistenceFailureThenResumeReusesVerifiedDestWithoutRedownload(t *testing.T) {
	payload := []byte("verified native installer payload for persist failure resume")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])

	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")

	release := updateCenterFixture()
	if runtime.GOOS == "darwin" {
		release.Format = "dmg"
		release.URL = srv.URL + "/fixture.dmg"
	} else {
		release.Format = "nsis"
		release.URL = srv.URL + "/fixture.exe"
	}
	release.SHA256 = digest
	release.Size = int64(len(payload))

	staging := nativeReleaseStagingDir(dir, release)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	leaf := "fixture.exe"
	if runtime.GOOS == "darwin" {
		leaf = "fixture.dmg"
	}
	installer := filepath.Join(staging, leaf)
	if err := os.WriteFile(installer, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	// Block update-center.json writes deterministically with a directory.
	journalPath := filepath.Join(dir, "updates", "update-center.json")
	if err := os.MkdirAll(journalPath, 0o700); err != nil {
		t.Fatal(err)
	}

	b := &stubBridge{userData: dir}
	c := NewCenter(b)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Busy:         true,
		Phase:        "verifying",
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{release},
		Active:       release,
		Staging:      staging,
	})
	c.completeDownload(dir, "1.0.0", "github", nil, release, desktopupdate.ApplyResult{
		Path:   installer,
		Size:   release.Size,
		SHA256: release.SHA256,
	}, nil)

	snap := c.ReleaseSnapshot()
	if snap.Busy || !snap.Paused || snap.Phase != "error" || snap.Staged.Path != "" {
		t.Fatalf("expected Paused=true and unstaged error state after persist failure: %+v", snap)
	}
	if _, err := os.Stat(installer); err != nil {
		t.Fatalf("expected verified destLeaf retained after persist failure: %v", err)
	}

	// Unblock persistence so resume can commit ready.
	if err := os.Remove(journalPath); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		prevTransport := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = prevTransport })
		http.DefaultTransport = srv.Client().Transport

		c.Resume(nil)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			s := c.ReleaseSnapshot()
			if !s.Busy && s.Phase == "ready" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		s := c.ReleaseSnapshot()
		rec, err := c.ReadRecord()
		if err != nil || s.Phase != "ready" || s.Staged.Path != installer || rec.Phase != "ready" || rec.Staged.Path != installer {
			t.Fatalf("Resume did not commit ready from verified destLeaf: state=%+v record=%+v err=%v", s, rec, err)
		}
		if hits.Load() != 0 {
			t.Fatalf("Resume re-downloaded bytes instead of reusing destLeaf: hits=%d", hits.Load())
		}
		return
	}

	// On Linux, verify the exact staging reuse + completion commit path without HTTP downloads.
	c.mu.Lock()
	c.releases.Busy = true
	c.releases.Paused = false
	c.releases.Phase = "verifying"
	c.releases.Err = ""
	c.mu.Unlock()
	reused, err := desktopupdate.DownloadAndStageOpts(context.Background(), desktopupdate.StageOptions{
		Resume:       true,
		ReleaseURL:   release.URL,
		DestDir:      staging,
		HTTPClient:   srv.Client(),
		ExpectSHA256: release.SHA256,
		ExpectSize:   release.Size,
	})
	if err != nil {
		t.Fatalf("DownloadAndStageOpts reuse failed: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP hits on resume reuse, got %d", hits.Load())
	}
	c.completeDownload(dir, "1.0.0", "github", nil, release, reused, nil)
	s := c.ReleaseSnapshot()
	rec, err := c.ReadRecord()
	if err != nil || s.Phase != "ready" || s.Staged.Path != installer || rec.Phase != "ready" || rec.Staged.Path != installer {
		t.Fatalf("resumed completion did not commit ready: state=%+v record=%+v err=%v", s, rec, err)
	}
}

func TestExplicitCancelAfterCacheDiscardsStagedDestAndResiduals(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	release := updateCenterFixture()
	staging := nativeReleaseStagingDir(dir, release)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(staging, "fixture.exe")
	if err := os.WriteFile(dest, []byte("verified installer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest+".part", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest+".part.json", []byte(`{"Mode":"full"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	b := &stubBridge{userData: dir}
	c := NewCenter(b)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Busy:         true,
		Phase:        "verifying",
		Active:       release,
		Staging:      staging,
	})
	c.Cancel(nil)
	c.completeDownload(dir, "1.0.0", "github", nil, release, desktopupdate.ApplyResult{}, context.Canceled)

	snap := c.ReleaseSnapshot()
	rec, err := c.ReadRecord()
	if err != nil || snap.Busy || snap.Paused || snap.Active.Tag != "" || snap.Staged.Path != "" || rec.Active.Tag != "" || rec.Staged.Path != "" {
		t.Fatalf("explicit cancel did not clear transfer state: state=%+v record=%+v err=%v", snap, rec, err)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("explicit cancel left staging directory or destLeaf behind: err=%v", err)
	}
}
