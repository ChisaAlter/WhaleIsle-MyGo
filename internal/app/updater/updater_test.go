package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/hostprovenance"
	"whaleisle/internal/paths"
	"whaleisle/internal/state"
	"whaleisle/internal/ui/i18n"
)

func updateCenterFixture() desktopupdate.NativeRelease {
	return desktopupdate.NativeRelease{
		Feed: desktopupdate.Feed{
			Version: "1.2.3",
			URL:     "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.3/fixture.exe",
			SHA256:  strings.Repeat("a", 64),
			Size:    16,
		},
		Tag:           "v1.2.3",
		Platform:      runtime.GOOS,
		Arch:          runtime.GOARCH,
		Format:        "nsis",
		DownloadRoute: "github",
	}
}

func TestNativeUpdateCenterRestoresPinnedPauseAndPreference(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("installed native installer recovery baseline is Windows")
	}
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	release := updateCenterFixture()
	c := NewCenterForTest(nil, "1.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		AutoDownload:   true,
		Paused:         true,
		Phase:          "paused",
		Active:         release,
		Route:          "cnb",
		RequireRuntime: true,
		Received:       8,
		Total:          16,
		Staging:        nativeReleaseStagingDir(dir, release),
	})
	c.Persist()

	reopened := NewCenterForTest(nil, "1.2.2", "github")
	reopened.EnsureLoaded()
	r := reopened.ReleaseSnapshot()
	if !r.CenterLoaded || !r.Paused || r.Busy || !r.AutoDownload || !r.RequireRuntime || r.Active.URL != release.URL || r.Active.DownloadRoute != "github" || r.Received != 8 {
		t.Fatalf("recovery=%+v", r)
	}
	if r.Staged.Path != "" {
		t.Fatal("partial file became an installer")
	}
	reopened.Cancel(nil)

	reopened2 := NewCenterForTest(nil, "1.2.2", "github")
	reopened2.EnsureLoaded()
	r2 := reopened2.ReleaseSnapshot()
	if r2.Active.Tag != "" || r2.Paused || !r2.AutoDownload {
		t.Fatal("cancel or preference did not persist")
	}
}

func TestNativeUpdateCenterPreservesMalformedStateAndBoundsDiscard(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	updatesDir := filepath.Join(dir, "updates")
	if err := os.MkdirAll(updatesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(updatesDir, "update-center.json")
	if err := os.WriteFile(name, []byte("invalid fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewCenter(nil)
	c.EnsureLoaded()
	if c.ReleaseSnapshot().Err == "" {
		t.Fatal("corrupt recovery was hidden")
	}
	preserved, err := filepath.Glob(name + ".invalid-*")
	if err != nil || len(preserved) != 1 {
		t.Fatalf("original not preserved: %v %v", preserved, err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if DiscardNativePartial(dir, outside) == nil {
		t.Fatal("outside directory was accepted for recursive removal")
	}
	if b, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(b) != "keep" {
		t.Fatal("unrelated recovery material changed")
	}
}

func TestNativeUpdateCancelDoesNotMutateInstallAdmission(t *testing.T) {
	c := NewCenter(nil)
	c.RestoreReleaseState(ReleaseState{Busy: true, Installing: true, Phase: "installing", StagedTag: "v1.2.3"})
	c.Cancel(nil)
	r := c.ReleaseSnapshot()
	if r.CancelRequested || !r.Installing || r.Phase != "installing" || r.StagedTag != "v1.2.3" {
		t.Fatalf("download cancellation changed installer admission: %+v", r)
	}
}

func TestNativeAutomaticDownloadRetiresAfterIndependentUpgrade(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("native installer fixture is Windows NSIS")
	}
	previousTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "")
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")
	t.Setenv(paths.EnvVendor, "")

	payload := []byte("inert native installer fixture; never executed")
	digest := sha256.Sum256(payload)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	http.DefaultTransport = server.Client().Transport

	for _, explicit := range []bool{false, true} {
		name := "automatic"
		if explicit {
			name = "explicit"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv(paths.EnvUserData, t.TempDir())
			release := updateCenterFixture()
			release.URL = server.URL + "/fixture.exe"
			release.Size = int64(len(payload))
			release.SHA256 = hex.EncodeToString(digest[:])

			c := NewCenterForTest(nil, "1.2.2", "github")
			c.SetVendorReady(true)
			c.RestoreReleaseState(ReleaseState{
				CenterLoaded: true,
				Initialized:  true,
				AutoDownload: true,
				Rows:         []desktopupdate.NativeRelease{release},
				Route:        "github",
				CatalogRoute: "github",
			})
			if explicit {
				c.Download(nil, release.PackageKey(), false)
			} else {
				c.MaybeAutoDownload(nil)
			}

			deadline := time.Now().Add(20 * time.Second)
			var record NativeUpdateRecord
			for time.Now().Before(deadline) {
				rec, err := c.ReadRecord()
				snap := c.ReleaseSnapshot()
				if !snap.Busy && err == nil && rec.Phase == "ready" {
					if rec.Staged.Path == "" || rec.StagedTag != release.Tag || rec.Staged.SHA256 != release.SHA256 || rec.Staged.Size != release.Size {
						t.Fatalf("ready published without a complete durable installer identity: %+v", rec)
					}
					record = rec
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if record.Phase != "ready" || record.ExplicitVersion != explicit {
				t.Fatalf("download intent was not persisted: record=%+v state=%+v", record, c.ReleaseSnapshot())
			}

			reopened := NewCenterForTest(nil, release.Version, "github")
			reopened.EnsureLoaded()
			snap2 := reopened.ReleaseSnapshot()
			if explicit && snap2.Staged.Path == "" {
				t.Fatal("explicit reinstall was retired")
			}
			if !explicit && snap2.Active.Tag != "" {
				t.Fatal("automatic download survived an independent upgrade to the same version")
			}
		})
	}
}

func TestNativeDownloadCompletionPublishesAfterPersistence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	release := updateCenterFixture()
	c := NewCenterForTest(nil, "1.2.2", "github")
	c.RestoreReleaseState(ReleaseState{Busy: true, Phase: "verifying", Active: release, ExplicitVersion: true})
	staged := desktopupdate.ApplyResult{Path: filepath.Join(nativeReleaseStagingDir(dir, release), "fixture.exe"), SHA256: release.SHA256, Size: release.Size}
	c.diskMu.Lock()
	done := make(chan struct{})
	go func() {
		c.completeDownload(dir, "1.2.2", "github", nil, release, staged, nil)
		close(done)
	}()
	// While persistence is unavailable, polling every UI surface must still
	// see an in-flight update rather than an installable in-memory result.
	snap := c.ReleaseSnapshot()
	tray := c.TraySnapshot()
	if !snap.Busy || snap.Phase == "ready" || snap.Staged.Path != "" || tray.UpdateReady {
		c.diskMu.Unlock()
		t.Fatal("download became ready before its record could be committed")
	}
	c.diskMu.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("download completion did not finish")
	}
	snap = c.ReleaseSnapshot()
	record, err := c.ReadRecord()
	if err != nil || snap.Busy || snap.Phase != "ready" || record.Phase != "ready" || record.Staged.Path != staged.Path || record.StagedTag != release.Tag || !record.ExplicitVersion {
		t.Fatalf("published completion and record disagree: state=%+v record=%+v err=%v", snap, record, err)
	}
}

func TestNativeDownloadCompletionPersistenceFailureRetainsBytesWithoutInstall(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	release := updateCenterFixture()
	staging := nativeReleaseStagingDir(dir, release)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	installer := filepath.Join(staging, "fixture.exe")
	if err := os.WriteFile(installer, []byte("verified fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory in place of the journal deterministically refuses atomic
	// promotion on Windows and Unix without changing user filesystem rights.
	if err := os.Mkdir(filepath.Join(dir, "updates", "update-center.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := NewCenterForTest(nil, "1.2.2", "github")
	c.RestoreReleaseState(ReleaseState{Busy: true, Phase: "verifying", Active: release, Staging: staging})
	journal := c.completeDownload(dir, "1.2.2", "github", nil, release, desktopupdate.ApplyResult{Path: installer, Size: release.Size, SHA256: release.SHA256}, nil)
	snap := c.ReleaseSnapshot()
	if snap.Busy || snap.Phase != "error" || snap.Err == "" || !snap.Paused || snap.Staged.Path != "" || c.TraySnapshot().UpdateReady || journal.Phase != desktopupdate.JournalPhaseError {
		t.Fatalf("uncommitted installer was offered: %+v journal=%+v", snap, journal)
	}
	if _, err := os.Stat(installer); err != nil {
		t.Fatalf("verified download was lost instead of being kept for resume: %v", err)
	}
}

func TestNativeDownloadCompletionHonorsAcceptedCancel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	release := updateCenterFixture()
	staging := nativeReleaseStagingDir(dir, release)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	installer := filepath.Join(staging, "fixture.exe")
	if err := os.WriteFile(installer, []byte("inert fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewCenterForTest(nil, "1.2.2", "github")
	c.RestoreReleaseState(ReleaseState{Busy: true, Phase: "verifying", Active: release, Staging: staging})
	c.Cancel(nil)
	c.completeDownload(dir, "1.2.2", "github", nil, release, desktopupdate.ApplyResult{Path: installer}, nil)
	snap := c.ReleaseSnapshot()
	record, err := c.ReadRecord()
	if err != nil || snap.Busy || snap.Active.Tag != "" || snap.Staged.Path != "" || record.Active.Tag != "" || record.Staged.Path != "" {
		t.Fatalf("accepted cancellation became a ready installer: state=%+v record=%+v err=%v", snap, record, err)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("cancelled owned partial was retained: %v", err)
	}
}

func TestAboutOffersFinalReleaseToSameCorePrerelease(t *testing.T) {
	release := updateCenterFixture()
	c := NewCenterForTest(nil, release.Version+"-rc.1", "github")
	c.RestoreReleaseState(ReleaseState{CenterLoaded: true, Rows: []desktopupdate.NativeRelease{release}})
	snap := c.AboutSnapshot(nil)
	if snap.UpdateVersion != release.Version || snap.UpdatePhase != "available" {
		t.Fatalf("final release was hidden from prerelease installation: %+v", snap)
	}
}

func TestAboutSnapshotWithoutHostRestoresPausedStateAndErrors(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("persisted native installer fixture uses the installed Windows baseline")
	}
	previous := i18n.Locale()
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(previous) })

	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	release := updateCenterFixture()
	seed := NewCenterForTest(nil, "1.2.2", "github")
	seed.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		AutoDownload:   true,
		RequireRuntime: true,
		Paused:         true,
		Phase:          "paused",
		Active:         release,
		Received:       8,
		Total:          16,
	})
	seed.Persist()

	reopened := NewCenterForTest(nil, "1.2.2", "github")
	about := reopened.AboutSnapshot(nil)
	if !about.CenterLoaded || !about.AutoDownload || !about.RequireRuntime || about.UpdatePhase != "paused" || about.UpdatePercent != 50 {
		t.Fatalf("About took an unrestored update snapshot: %+v", about)
	}

	// Corrupt journal surface
	t.Setenv(paths.EnvUserData, t.TempDir())
	updatesDir := filepath.Join(paths.UserDataDir(), "updates")
	if err := os.MkdirAll(updatesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(updatesDir, "update-center.json"), []byte("synthetic malformed"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := NewCenterForTest(nil, "1.2.2", "github")
	brokenAbout := broken.AboutSnapshot(nil)
	if brokenAbout.UpdatePhase != "error" || !strings.Contains(brokenAbout.UpdateStatus, "Could not read update recovery state") {
		t.Fatalf("recovery error was hidden: %+v", brokenAbout)
	}
}

func TestUpdateDownloadProgressAndDetailFormatting(t *testing.T) {
	if got := DownloadDetail(0, 0); got != "" {
		t.Fatalf("empty detail = %q", got)
	}
	if got := DownloadDetail(1536, 0); got != "2 KB" {
		t.Fatalf("received-only detail = %q", got)
	}
	if got := DownloadDetail(1500000, 29000000); got != "1.4 MB / 27.7 MB" {
		t.Fatalf("detail = %q", got)
	}
	if got := DownloadPercent(0, 0); got >= 0 {
		t.Fatalf("unknown total percent = %v", got)
	}
	if got := DownloadPercent(5, 10); got != 50 {
		t.Fatalf("percent = %v", got)
	}
	if got := DownloadPercent(20, 10); got != 100 {
		t.Fatalf("clamped percent = %v", got)
	}
	if got := FormatBytes(3 * 1024 * 1024 * 1024); got != "3.00 GB" {
		t.Fatalf("gigabytes = %q", got)
	}
	if got := FormatBytes(12); got != "12 B" {
		t.Fatalf("bytes = %q", got)
	}
}

func TestUpdateAvailableDetailKeepsEvidenceBounded(t *testing.T) {
	res := desktopupdate.Result{
		Status:              desktopupdate.StatusUpdateAvailable,
		Version:             "2.0.0",
		ReleaseURL:          "https://example.com/secret-installer.exe",
		SHA256:              "abc123",
		Size:                2048,
		IncrementalPossible: true,
	}
	got := AvailableDetail(res, " CNB ")
	for _, want := range []string{"2.0.0", "cnb", "2 KB", "abc123"} {
		if !strings.Contains(got, want) {
			t.Fatalf("detail %q does not contain %q", got, want)
		}
	}
	if strings.Contains(got, "secret-installer") || strings.Contains(got, "example.com") {
		t.Fatalf("detail leaked download URL: %q", got)
	}
	if got := AvailableDetail(desktopupdate.Result{}, ""); got != "" {
		t.Fatalf("empty detail = %q", got)
	}
}

func TestUpdateJournalRecordsAndStaysBestEffort(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	c := NewCenterForTest(nil, "1.0.0", "github")
	c.RecordAction(desktopupdate.JournalActionCheckRequested)
	c.RecordCheckResult(desktopupdate.Result{Status: desktopupdate.StatusUpdateAvailable, Version: "2.0.0"}, nil)
	percent := 42.5
	c.RecordState(desktopupdate.JournalState{Phase: desktopupdate.JournalPhaseDownloading, Version: "2.0.0", Percent: &percent})
	c.RecordState(desktopupdate.JournalState{Phase: desktopupdate.JournalPhaseError, FailedOperation: "download", Message: "dial tcp: ETIMEDOUT"})

	files, err := filepath.Glob(filepath.Join(dir, JournalDirectory, "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("journal files = %v (%v)", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{`"event":"started"`, `"event":"check-requested"`, `"phase":"available"`, `"targetVersion":"2.0.0"`, `"percent":42`, `"errorCode":"ETIMEDOUT"`, `"failedOperation":"download"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("journal missing %s: %s", want, text)
		}
	}
	if strings.Contains(text, "dial tcp") {
		t.Fatalf("journal kept raw diagnostics: %s", text)
	}

	blockedDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(blockedDir, JournalDirectory), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(paths.EnvUserData, blockedDir)
	c2 := NewCenterForTest(nil, "1.0.0", "github")
	c2.RecordAction(desktopupdate.JournalActionCheckRequested)
	c2.RecordAction(desktopupdate.JournalActionDownloadRequested)
	if !c2.JournalFailed() {
		t.Fatal("journal failure was not remembered")
	}
}

func TestCheckMessageUsesProductCopy(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	cases := []struct {
		name string
		res  desktopupdate.Result
		err  error
		want string
		deny string
	}{
		{"unconfigured", desktopupdate.Result{Status: desktopupdate.StatusNotConfigured, Message: "MyGo updater feed not configured"}, nil, "no update feed configured", "not_configured"},
		{"latest", desktopupdate.Result{Status: desktopupdate.StatusUpToDate, Version: "1.2.3"}, nil, "latest version", "up_to_date"},
		{"available", desktopupdate.Result{Status: desktopupdate.StatusUpdateAvailable, Version: "2.0.0", ReleaseURL: "https://example.com/r"}, nil, "2.0.0", "update_available"},
		{"failure", desktopupdate.Result{}, errors.New("dial tcp 10.0.0.1:443: connection refused"), "network is unavailable", "dial tcp"},
	}
	for _, tc := range cases {
		got := CheckMessage(tc.res, tc.err)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: message %q lacks %q", tc.name, got, tc.want)
		}
		if tc.deny != "" && strings.Contains(got, tc.deny) {
			t.Errorf("%s: raw status %q leaked: %q", tc.name, tc.deny, got)
		}
	}
}

func TestCenterConcurrentSnapshotAndPersist(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	c := NewCenterForTest(nil, "1.0.0", "github")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			c.SetHold(id%2 == 0)
			_ = c.Hold()
			_ = c.AboutSnapshot(nil)
			_ = c.TraySnapshot()
			_ = c.FrameSnapshot()
			c.Persist()
		}(i)
	}
	wg.Wait()
}

func testNativeReleaseRow(version, hostCommit, readinessGuard string, runtimeIncluded bool) desktopupdate.NativeRelease {
	return desktopupdate.NativeRelease{
		Feed: desktopupdate.Feed{
			Version: version,
			URL:     "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v" + version + "/WhaleIsle-MyGo-Setup-" + version + ".exe",
			SHA256:  strings.Repeat("a", 64),
			Size:    2048,
		},
		Tag:                "v" + version,
		Platform:           "windows",
		Arch:               "amd64",
		Format:             "nsis",
		DownloadRoute:      "github",
		PackageKind:        "full",
		RuntimeIncluded:    runtimeIncluded,
		HostSourceCommit:   hostCommit,
		HostReadinessGuard: readinessGuard,
	}
}

func TestLiveV030AndFutureV040CatalogDetectionOnOlderBuilds(t *testing.T) {
	rc5, ok := hostprovenance.SessionRuntimeByVersion("0.2.2-rc.5")
	if !ok {
		t.Fatal("missing 0.2.2-rc.5 pin in hostprovenance")
	}

	rowsV030 := []desktopupdate.NativeRelease{
		testNativeReleaseRow("0.3.0", rc5.Commit, rc5.ReadinessGuard, true),
	}
	for i := range rowsV030 {
		if err := rowsV030[i].Validate("windows", "amd64", true); err != nil {
			t.Fatalf("v0.3.0 validation failed: %v", err)
		}
	}
	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		RequireRuntime: true,
		Rows:           rowsV030,
		Route:          "github",
		CatalogRoute:   "github",
	})
	about := c.AboutSnapshot(nil)
	if about.UpdatePhase != "available" || about.UpdateVersion != "0.3.0" {
		t.Fatalf("0.2.2 did not detect live v0.3.0: %+v", about)
	}
	launch := c.PrepareLauncherModel(nil, false)
	if !launch.UpdateAvailable || !strings.Contains(launch.UpdateStatus, "0.3.0") {
		t.Fatalf("launcher did not offer v0.3.0: %+v", launch)
	}

	rowsV040 := []desktopupdate.NativeRelease{
		testNativeReleaseRow("0.4.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", true),
	}
	for i := range rowsV040 {
		if err := rowsV040[i].Validate("windows", "amd64", true); err != nil {
			t.Fatalf("future v0.4.0 validation failed: %v", err)
		}
	}
	cNext := NewCenterForTest(nil, "0.3.0", "github")
	cNext.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		RequireRuntime: true,
		Rows:           rowsV040,
		Route:          "github",
		CatalogRoute:   "github",
	})
	aboutNext := cNext.AboutSnapshot(nil)
	if aboutNext.UpdatePhase != "available" || aboutNext.UpdateVersion != "0.4.0" {
		t.Fatalf("0.3.0 did not detect future v0.4.0: %+v", aboutNext)
	}
}

func TestIncompatibleCatalogSurfacesNonBlockingStatusWithoutAutoDownload(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	row := testNativeReleaseRow("0.4.0", strings.Repeat("c", 40), hostprovenance.SourceBuildGuard(), true)
	verr := row.Validate("windows", "amd64", true)
	if verr == nil {
		t.Fatal("expected frozen source guard on unknown commit to fail validation")
	}
	row.UnavailableKind = desktopupdate.IncompatibilityOf(verr)
	row.UnavailableReason = localizedIncompatibility(row.UnavailableKind)

	c := NewCenterForTest(nil, "0.3.0", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		AutoDownload:   true,
		RequireRuntime: true,
		Rows:           []desktopupdate.NativeRelease{row},
		Route:          "github",
		CatalogRoute:   "github",
	})

	if phase := settledNativeReleasePhase(c.releases, "0.3.0"); phase != "incompatible" {
		t.Fatalf("settled phase = %q, want incompatible", phase)
	}
	c.releases.Phase = "incompatible"

	about := c.AboutSnapshot(nil)
	if about.UpdatePhase != "incompatible" || about.UpdateVersion != "0.4.0" || about.IncompatibleReason != errcopy.SentenceFor("UPDATE_HOST_MISMATCH", "") {
		t.Fatalf("AboutSnapshot = %+v", about)
	}
	if strings.Contains(strings.ToLower(about.IncompatibleReason), "readiness guard") {
		t.Fatalf("raw diagnostic leaked into About IncompatibleReason: %q", about.IncompatibleReason)
	}

	launch := c.PrepareLauncherModel(nil, false)
	if launch.UpdateAvailable || launch.IncompatibleReason == "" {
		t.Fatalf("LauncherSnapshot = %+v", launch)
	}

	frame := c.FrameSnapshot()
	if frame.Phase != "incompatible" || !strings.Contains(frame.Detail, "0.4.0") {
		t.Fatalf("FrameSnapshot = %+v", frame)
	}

	c.MaybeAutoDownload(nil)
	if snap := c.ReleaseSnapshot(); snap.Busy || snap.Phase != "incompatible" {
		t.Fatalf("MaybeAutoDownload started on incompatible catalog: %+v", snap)
	}

	win := new(int)
	c.mu.Lock()
	scope, rel := c.startupUpdateScopeLocked(ShellEnvironment{BuildVersion: "0.3.0", DownloadRoute: "github"}, true, win, "main", c.releases, false)
	c.mu.Unlock()
	if scope.Tag != "" || rel.Tag != "" {
		t.Fatalf("startup attention triggered on incompatible release: scope=%+v rel=%+v", scope, rel)
	}
}

func TestInitializedCurrentCatalogPhase(t *testing.T) {
	older := testNativeReleaseRow("0.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", true)
	c := NewCenterForTest(nil, "0.3.0", "github")
	r := ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		RequireRuntime: true,
		Rows:           []desktopupdate.NativeRelease{older},
		Route:          "github",
		CatalogRoute:   "github",
	}
	if got := settledNativeReleasePhase(r, "0.3.0"); got != "current" {
		t.Fatalf("settled phase = %q, want current", got)
	}
	c.RestoreReleaseState(r)
	if about := c.AboutSnapshot(nil); about.UpdatePhase != "current" {
		t.Fatalf("AboutSnapshot.UpdatePhase = %q, want current", about.UpdatePhase)
	}
}

func TestVendorReadyTransitionUnblocksShellOnlyReleaseAndPreservesActiveVersion(t *testing.T) {
	shellOnly := testNativeReleaseRow("0.3.0", "", "", false)
	if err := shellOnly.Validate("windows", "amd64", false); err != nil {
		t.Fatalf("shell-only row failed intrinsic validation: %v", err)
	}
	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		RequireRuntime: true,
		Rows:           []desktopupdate.NativeRelease{shellOnly},
		Route:          "github",
		CatalogRoute:   "github",
	})
	if snap := c.AboutSnapshot(nil); snap.UpdatePhase != "incompatible" {
		t.Fatalf("before vendorReady: phase = %q, want incompatible", snap.UpdatePhase)
	}
	c.SetVendorReady(true)
	if snap := c.AboutSnapshot(nil); snap.UpdatePhase != "available" || snap.UpdateVersion != "0.3.0" {
		t.Fatalf("after SetVendorReady(true): %+v", snap)
	}

	pausedActive := testNativeReleaseRow("0.2.9", "", "", true)
	c2 := NewCenterForTest(nil, "0.2.2", "github")
	c2.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		RequireRuntime: true,
		Paused:         true,
		Phase:          "paused",
		Active:         pausedActive,
		Received:       50,
		Total:          100,
		Rows:           []desktopupdate.NativeRelease{shellOnly},
		Route:          "github",
		CatalogRoute:   "github",
	})
	about := c2.AboutSnapshot(nil)
	if about.UpdatePhase != "paused" || about.UpdateVersion != "0.2.9" || about.UpdatePercent != 50 {
		t.Fatalf("paused download version/progress overwritten by newer catalog row: %+v", about)
	}
}

func TestPrepareLauncherModelAndSetVendorReadyPreserveActivePhases(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	row := testNativeReleaseRow("0.3.0", "", "", false)
	row.Platform = runtime.GOOS
	row.Arch = runtime.GOARCH

	for _, tc := range []struct {
		phase      string
		installing bool
	}{
		{phase: "checking"},
		{phase: "downloading"},
		{phase: "verifying"},
		{phase: "installing", installing: true},
	} {
		c := NewCenterForTest(nil, "0.2.2", "github")
		c.RestoreReleaseState(ReleaseState{
			CenterLoaded:   true,
			Initialized:    true,
			Busy:           true,
			Installing:     tc.installing,
			Phase:          tc.phase,
			RequireRuntime: true,
			Rows:           []desktopupdate.NativeRelease{row},
			Route:          "github",
			CatalogRoute:   "github",
		})
		c.SetVendorReady(true)
		if got := c.ReleaseSnapshot().Phase; got != tc.phase {
			t.Fatalf("SetVendorReady overwrote active phase %q with %q", tc.phase, got)
		}
		_ = c.PrepareLauncherModel(nil, false)
		snap := c.ReleaseSnapshot()
		if snap.Phase != tc.phase {
			t.Fatalf("PrepareLauncherModel overwrote active phase %q with %q", tc.phase, snap.Phase)
		}
		if tc.phase == "downloading" {
			c.Pause(nil)
			if !c.ReleaseSnapshot().PauseRequested {
				t.Fatal("Pause rejected request after PrepareLauncherModel during downloading")
			}
		}
	}
}

type promptTestBridge struct {
	*stubBridge
	env      ShellEnvironment
	confirms []ConfirmRequest
}

func (b *promptTestBridge) Environment() ShellEnvironment { return b.env }
func (b *promptTestBridge) AskConfirm(req ConfirmRequest) { b.confirms = append(b.confirms, req) }

func TestRefreshFailureDuringStagedOrPausedPreservesPhaseAndSurfacesError(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	validRow := testNativeReleaseRow("0.3.0", "", "", false)
	validRow.Platform = runtime.GOOS
	validRow.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		validRow.Format = "dmg"
		validRow.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	runRefresh := func(t *testing.T, c *Center) error {
		t.Helper()
		done := make(chan error, 1)
		if !c.RefreshOwned(nil, context.Background(), func(err error) { done <- err }) {
			t.Fatal("RefreshOwned rejected refresh during transferActive")
		}
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for RefreshOwned")
			return nil
		}
	}

	stagedPath := filepath.Join(t.TempDir(), "setup.exe")
	cStaged := NewCenterForTest(nil, "0.2.2", "github")
	cStaged.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Staged:       desktopupdate.ApplyResult{Path: stagedPath},
		StagedTag:    "v0.3.0",
		Phase:        "ready",
		Status:       "Installer downloaded and verified",
	})
	cStaged.mu.Lock()
	cStaged.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return nil, &desktopupdate.CatalogHTTPError{StatusCode: 500}
	}
	cStaged.mu.Unlock()
	if err := runRefresh(t, cStaged); err == nil {
		t.Fatal("expected HTTP 500 error from catalog refresh")
	}
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	snap := cStaged.ReleaseSnapshot()
	catalogErrEN := snap.CatalogFault.SentenceText()
	if snap.Phase != "ready" || snap.Status != "Installer downloaded and verified" || snap.Err != "" || snap.CatalogFault == nil || catalogErrEN == "" {
		t.Fatalf("staged state after refresh failure = %+v", snap)
	}
	if about := cStaged.AboutSnapshot(nil); !strings.Contains(about.UpdateStatus, catalogErrEN) || about.UpdatePhase != "ready" {
		t.Fatalf("AboutSnapshot missed catalog error or lost ready phase: %+v", about)
	}
	if launch := cStaged.PrepareLauncherModel(nil, true); !strings.Contains(launch.Err, catalogErrEN) {
		t.Fatalf("PrepareLauncherModel missed catalog error: %+v", launch)
	}
	i18n.SetLocale(i18n.LocaleZH)
	catalogErrZH := snap.CatalogFault.SentenceText()
	if catalogErrZH == "" || catalogErrZH == catalogErrEN {
		t.Fatalf("CatalogFault did not re-translate on locale switch: en=%q zh=%q", catalogErrEN, catalogErrZH)
	}
	if launch := cStaged.PrepareLauncherModel(nil, true); !strings.Contains(launch.Err, catalogErrZH) {
		t.Fatalf("PrepareLauncherModel did not re-translate CatalogFault to ZH: %+v", launch)
	}
	i18n.SetLocale(i18n.LocaleEN)

	cStaged.mu.Lock()
	cStaged.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{validRow}, nil
	}
	cStaged.mu.Unlock()
	if err := runRefresh(t, cStaged); err != nil {
		t.Fatalf("expected second refresh to succeed: %v", err)
	}
	snap = cStaged.ReleaseSnapshot()
	if snap.Phase != "ready" || snap.Status != "Installer downloaded and verified" || snap.Err != "" || snap.CatalogFault != nil {
		t.Fatalf("staged state after refresh recovery = %+v", snap)
	}

	cPaused := NewCenterForTest(nil, "0.2.2", "github")
	cPaused.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Paused:       true,
		Active:       validRow,
		Phase:        "paused",
		Status:       "Download paused",
		Err:          "download failed",
	})
	cPaused.mu.Lock()
	cPaused.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return nil, &desktopupdate.CatalogHTTPError{StatusCode: 500}
	}
	cPaused.mu.Unlock()
	if err := runRefresh(t, cPaused); err == nil {
		t.Fatal("expected HTTP 500 error during paused refresh")
	}
	snap = cPaused.ReleaseSnapshot()
	pausedCatalogErr := snap.CatalogFault.SentenceText()
	if snap.Phase != "paused" || snap.Status != "Download paused" || snap.Err != "download failed" || snap.CatalogFault == nil || pausedCatalogErr == "" {
		t.Fatalf("paused state after refresh failure = %+v", snap)
	}
	if launch := cPaused.PrepareLauncherModel(nil, true); !strings.Contains(launch.Err, "download failed") || !strings.Contains(launch.Err, pausedCatalogErr) {
		t.Fatalf("PrepareLauncherModel dropped download or catalog error: %+v", launch)
	}

	cPaused.mu.Lock()
	cPaused.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{validRow}, nil
	}
	cPaused.mu.Unlock()
	if err := runRefresh(t, cPaused); err != nil {
		t.Fatalf("expected paused refresh recovery to succeed: %v", err)
	}
	snap = cPaused.ReleaseSnapshot()
	if snap.Phase != "paused" || snap.Status != "Download paused" || snap.Err != "download failed" || snap.CatalogFault != nil {
		t.Fatalf("paused state after refresh recovery lost download error: %+v", snap)
	}
}

func TestPausedShellOnlyTransferPreservesRequireRuntimeAcrossRepaintsAndRefresh(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	shellOnly := testNativeReleaseRow("0.3.0", "", "", false)
	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		Route:          "github",
		CatalogRoute:   "github",
		Paused:         true,
		Phase:          "paused",
		Active:         shellOnly,
		RequireRuntime: false,
	})
	c.SetVendorReady(false)
	if c.ReleaseSnapshot().RequireRuntime {
		t.Fatal("SetVendorReady(false) mutated paused transfer RequireRuntime")
	}
	_ = c.PrepareLauncherModel(nil, false)
	if c.ReleaseSnapshot().RequireRuntime {
		t.Fatal("PrepareLauncherModel mutated paused transfer RequireRuntime")
	}
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{shellOnly}, nil
	}
	c.mu.Unlock()
	done := make(chan error, 1)
	if !c.RefreshOwned(nil, context.Background(), func(err error) { done <- err }) {
		t.Fatal("RefreshOwned refused while paused")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RefreshOwned failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for paused RefreshOwned")
	}
	if snap := c.ReleaseSnapshot(); snap.RequireRuntime || snap.Phase != "paused" {
		t.Fatalf("RefreshOwned mutated paused transfer RequireRuntime/Phase: %+v", snap)
	}
}

func TestStartupPromptConfirmRecomputesPackageOnVendorReadyChange(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("native desktop catalog target is Windows or macOS")
	}
	t.Setenv(paths.EnvUserData, t.TempDir())
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	format := "nsis"
	ext := ".exe"
	if runtime.GOOS == "darwin" {
		format = "dmg"
		ext = ".dmg"
	}
	makeRow := func(runtimeIncluded bool) desktopupdate.NativeRelease {
		r := testNativeReleaseRow("0.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", runtimeIncluded)
		r.Platform = runtime.GOOS
		r.Arch = runtime.GOARCH
		r.Format = format
		r.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0" + ext
		if !runtimeIncluded {
			r.HostSourceCommit = ""
			r.HostReadinessGuard = ""
		}
		return r
	}
	shellOnly := makeRow(false)
	fullRuntime := makeRow(true)

	dir := t.TempDir()
	b := &promptTestBridge{
		stubBridge: &stubBridge{userData: dir},
		env: ShellEnvironment{
			BuildVersion:       "0.2.2",
			DownloadRoute:      "github",
			WorkbenchCanPrompt: true,
			AskOnUpdate:        true,
			HostID:             "h1",
			HostGeneration:     1,
		},
	}
	win := new(int)
	c := NewCenter(b)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{fullRuntime, shellOnly},
	})
	snap := c.ReleaseSnapshot()
	c.MaybeAskStartupUpdate(win, snap, true)
	if len(b.confirms) != 1 {
		t.Fatalf("confirms = %d, want 1", len(b.confirms))
	}

	c.SetVendorReady(false)
	b.confirms[0].Run()
	if got := c.ReleaseSnapshot().Selected; got != fullRuntime.PackageKey() {
		t.Fatalf("Selected after vendorReady=false confirmation = %q, want %q", got, fullRuntime.PackageKey())
	}
}

func TestCancelPausedTransferWhileCatalogRefreshInFlightCancelsTransferAndDiscardsPartial(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	row := testNativeReleaseRow("0.3.0", "", "", false)
	staging := nativeReleaseStagingDir(dir, row)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "partial.bin"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Paused:       true,
		Phase:        "paused",
		Active:       row,
		Staging:      staging,
	})

	started := make(chan struct{})
	done := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(ctx context.Context, _ string) ([]desktopupdate.NativeRelease, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c.mu.Unlock()

	if !c.RefreshOwned(nil, context.Background(), func(err error) { done <- err }) {
		t.Fatal("RefreshOwned rejected paused refresh")
	}
	<-started
	if !c.ReleaseSnapshot().Refreshing {
		t.Fatal("expected Refreshing=true while catalog lookup in flight")
	}

	c.Cancel(nil)
	snap := c.ReleaseSnapshot()
	if snap.Paused || snap.Active.Tag != "" || snap.Staging != "" || snap.Refreshing || snap.Phase == "paused" {
		t.Fatalf("Cancel during paused refresh left transfer active: %+v", snap)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("partial staging dir still exists after Cancel: %v", err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cancelled refresh goroutine")
	}
	after := c.ReleaseSnapshot()
	if after.Paused || after.Active.Tag != "" || after.Phase == "paused" {
		t.Fatalf("cancelled refresh completion mutated cancelled state: %+v", after)
	}
}

func TestRefreshAttentionDoesNotRollbackConcurrentSetVendorReady(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("native desktop catalog target is Windows or macOS")
	}
	t.Setenv(paths.EnvUserData, t.TempDir())
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	format := "nsis"
	ext := ".exe"
	if runtime.GOOS == "darwin" {
		format = "dmg"
		ext = ".dmg"
	}
	makeRow := func(runtimeIncluded bool) desktopupdate.NativeRelease {
		r := testNativeReleaseRow("0.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", runtimeIncluded)
		r.Platform = runtime.GOOS
		r.Arch = runtime.GOARCH
		r.Format = format
		r.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0" + ext
		if !runtimeIncluded {
			r.HostSourceCommit = ""
			r.HostReadinessGuard = ""
		}
		return r
	}
	shellOnly := makeRow(false)
	fullRuntime := makeRow(true)

	b := &promptTestBridge{
		stubBridge: &stubBridge{userData: t.TempDir()},
		env: ShellEnvironment{
			BuildVersion:       "0.2.2",
			DownloadRoute:      "github",
			WorkbenchCanPrompt: true,
			AskOnUpdate:        true,
			HostID:             "h1",
			HostGeneration:     1,
		},
	}
	win := new(int)
	c := NewCenter(b)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{fullRuntime, shellOnly},
	})
	c.SetVendorReady(true)
	c.SetVendorReady(false)
	c.RefreshAttention(win)

	c.mu.Lock()
	requireRuntime := c.catalogRequireRuntimeLocked()
	c.mu.Unlock()
	if !requireRuntime {
		t.Fatal("RefreshAttention rolled back concurrent SetVendorReady(false)")
	}
	if len(b.confirms) != 1 {
		t.Fatalf("confirms = %d, want 1", len(b.confirms))
	}
	if strings.Contains(b.confirms[0].Body, "desktop only") {
		t.Fatalf("startup prompt included shell-only option after SetVendorReady(false): %s", b.confirms[0].Body)
	}
	b.confirms[0].Run()
	if got := c.ReleaseSnapshot().Selected; got != fullRuntime.PackageKey() {
		t.Fatalf("Selected = %q, want %q", got, fullRuntime.PackageKey())
	}
}

func TestPersistenceFailureErrorPhasePreservedAcrossRefreshAndRepaint(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	row := testNativeReleaseRow("0.3.0", "", "", false)
	row.Platform = runtime.GOOS
	row.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		row.Format = "dmg"
		row.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Paused:       true,
		Active:       row,
		Phase:        "error",
		Status:       "persist status",
		Err:          "persist failed",
	})

	c.SetVendorReady(true)
	if snap := c.ReleaseSnapshot(); snap.Phase != "error" || snap.Err != "persist failed" {
		t.Fatalf("SetVendorReady overwrote error phase: %+v", snap)
	}
	_ = c.PrepareLauncherModel(nil, false)
	if snap := c.ReleaseSnapshot(); snap.Phase != "error" || snap.Err != "persist failed" {
		t.Fatalf("PrepareLauncherModel overwrote error phase: %+v", snap)
	}

	runRefresh := func(errOut error, rowsOut []desktopupdate.NativeRelease) {
		c.mu.Lock()
		c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
			return rowsOut, errOut
		}
		c.mu.Unlock()
		done := make(chan error, 1)
		if !c.RefreshOwned(nil, context.Background(), func(err error) { done <- err }) {
			t.Fatal("RefreshOwned refused while paused-error")
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for RefreshOwned")
		}
	}

	runRefresh(&desktopupdate.CatalogHTTPError{StatusCode: 500}, nil)
	if snap := c.ReleaseSnapshot(); snap.Phase != "error" || snap.Err != "persist failed" || snap.CatalogFault == nil {
		t.Fatalf("failed refresh overwrote error phase or err: %+v", snap)
	}

	runRefresh(nil, []desktopupdate.NativeRelease{row})
	if snap := c.ReleaseSnapshot(); snap.Phase != "error" || snap.Err != "persist failed" || snap.CatalogFault != nil {
		t.Fatalf("successful refresh overwrote error phase or err: %+v", snap)
	}
}

func TestPrepareLauncherModelDoesNotOverwriteSetVendorReady(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	shellOnly := testNativeReleaseRow("0.3.0", "", "", false)
	shellOnly.Platform = runtime.GOOS
	shellOnly.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		shellOnly.Format = "dmg"
		shellOnly.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{shellOnly},
	})
	c.SetVendorReady(false)

	snap := c.PrepareLauncherModel(nil, true)
	if snap.VendorReady {
		t.Fatalf("PrepareLauncherModel(true) overwrote SetVendorReady(false): %+v", snap)
	}
	if snap.UpdateAvailable {
		t.Fatalf("shell-only row marked UpdateAvailable after SetVendorReady(false): %+v", snap)
	}
	c.mu.Lock()
	requireRuntime := c.catalogRequireRuntimeLocked()
	c.mu.Unlock()
	if !requireRuntime {
		t.Fatal("catalogRequireRuntimeLocked turned false after stale PrepareLauncherModel repaint")
	}
}

func TestInFlightRefreshPreservesCheckingPhaseAndStagedSnapshot(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	row := testNativeReleaseRow("0.3.0", "", "", false)
	row.Platform = runtime.GOOS
	row.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		row.Format = "dmg"
		row.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	// Part A: idle refresh stays in Phase="checking" across SetVendorReady,
	// PrepareLauncherModel, and DismissRelease, then Cancel stops lookup.
	cIdle := NewCenterForTest(nil, "0.2.2", "github")
	cIdle.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		Route:          "github",
		CatalogRoute:   "github",
		RequireRuntime: false,
		Rows:           []desktopupdate.NativeRelease{row},
	})
	startedIdle := make(chan struct{})
	doneIdle := make(chan error, 1)
	cIdle.mu.Lock()
	cIdle.listReleases = func(ctx context.Context, _ string) ([]desktopupdate.NativeRelease, error) {
		close(startedIdle)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	cIdle.mu.Unlock()

	if !cIdle.RefreshOwned(nil, context.Background(), func(err error) { doneIdle <- err }) {
		t.Fatal("RefreshOwned rejected idle refresh")
	}
	<-startedIdle

	cIdle.SetVendorReady(true)
	if got := cIdle.ReleaseSnapshot().Phase; got != "checking" {
		t.Fatalf("SetVendorReady during refresh overwrote checking phase: %q", got)
	}
	launchIdle := cIdle.PrepareLauncherModel(nil, true)
	if launchIdle.Phase != "checking" || launchIdle.Busy || !launchIdle.Refreshing {
		t.Fatalf("PrepareLauncherModel during refresh = %+v", launchIdle)
	}
	cIdle.DismissRelease(nil)
	if got := cIdle.ReleaseSnapshot().Phase; got != "checking" {
		t.Fatalf("DismissRelease during refresh overwrote checking phase: %q", got)
	}

	cIdle.CancelRefresh(nil, launchIdle.RefreshSequence)
	if snap := cIdle.ReleaseSnapshot(); snap.Refreshing || snap.Phase == "checking" {
		t.Fatalf("CancelRefresh did not end in-flight refresh: %+v", snap)
	}
	if launchAfterCancel := cIdle.PrepareLauncherModel(nil, true); !launchAfterCancel.CatalogRetry {
		t.Fatalf("cancelled lookup did not preserve CatalogRetry for UI Retry button: %+v", launchAfterCancel)
	}
	select {
	case <-doneIdle:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cancelled idle refresh")
	}

	// Part B: staged installer stays installable (Busy=false, Refreshing=true)
	// while a catalog refresh runs in the background, and stale RefreshSequence
	// cancellation cannot clear the staged installer or active download.
	stagedPath := filepath.Join(t.TempDir(), "setup.exe")
	cStaged := NewCenterForTest(nil, "0.2.2", "github")
	cStaged.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Staged:       desktopupdate.ApplyResult{Path: stagedPath},
		StagedTag:    "v0.3.0",
		Phase:        "ready",
	})
	startedStaged := make(chan struct{})
	releaseStaged := make(chan struct{})
	doneStaged := make(chan error, 1)
	cStaged.mu.Lock()
	cStaged.listReleases = func(ctx context.Context, _ string) ([]desktopupdate.NativeRelease, error) {
		close(startedStaged)
		<-releaseStaged
		return []desktopupdate.NativeRelease{row}, nil
	}
	cStaged.mu.Unlock()

	if !cStaged.RefreshOwned(nil, context.Background(), func(err error) { doneStaged <- err }) {
		t.Fatal("RefreshOwned rejected staged refresh")
	}
	<-startedStaged
	launchStaged := cStaged.PrepareLauncherModel(nil, true)
	if launchStaged.Busy || !launchStaged.Refreshing || launchStaged.RefreshSequence == 0 || launchStaged.StagedTag != "v0.3.0" || launchStaged.Phase != "ready" {
		t.Fatalf("staged LauncherSnapshot during refresh = %+v", launchStaged)
	}
	close(releaseStaged)
	select {
	case err := <-doneStaged:
		if err != nil {
			t.Fatalf("staged refresh failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for staged refresh")
	}
	// Stale token captured before refresh finished must be a complete no-op.
	cStaged.CancelRefresh(nil, launchStaged.RefreshSequence)
	if snap := cStaged.ReleaseSnapshot(); snap.Staged.Path != stagedPath || snap.StagedTag != "v0.3.0" || snap.Phase != "ready" {
		t.Fatalf("stale CancelRefresh cleared staged installer: %+v", snap)
	}
	// Even if auto-download began before click delivered stale token, it is untouched.
	cancelledActive := false
	cStaged.mu.Lock()
	cStaged.releases.Busy = true
	cStaged.releases.Phase = "downloading"
	cStaged.releases.Cancel = func() { cancelledActive = true }
	cStaged.mu.Unlock()
	cStaged.CancelRefresh(nil, launchStaged.RefreshSequence)
	if cancelledActive || !cStaged.ReleaseSnapshot().Busy || cStaged.ReleaseSnapshot().Phase != "downloading" {
		t.Fatalf("stale CancelRefresh aborted active download: cancelledActive=%v snap=%+v", cancelledActive, cStaged.ReleaseSnapshot())
	}
}

func TestSetVendorReadyObservationRejectsOutOfOrderGenerations(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	shellOnly := testNativeReleaseRow("0.3.0", "", "", false)
	shellOnly.Platform = runtime.GOOS
	shellOnly.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		shellOnly.Format = "dmg"
		shellOnly.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{shellOnly},
	})

	// Initial repaint fallback must not consume generation authority before real probe publishes.
	initial := c.PrepareLauncherModel(nil, true)
	if !initial.VendorReady {
		t.Fatalf("initial fallback repaint VendorReady = false, want true")
	}
	c.SetVendorReadyObservation(false, 1)
	c.mu.Lock()
	requireAfterGen1 := c.catalogRequireRuntimeLocked()
	c.mu.Unlock()
	if !requireAfterGen1 {
		t.Fatal("gen 1 observation did not override unseeded repaint fallback")
	}

	c.SetVendorReadyObservation(true, 2)
	c.SetVendorReadyObservation(false, 1)
	if snap := c.PrepareLauncherModel(nil, false); !snap.VendorReady {
		t.Fatalf("stale gen 1 observation overwrote gen 2: %+v", snap)
	}

	c.SetVendorReadyObservation(false, 3)
	if snap := c.PrepareLauncherModel(nil, true); snap.VendorReady {
		t.Fatalf("gen 3 observation was not applied: %+v", snap)
	}

	preDirectSeq := c.NextVendorReadySeq()
	c.SetVendorReady(false)
	if c.SetVendorReadyObservation(true, preDirectSeq) {
		t.Fatal("stale observation reported changed=true")
	}
	if snap := c.PrepareLauncherModel(nil, true); snap.VendorReady {
		t.Fatalf("older pre-SetVendorReady seq %d overwrote direct SetVendorReady(false): %+v", preDirectSeq, snap)
	}
	freshSeq := c.NextVendorReadySeq()
	if !c.SetVendorReadyObservation(true, freshSeq) {
		t.Fatal("expected fresher observation flipping false -> true to report changed=true")
	}
	if c.SetVendorReadyObservation(true, c.NextVendorReadySeq()) {
		t.Fatal("expected unchanged observation true -> true to report changed=false")
	}
}

func setPortableReleaseValidator(c *Center) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return
	}
	c.mu.Lock()
	c.validateRelease = func(r desktopupdate.NativeRelease, requireRuntime bool) error {
		return r.Validate("windows", "amd64", requireRuntime)
	}
	c.mu.Unlock()
}

func TestStartupPromptBlockedWhenCatalogFaultPresent(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	row := testNativeReleaseRow("0.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", true)
	if runtime.GOOS == "darwin" {
		row.Platform = "darwin"
		row.Arch = runtime.GOARCH
		row.Format = "dmg"
		row.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	b := &promptTestBridge{
		stubBridge: &stubBridge{userData: t.TempDir()},
		env: ShellEnvironment{
			BuildVersion:       "0.2.2",
			DownloadRoute:      "github",
			WorkbenchCanPrompt: true,
			AskOnUpdate:        true,
			HostID:             "h1",
			HostGeneration:     1,
		},
	}
	win := new(int)
	c := NewCenter(b)
	setPortableReleaseValidator(c)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		AutoDownload: true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{row},
	})
	done := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return nil, &desktopupdate.CatalogHTTPError{StatusCode: 500}
	}
	c.mu.Unlock()
	if !c.RefreshOwned(win, context.Background(), func(err error) { done <- err }) {
		t.Fatal("RefreshOwned rejected catalog failure fixture")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected HTTP 500 error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for failing refresh")
	}
	if snap := c.ReleaseSnapshot(); !snap.CatalogLookupFailed || snap.CatalogFault == nil {
		t.Fatalf("failed refresh did not record CatalogLookupFailed/CatalogFault: %+v", snap)
	}
	if launch := c.PrepareLauncherModel(nil, true); !launch.CatalogLookupFailed {
		t.Fatalf("PrepareLauncherModel missed CatalogLookupFailed: %+v", launch)
	}
	c.MaybeAutoDownload(nil)
	if c.ReleaseSnapshot().Busy {
		t.Fatal("MaybeAutoDownload started despite CatalogLookupFailed")
	}
	c.RefreshAttention(win)
	if len(b.confirms) != 0 {
		t.Fatalf("startup prompt fired despite CatalogFault != nil: %+v", b.confirms)
	}

	// Dismissing the banner must not clear lookup-failure attention gating.
	c.DismissRelease(win)
	if !c.ReleaseSnapshot().CatalogLookupFailed || !c.PrepareLauncherModel(nil, true).CatalogLookupFailed {
		t.Fatal("DismissRelease cleared CatalogLookupFailed")
	}
	c.RefreshAttention(win)
	if len(b.confirms) != 0 {
		t.Fatalf("startup prompt fired after DismissRelease on failed catalog: %+v", b.confirms)
	}

	// Cancelling a retry must not clear the prior lookup failure either.
	startedRetry := make(chan struct{})
	doneRetry := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(ctx context.Context, _ string) ([]desktopupdate.NativeRelease, error) {
		close(startedRetry)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c.mu.Unlock()
	ok, retrySeq := c.refreshOwnedWithSequence(win, context.Background(), func(err error) { doneRetry <- err }, false)
	if !ok {
		t.Fatal("retry RefreshOwned rejected")
	}
	<-startedRetry
	c.CancelRefresh(win, retrySeq)
	<-doneRetry
	if !c.ReleaseSnapshot().CatalogLookupFailed || !c.PrepareLauncherModel(nil, true).CatalogLookupFailed {
		t.Fatal("CancelRefresh cleared prior CatalogLookupFailed")
	}
	c.RefreshAttention(win)
	if len(b.confirms) != 0 {
		t.Fatalf("startup prompt fired after cancelling retry of failed catalog: %+v", b.confirms)
	}

	// Once a subsequent lookup succeeds, lookup health and prompt eligibility recover.
	// Disable AutoDownload so recovery RefreshOwned does not kick off a background Download
	// racing with TempDir cleanup.
	c.mu.Lock()
	c.releases.AutoDownload = false
	c.mu.Unlock()
	doneOK := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{row}, nil
	}
	c.mu.Unlock()
	if !c.RefreshOwned(win, context.Background(), func(err error) { doneOK <- err }) {
		t.Fatal("recovery RefreshOwned rejected")
	}
	if err := <-doneOK; err != nil {
		t.Fatalf("recovery RefreshOwned failed: %v", err)
	}
	if snap := c.ReleaseSnapshot(); snap.CatalogLookupFailed || snap.CatalogFault != nil {
		t.Fatalf("recovery RefreshOwned kept lookup failure: %+v", snap)
	}
	if c.PrepareLauncherModel(nil, true).CatalogLookupFailed {
		t.Fatal("PrepareLauncherModel kept CatalogLookupFailed after recovery")
	}
	c.RefreshAttention(win)
	if len(b.confirms) != 1 {
		t.Fatalf("startup prompt confirms after lookup recovery = %d, want 1", len(b.confirms))
	}
}

func TestAutoDownloadGuardRejectsConcurrentRouteChange(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	row := testNativeReleaseRow("0.3.0", "", "", false)
	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:        true,
		Initialized:         true,
		AutoDownload:        true,
		Route:               "github",
		CatalogRoute:        "github",
		AttentionGeneration: 4,
		Rows:                []desktopupdate.NativeRelease{row},
	})
	c.SetDownloadRoute("cnb")
	c.download(nil, "", false, nil, &autoDownloadGuard{attentionGen: 4, routeGen: 0, route: "github", requireRuntime: false})
	if snap := c.ReleaseSnapshot(); snap.Busy {
		t.Fatalf("auto-download started on stale route after SetDownloadRoute: %+v", snap)
	}
}

func TestSetDownloadRouteTriggersRefreshAndDropsOldRouteCompletion(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	oldRow := testNativeReleaseRow("0.3.0", "", "", false)
	lateOldRow := testNativeReleaseRow("0.3.9", "", "", false)
	newRow := testNativeReleaseRow("0.4.0", "", "", false)

	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{oldRow},
	})

	startedOld := make(chan struct{})
	releaseOld := make(chan struct{})
	doneOld := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(_ context.Context, route string) ([]desktopupdate.NativeRelease, error) {
		if route == "github" {
			close(startedOld)
			<-releaseOld
			return []desktopupdate.NativeRelease{lateOldRow}, nil
		}
		return []desktopupdate.NativeRelease{newRow}, nil
	}
	c.mu.Unlock()

	if !c.RefreshOwned(nil, context.Background(), func(err error) { doneOld <- err }) {
		t.Fatal("RefreshOwned rejected initial github lookup")
	}
	<-startedOld

	// Switching route cancels the in-flight github refresh without marking Route/CatalogRoute as cnb.
	c.SetDownloadRoute("cnb")
	snapAfterSwitch := c.ReleaseSnapshot()
	if snapAfterSwitch.Refreshing || snapAfterSwitch.CatalogRoute != "github" || snapAfterSwitch.Route != "github" || snapAfterSwitch.RouteGeneration == 0 {
		t.Fatalf("SetDownloadRoute mutated unexpected state: %+v", snapAfterSwitch)
	}

	// Next PrepareLauncherModel must detect old Route != cnb and settle cnb FIRST while github is still blocked.
	launch := c.PrepareLauncherModel(nil, true)
	if !launch.NeedsRefresh || !launch.Refreshing {
		t.Fatalf("PrepareLauncherModel did not refresh after SetDownloadRoute: %+v", launch)
	}
	settledCNB := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := c.ReleaseSnapshot()
		if !snap.Refreshing && snap.CatalogRoute == "cnb" && snap.Route == "cnb" && len(snap.Rows) == 1 && snap.Rows[0].Version == "0.4.0" {
			settledCNB = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !settledCNB {
		t.Fatalf("timed out waiting for cnb refresh after route switch: %+v", c.ReleaseSnapshot())
	}

	// Now release the late github response with distinct version "0.3.9" and confirm RouteGeneration drops it.
	close(releaseOld)
	<-doneOld
	if got := c.ReleaseSnapshot(); got.Route != "cnb" || got.CatalogRoute != "cnb" || len(got.Rows) != 1 || got.Rows[0].Version != "0.4.0" {
		t.Fatalf("late old-route lookup overwrote settled cnb catalog: %+v", got)
	}
}

func TestCancelRefreshAfterRouteSwitchDoesNotRestartOnRepaint(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	oldRow := testNativeReleaseRow("0.3.0", "", "", false)
	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{oldRow},
	})
	c.SetDownloadRoute("cnb")

	var calls atomic.Int32
	startedCNB := make(chan struct{})
	exitedCNB := make(chan struct{})
	c.mu.Lock()
	c.listReleases = func(ctx context.Context, route string) ([]desktopupdate.NativeRelease, error) {
		if route == "cnb" && calls.Add(1) == 1 {
			close(startedCNB)
			<-ctx.Done()
			close(exitedCNB)
			return nil, ctx.Err()
		}
		return nil, context.Canceled
	}
	c.mu.Unlock()

	launch1 := c.PrepareLauncherModel(nil, true)
	if !launch1.NeedsRefresh || !launch1.Refreshing || launch1.RefreshSequence == 0 {
		t.Fatalf("PrepareLauncherModel after route switch = %+v, want active refresh", launch1)
	}
	<-startedCNB
	c.CancelRefresh(nil, launch1.RefreshSequence)
	<-exitedCNB
	if got := calls.Load(); got != 1 {
		t.Fatalf("unexpected lookup count after CancelRefresh: %d", got)
	}

	launch2 := c.PrepareLauncherModel(nil, true)
	if launch2.NeedsRefresh || launch2.Refreshing || !launch2.CatalogRetry {
		t.Fatalf("cancelled route-switch lookup restarted on repaint or lost CatalogRetry: %+v", launch2)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("PrepareLauncherModel restarted cancelled cnb lookup: calls=%d", got)
	}

	c.DismissRelease(nil)
	launch3 := c.PrepareLauncherModel(nil, true)
	if launch3.NeedsRefresh || launch3.Refreshing || launch3.CatalogRetry {
		t.Fatalf("dismissed cancelled route-switch lookup restarted on repaint: %+v", launch3)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("PrepareLauncherModel after DismissRelease restarted lookup: calls=%d", got)
	}

	// Switching route away from an interrupted initial lookup and back must still refresh the restored route.
	cBack := NewCenterForTest(nil, "0.2.2", "github")
	cBack.RestoreReleaseState(ReleaseState{CenterLoaded: true})
	startedInitial := make(chan struct{})
	exitedInitial := make(chan struct{})
	var backCalls atomic.Int32
	cBack.mu.Lock()
	cBack.listReleases = func(ctx context.Context, route string) ([]desktopupdate.NativeRelease, error) {
		n := backCalls.Add(1)
		if n == 1 && route == "github" {
			close(startedInitial)
			<-ctx.Done()
			close(exitedInitial)
			return nil, ctx.Err()
		}
		return []desktopupdate.NativeRelease{oldRow}, nil
	}
	cBack.mu.Unlock()

	if !cBack.RefreshOwned(nil, context.Background(), nil) {
		t.Fatal("initial RefreshOwned rejected")
	}
	<-startedInitial
	cBack.SetDownloadRoute("cnb")
	<-exitedInitial
	cBack.SetDownloadRoute("github")
	launchBack := cBack.PrepareLauncherModel(nil, true)
	if !launchBack.NeedsRefresh || !launchBack.Refreshing {
		t.Fatalf("switching away from interrupted lookup and back suppressed refresh: %+v", launchBack)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if snap := cBack.ReleaseSnapshot(); !snap.Refreshing && snap.CatalogRoute == "github" && len(snap.Rows) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if snap := cBack.ReleaseSnapshot(); snap.Refreshing || snap.CatalogRoute != "github" || len(snap.Rows) != 1 {
		t.Fatalf("timed out waiting for restored github refresh: %+v", snap)
	}

	// Same scenario with an already-loaded github catalog: switching away during an
	// in-flight github refresh and back before CNB starts must still trigger a replacement lookup,
	// while a no-op SetDownloadRoute("github") must not re-trigger refresh.
	cLoaded := NewCenterForTest(nil, "0.2.2", "github")
	cLoaded.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{oldRow},
	})
	startedLoaded := make(chan struct{})
	exitedLoaded := make(chan struct{})
	var loadedCalls atomic.Int32
	cLoaded.mu.Lock()
	cLoaded.listReleases = func(ctx context.Context, route string) ([]desktopupdate.NativeRelease, error) {
		n := loadedCalls.Add(1)
		if n == 1 && route == "github" {
			close(startedLoaded)
			<-ctx.Done()
			close(exitedLoaded)
			return nil, ctx.Err()
		}
		return []desktopupdate.NativeRelease{testNativeReleaseRow("0.4.0", "", "", false)}, nil
	}
	cLoaded.mu.Unlock()

	if !cLoaded.RefreshOwned(nil, context.Background(), nil) {
		t.Fatal("loaded RefreshOwned rejected")
	}
	<-startedLoaded
	cLoaded.SetDownloadRoute("cnb")
	<-exitedLoaded
	cLoaded.SetDownloadRoute("github")

	// While RouteRefreshPending is still true after switching github -> cnb -> github,
	// automatic download must not start on the stale cached catalog before replacement refresh runs.
	cLoaded.mu.Lock()
	cLoaded.releases.AutoDownload = true
	cLoaded.mu.Unlock()
	cLoaded.MaybeAutoDownload(nil)
	if snap := cLoaded.ReleaseSnapshot(); snap.Busy || !snap.RouteRefreshPending {
		t.Fatalf("MaybeAutoDownload fired while RouteRefreshPending=true: %+v", snap)
	}
	cLoaded.mu.Lock()
	cLoaded.releases.AutoDownload = false
	cLoaded.mu.Unlock()

	launchLoaded := cLoaded.PrepareLauncherModel(nil, true)
	if !launchLoaded.NeedsRefresh || !launchLoaded.Refreshing {
		t.Fatalf("switching away from loaded github refresh and back suppressed replacement refresh: %+v", launchLoaded)
	}
	deadline = time.Now().Add(5 * time.Second)
	settledLoaded := false
	for time.Now().Before(deadline) {
		if snap := cLoaded.ReleaseSnapshot(); !snap.Refreshing && snap.CatalogRoute == "github" && len(snap.Rows) == 1 && snap.Rows[0].Version == "0.4.0" {
			settledLoaded = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !settledLoaded {
		t.Fatalf("timed out waiting for replacement github refresh on loaded catalog: %+v", cLoaded.ReleaseSnapshot())
	}

	prevRouteGen := cLoaded.ReleaseSnapshot().RouteGeneration
	cLoaded.SetDownloadRoute("github")
	if got := cLoaded.ReleaseSnapshot(); got.RouteGeneration != prevRouteGen || got.RouteRefreshPending {
		t.Fatalf("no-op SetDownloadRoute(\"github\") mutated RouteGeneration or RouteRefreshPending: %+v", got)
	}
	if noopLaunch := cLoaded.PrepareLauncherModel(nil, true); noopLaunch.NeedsRefresh || loadedCalls.Load() != 2 {
		t.Fatalf("no-op SetDownloadRoute triggered spurious refresh: launch=%+v calls=%d", noopLaunch, loadedCalls.Load())
	}
	if lazyStarted, _ := cLoaded.refreshOwnedWithSequence(nil, context.Background(), nil, true); lazyStarted || loadedCalls.Load() != 2 {
		t.Fatalf("lazy refresh admission started when already settled: started=%v calls=%d", lazyStarted, loadedCalls.Load())
	}

	// Startup attention must also stay suppressed while RouteRefreshPending is true after github -> cnb -> github,
	// then fire cleanly once replacement refresh settles.
	bPending := &promptTestBridge{
		stubBridge: &stubBridge{userData: t.TempDir()},
		env: ShellEnvironment{
			BuildVersion:       "0.2.2",
			DownloadRoute:      "github",
			WorkbenchCanPrompt: true,
			AskOnUpdate:        true,
			HostID:             "h1",
			HostGeneration:     1,
		},
	}
	winPending := new(int)
	cPending := NewCenter(bPending)
	setPortableReleaseValidator(cPending)
	attnRow := testNativeReleaseRow("0.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", true)
	if runtime.GOOS == "darwin" {
		attnRow.Platform = "darwin"
		attnRow.Arch = runtime.GOARCH
		attnRow.Format = "dmg"
		attnRow.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}
	cPending.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{attnRow},
	})
	cPending.SetDownloadRoute("cnb")
	cPending.SetDownloadRoute("github")
	cPending.RefreshAttention(winPending)
	if len(bPending.confirms) != 0 {
		t.Fatalf("startup prompt fired while RouteRefreshPending=true: %+v", bPending.confirms)
	}
	doneAttn := make(chan error, 1)
	cPending.mu.Lock()
	cPending.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{attnRow}, nil
	}
	cPending.mu.Unlock()
	if !cPending.RefreshOwned(winPending, context.Background(), func(err error) { doneAttn <- err }) {
		t.Fatal("attention replacement RefreshOwned rejected")
	}
	if err := <-doneAttn; err != nil {
		t.Fatalf("attention replacement RefreshOwned failed: %v", err)
	}
	cPending.RefreshAttention(winPending)
	if len(bPending.confirms) != 1 {
		t.Fatalf("startup prompt after replacement refresh settled = %d, want 1", len(bPending.confirms))
	}
}

func TestSetDownloadRoutePreservesUnansweredStartupPrompt(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	row := testNativeReleaseRow("0.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", true)
	if runtime.GOOS == "darwin" {
		row.Platform = "darwin"
		row.Arch = runtime.GOARCH
		row.Format = "dmg"
		row.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	b := &promptTestBridge{
		stubBridge: &stubBridge{userData: t.TempDir()},
		env: ShellEnvironment{
			BuildVersion:       "0.2.2",
			DownloadRoute:      "github",
			WorkbenchCanPrompt: true,
			AskOnUpdate:        true,
			HostID:             "h1",
			HostGeneration:     1,
		},
	}
	win := new(int)
	c := NewCenter(b)
	setPortableReleaseValidator(c)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{row},
	})

	c.RefreshAttention(win)
	if len(b.confirms) != 1 {
		t.Fatalf("initial startup prompt confirms = %d, want 1", len(b.confirms))
	}

	// User switches route before answering the first dialog; old callbacks must become no-ops
	// and must not mark (github, 0.3.0) as already seen.
	c.SetDownloadRoute("cnb")
	b.confirms[0].Run()
	b.confirms[0].Cancel()
	if c.Hold() || c.ModalSnapshot().Open {
		t.Fatalf("stale confirm callback mutated state after SetDownloadRoute: hold=%v modal=%+v", c.Hold(), c.ModalSnapshot())
	}

	// Switch back to github (including after a cnb lookup round-trip) and re-evaluate attention.
	cnbRow := row
	cnbRow.Version = "0.2.5"
	cnbRow.Tag = "v0.2.5"
	doneCNB := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{cnbRow}, nil
	}
	c.mu.Unlock()
	if !c.RefreshOwned(win, context.Background(), func(err error) { doneCNB <- err }) {
		t.Fatal("cnb RefreshOwned rejected")
	}
	if err := <-doneCNB; err != nil {
		t.Fatalf("cnb RefreshOwned failed: %v", err)
	}

	c.SetDownloadRoute("github")
	doneGitHub := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{row}, nil
	}
	c.mu.Unlock()
	if !c.RefreshOwned(win, context.Background(), func(err error) { doneGitHub <- err }) {
		t.Fatal("github recovery RefreshOwned rejected")
	}
	if err := <-doneGitHub; err != nil {
		t.Fatalf("github recovery RefreshOwned failed: %v", err)
	}
	if len(b.confirms) != 2 {
		t.Fatalf("startup prompt after switching back to github = %d, want 2 (unanswered prompt must not be consumed)", len(b.confirms))
	}
}

func TestManualDownloadRevalidatesLiveVendorReadiness(t *testing.T) {
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	// 1. Portable check (all OSes): stale manual callback with requireRuntime=false
	// becomes requireRuntime=true when Center's live vendorReady flipped false.
	dirSync := t.TempDir()
	t.Setenv(paths.EnvUserData, dirSync)
	t.Setenv(paths.EnvVendor, filepath.Join(dirSync, "override-vendor"))
	shellOnly := testNativeReleaseRow("0.3.0", "", "", false)
	shellOnly.Platform = runtime.GOOS
	shellOnly.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		shellOnly.Format = "dmg"
		shellOnly.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	c := NewCenterForTest(nil, "0.2.2", "github")
	c.SetVendorReady(true)
	c.SetVendorReady(false)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{shellOnly},
	})
	c.Download(nil, shellOnly.PackageKey(), false)
	snap := c.ReleaseSnapshot()
	wantVendorErr := i18n.T(i18n.KeyCmdWhaleisleVendorOverridesTheRuntimePath)
	if snap.Busy || snap.Phase != "error" || snap.Err != wantVendorErr {
		t.Fatalf("stale manual click bypassed live vendorReady=false: %+v", snap)
	}

	// 2. Selection check on Windows/macOS with EnvVendor cleared: live vendorReady=false
	// rejects stale shell-only package at selection without network I/O.
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		dirSel := t.TempDir()
		t.Setenv(paths.EnvUserData, dirSel)
		t.Setenv(paths.EnvVendor, "")
		t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
		t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")
		prevTransport := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = prevTransport })

		payload := []byte("inert native installer fixture; never executed")
		digest := sha256.Sum256(payload)
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()
		http.DefaultTransport = srv.Client().Transport

		shellNet := shellOnly
		shellNet.URL = srv.URL + "/fixture.exe"
		if runtime.GOOS == "darwin" {
			shellNet.URL = srv.URL + "/fixture.dmg"
		}
		shellNet.Size = int64(len(payload))
		shellNet.SHA256 = hex.EncodeToString(digest[:])

		cSel := NewCenterForTest(nil, "0.2.2", "github")
		cSel.SetVendorReady(true)
		cSel.SetVendorReady(false)
		cSel.RestoreReleaseState(ReleaseState{
			CenterLoaded: true,
			Initialized:  true,
			Route:        "github",
			CatalogRoute: "github",
			Rows:         []desktopupdate.NativeRelease{shellNet},
		})
		cSel.Download(nil, shellNet.PackageKey(), false)

		settled := false
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s := cSel.ReleaseSnapshot()
			entries, _ := os.ReadDir(filepath.Join(dirSel, JournalDirectory))
			if !s.Busy && s.Phase == "error" && len(entries) > 0 {
				if hits.Load() != 0 || s.Err != errcopy.SentenceFor("UPDATE_RUNTIME_REQUIRED", "") {
					t.Fatalf("unexpected selection result hits=%d snap=%+v", hits.Load(), s)
				}
				settled = true
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !settled {
			t.Fatalf("timed out waiting for stale shell-only rejection: %+v", cSel.ReleaseSnapshot())
		}
	}

	// 3. Pinned paused resume preserves its stored RequireRuntime=false even after vendorReady flips false.
	dirPinned := t.TempDir()
	t.Setenv(paths.EnvUserData, dirPinned)
	t.Setenv(paths.EnvVendor, filepath.Join(dirPinned, "override-vendor"))
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")
	prevTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prevTransport })

	payload := []byte("inert pinned installer fixture; never executed")
	digest := sha256.Sum256(payload)
	var pinnedHits atomic.Int32
	srvPinned := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pinnedHits.Add(1)
		_, _ = w.Write(payload)
	}))
	defer srvPinned.Close()
	http.DefaultTransport = srvPinned.Client().Transport

	pinnedPkg := testNativeReleaseRow("0.3.0", "", "", false)
	pinnedPkg.Platform = runtime.GOOS
	pinnedPkg.Arch = runtime.GOARCH
	pinnedPkg.URL = srvPinned.URL + "/pinned.exe"
	if runtime.GOOS == "darwin" {
		pinnedPkg.Format = "dmg"
		pinnedPkg.URL = srvPinned.URL + "/pinned.dmg"
	} else if runtime.GOOS != "windows" {
		pinnedPkg.Platform = "windows"
		pinnedPkg.Arch = "amd64"
	}
	pinnedPkg.Size = int64(len(payload))
	pinnedPkg.SHA256 = hex.EncodeToString(digest[:])

	cPinned := NewCenterForTest(nil, "0.2.2", "github")
	cPinned.SetVendorReady(true)
	cPinned.SetVendorReady(false)
	cPinned.RestoreReleaseState(ReleaseState{
		CenterLoaded:   true,
		Initialized:    true,
		Paused:         true,
		Phase:          "paused",
		Route:          "github",
		CatalogRoute:   "github",
		RequireRuntime: false,
		Active:         pinnedPkg,
		Rows:           []desktopupdate.NativeRelease{pinnedPkg},
	})
	cPinned.Download(nil, pinnedPkg.PackageKey(), true)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s := cPinned.ReleaseSnapshot()
		entries, _ := os.ReadDir(filepath.Join(dirPinned, JournalDirectory))
		if !s.Busy && len(entries) > 0 {
			if s.Err == wantVendorErr {
				t.Fatalf("pinned resume overrode stored RequireRuntime=false with live vendorReady=false: %+v", s)
			}
			if (runtime.GOOS == "windows" || runtime.GOOS == "darwin") && (s.Phase != "ready" || pinnedHits.Load() != 1) {
				t.Fatalf("pinned resume did not complete download: hits=%d snap=%+v", pinnedHits.Load(), s)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pinned resume completion: %+v", cPinned.ReleaseSnapshot())
}

func TestDownloadFallbackFetchClearsCatalogLookupFailedDespiteSelectionError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	staleRow := testNativeReleaseRow("0.3.0", "", "", false)
	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:        true,
		Initialized:         true,
		CatalogLookupFailed: true,
		CatalogFault:        state.FaultOf(&desktopupdate.CatalogHTTPError{StatusCode: 500}),
		CatalogRetry:        true,
		Route:               "github",
		CatalogRoute:        "cnb",
		Rows:                []desktopupdate.NativeRelease{staleRow},
	})
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{}, nil
	}
	c.mu.Unlock()
	c.Download(nil, "", false)

	passedEmpty := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := c.ReleaseSnapshot()
		entries, _ := os.ReadDir(filepath.Join(dir, JournalDirectory))
		if !snap.Busy && snap.Phase == "error" && len(entries) > 0 {
			if snap.CatalogLookupFailed || snap.CatalogFault != nil || snap.CatalogRetry || len(snap.Rows) != 0 || snap.CatalogRoute != "github" {
				t.Fatalf("successful empty fallback fetch left stale catalog state on selection failure: %+v", snap)
			}
			passedEmpty = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !passedEmpty {
		t.Fatalf("timed out waiting for Download empty fallback fetch state: %+v", c.ReleaseSnapshot())
	}

	// Failing fallback fetch must preserve typed CatalogFault, CatalogLookupFailed, and CatalogRetry.
	dirFail := t.TempDir()
	t.Setenv(paths.EnvUserData, dirFail)
	cFail := NewCenterForTest(nil, "0.2.2", "github")
	cFail.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
	})
	cFail.mu.Lock()
	cFail.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return nil, &desktopupdate.CatalogHTTPError{StatusCode: 500}
	}
	cFail.mu.Unlock()
	cFail.Download(nil, "", false)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := cFail.ReleaseSnapshot()
		entries, _ := os.ReadDir(filepath.Join(dirFail, JournalDirectory))
		if !snap.Busy && snap.Phase == "error" && len(entries) > 0 {
			if !snap.CatalogLookupFailed || snap.CatalogFault == nil || !snap.CatalogRetry {
				t.Fatalf("failing fallback fetch lost lookup health or retry state: %+v", snap)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for failing fallback Download: %+v", cFail.ReleaseSnapshot())
}

func TestAutoDownloadPolicyRespectsCatalogLookupHealth(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	t.Setenv(paths.EnvVendor, filepath.Join(dir, "override-vendor"))

	row := testNativeReleaseRow("1.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", true)
	if runtime.GOOS == "darwin" {
		row.Platform = "darwin"
		row.Arch = runtime.GOARCH
		row.Format = "dmg"
		row.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.3.0/WhaleIsle-MyGo-1.3.0.dmg"
	}

	c := NewCenterForTest(nil, "1.2.2", "github")
	setPortableReleaseValidator(c)
	c.SetVendorReady(false)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		AutoDownload: true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{row},
	})

	doneFail := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return nil, &desktopupdate.CatalogHTTPError{StatusCode: 500}
	}
	c.mu.Unlock()
	if !c.RefreshOwned(nil, context.Background(), func(err error) { doneFail <- err }) {
		t.Fatal("initial failing RefreshOwned rejected")
	}
	<-doneFail
	beforeGen := c.ReleaseSnapshot().AttentionGeneration
	c.MaybeAutoDownload(nil)
	if snap := c.ReleaseSnapshot(); !snap.CatalogLookupFailed || snap.Busy || snap.AttentionGeneration != beforeGen || snap.Err != "" {
		t.Fatalf("MaybeAutoDownload fired while CatalogLookupFailed: %+v", snap)
	}

	// Recovery lookup succeeds -> RefreshOwned calls MaybeAutoDownload automatically.
	// With EnvVendor set and requireRuntime=true, download rejects synchronously right after passing autoGuard.
	doneRecover := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{row}, nil
	}
	c.mu.Unlock()
	if !c.RefreshOwned(nil, context.Background(), func(err error) { doneRecover <- err }) {
		t.Fatal("recovery RefreshOwned rejected")
	}
	if err := <-doneRecover; err != nil {
		t.Fatalf("recovery RefreshOwned failed: %v", err)
	}
	snap := c.ReleaseSnapshot()
	wantVendorErr := i18n.T(i18n.KeyCmdWhaleisleVendorOverridesTheRuntimePath)
	if snap.CatalogLookupFailed || snap.Busy || snap.Phase != "error" || snap.Err != wantVendorErr || snap.AttentionGeneration != beforeGen+1 {
		t.Fatalf("recovered RefreshOwned did not invoke auto-download after lookup recovery: %+v", snap)
	}
}

func TestAutoDownloadBlockedOnLookupFailureAndResumesOnRecovery(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skipf("native installer staging targets windows/darwin, skipping on %s", runtime.GOOS)
	}
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	prevTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prevTransport })
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")
	t.Setenv(paths.EnvVendor, "")

	payload := []byte("inert native installer fixture; never executed")
	digest := sha256.Sum256(payload)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	http.DefaultTransport = server.Client().Transport

	row := updateCenterFixture()
	row.Version = "1.3.0"
	row.Tag = "v1.3.0"
	row.URL = server.URL + "/fixture.exe"
	if runtime.GOOS == "darwin" {
		row.Platform = "darwin"
		row.Format = "dmg"
		row.URL = server.URL + "/fixture.dmg"
	}
	row.Size = int64(len(payload))
	row.SHA256 = hex.EncodeToString(digest[:])

	c := NewCenterForTest(nil, "1.2.2", "github")
	c.SetVendorReady(true)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		AutoDownload: true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{row},
	})

	doneFail := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return nil, &desktopupdate.CatalogHTTPError{StatusCode: 500}
	}
	c.mu.Unlock()
	if !c.RefreshOwned(nil, context.Background(), func(err error) { doneFail <- err }) {
		t.Fatal("initial failing RefreshOwned rejected")
	}
	<-doneFail
	beforeGen := c.ReleaseSnapshot().AttentionGeneration
	c.MaybeAutoDownload(nil)
	if snap := c.ReleaseSnapshot(); snap.Busy || snap.AttentionGeneration != beforeGen {
		t.Fatalf("MaybeAutoDownload fired while CatalogLookupFailed: %+v", snap)
	}

	// Recovery lookup succeeds -> RefreshOwned calls MaybeAutoDownload automatically.
	doneRecover := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{row}, nil
	}
	c.mu.Unlock()
	if !c.RefreshOwned(nil, context.Background(), func(err error) { doneRecover <- err }) {
		t.Fatal("recovery RefreshOwned rejected")
	}
	if err := <-doneRecover; err != nil {
		t.Fatalf("recovery RefreshOwned failed: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snap := c.ReleaseSnapshot()
		entries, _ := os.ReadDir(filepath.Join(dir, JournalDirectory))
		if !snap.Busy && snap.AttentionGeneration > beforeGen+1 && len(entries) > 0 {
			if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
				if snap.Phase != "ready" || snap.Staged.Path == "" {
					t.Fatalf("resumed auto-download did not stage installer: %+v", snap)
				}
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("auto-download did not resume and settle after lookup recovery: %+v", c.ReleaseSnapshot())
}

func TestAutoDownloadGuardDoesNotSupersedeNewerRefresh(t *testing.T) {
	t.Setenv(paths.EnvUserData, t.TempDir())
	row := testNativeReleaseRow("0.3.0", "", "", false)
	row.Platform = runtime.GOOS
	row.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		row.Format = "dmg"
		row.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	c := NewCenterForTest(nil, "0.2.2", "github")
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded:        true,
		Initialized:         true,
		AutoDownload:        true,
		Route:               "github",
		CatalogRoute:        "github",
		AttentionGeneration: 4,
		Rows:                []desktopupdate.NativeRelease{row},
	})
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(ctx context.Context, _ string) ([]desktopupdate.NativeRelease, error) {
		close(started)
		<-release
		return nil, ctx.Err()
	}
	c.mu.Unlock()

	if !c.RefreshOwned(nil, context.Background(), func(err error) { done <- err }) {
		t.Fatal("RefreshOwned rejected")
	}
	<-started

	// Stale pre-refresh decision (AttentionGeneration=4) AND current generation during Refreshing=true
	// must both refuse without cancelling the active refresh.
	c.download(nil, "", false, nil, &autoDownloadGuard{attentionGen: 4, routeGen: 0, route: "github", requireRuntime: false})
	c.download(nil, "", false, nil, &autoDownloadGuard{attentionGen: 5, routeGen: 0, route: "github", requireRuntime: false})

	snap := c.ReleaseSnapshot()
	if !snap.Refreshing || snap.Busy {
		t.Fatalf("guarded auto-download superseded in-flight refresh: %+v", snap)
	}
	close(release)
	<-done
}

func TestCancelledReplacementLookupAfterRouteRoundTripKeepsStaleCatalogBlocked(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	t.Setenv(paths.EnvVendor, filepath.Join(dir, "override-vendor"))

	row := testNativeReleaseRow("1.3.0", strings.Repeat("b", 40), "mygo-session-runtime-readiness-v2", true)
	if runtime.GOOS == "darwin" {
		row.Platform = "darwin"
		row.Arch = runtime.GOARCH
		row.Format = "dmg"
		row.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.3.0/WhaleIsle-MyGo-1.3.0.dmg"
	}

	b := &promptTestBridge{
		stubBridge: &stubBridge{userData: dir},
		env: ShellEnvironment{
			BuildVersion:       "1.2.2",
			DownloadRoute:      "github",
			WorkbenchCanPrompt: true,
			AskOnUpdate:        true,
			HostID:             "h1",
			HostGeneration:     1,
		},
	}
	win := new(int)
	c := NewCenter(b)
	setPortableReleaseValidator(c)
	c.SetVendorReady(false)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		AutoDownload: true,
		Route:        "github",
		CatalogRoute: "github",
		Rows:         []desktopupdate.NativeRelease{row},
	})

	// Switch github -> cnb -> github so RouteGeneration advances (2) and a replacement lookup is pending.
	c.SetDownloadRoute("cnb")
	c.SetDownloadRoute("github")

	started := make(chan struct{})
	cancelled := make(chan struct{})
	c.mu.Lock()
	c.listReleases = func(ctx context.Context, _ string) ([]desktopupdate.NativeRelease, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	}
	c.mu.Unlock()

	launch1 := c.PrepareLauncherModel(win, false)
	if !launch1.NeedsRefresh || launch1.RefreshSequence == 0 {
		t.Fatalf("expected lazy replacement refresh to start after route round-trip, got %+v", launch1)
	}
	<-started
	c.CancelRefresh(win, launch1.RefreshSequence)
	<-cancelled
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !c.ReleaseSnapshot().Refreshing {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Next repaint must not auto-restart the cancelled lookup, yet stale github rows must remain blocked across all views.
	launch2 := c.PrepareLauncherModel(win, false)
	if launch2.NeedsRefresh || !launch2.CatalogRetry || len(launch2.Rows) != 0 || launch2.UpdateAvailable || launch2.IncompatibleReason != "" {
		t.Fatalf("unexpected post-cancel launcher state (want empty Rows, UpdateAvailable=false, NeedsRefresh=false, CatalogRetry=true): %+v", launch2)
	}
	if about := c.AboutSnapshot(win); about.UpdatePhase != "" || about.UpdateVersion != "" || about.IncompatibleReason != "" {
		t.Fatalf("AboutSnapshot exposed stale catalog projection after cancelled replacement lookup: %+v", about)
	}
	if frame := c.FrameSnapshot(); frame.Phase != "" {
		t.Fatalf("FrameSnapshot exposed stale catalog phase after cancelled replacement lookup: %+v", frame)
	}
	before := c.ReleaseSnapshot()
	if before.CatalogRouteGeneration == before.RouteGeneration {
		t.Fatalf("expected CatalogRouteGeneration (%d) != RouteGeneration (%d) after cancelled replacement lookup", before.CatalogRouteGeneration, before.RouteGeneration)
	}
	c.MaybeAutoDownload(win)
	afterAuto := c.ReleaseSnapshot()
	if afterAuto.Busy || afterAuto.Err != "" || afterAuto.AttentionGeneration != before.AttentionGeneration {
		t.Fatalf("MaybeAutoDownload fired against stale catalog after cancelled replacement lookup: %+v", afterAuto)
	}
	c.RefreshAttention(win)
	if len(b.confirms) != 0 {
		t.Fatalf("startup prompt fired against stale catalog after cancelled replacement lookup: %+v", b.confirms)
	}

	// Succeeding a replacement refresh restores CatalogRouteGeneration == RouteGeneration and re-enables both flows.
	doneOK := make(chan error, 1)
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{row}, nil
	}
	c.mu.Unlock()
	if !c.RefreshOwned(win, context.Background(), func(err error) { doneOK <- err }) {
		t.Fatal("replacement recovery RefreshOwned rejected")
	}
	if err := <-doneOK; err != nil {
		t.Fatalf("replacement recovery RefreshOwned failed: %v", err)
	}
	recovered := c.ReleaseSnapshot()
	wantVendorErr := i18n.T(i18n.KeyCmdWhaleisleVendorOverridesTheRuntimePath)
	if recovered.CatalogRouteGeneration != recovered.RouteGeneration || recovered.Err != wantVendorErr {
		t.Fatalf("expected replacement recovery to sync generation and trigger auto-download guard, got %+v", recovered)
	}
	b.confirms = nil
	c.DismissRelease(win)
	c.RefreshAttention(win)
	if len(b.confirms) != 1 {
		t.Fatalf("startup prompt confirms after replacement lookup recovery = %d, want 1", len(b.confirms))
	}
	if launchRecovered := c.PrepareLauncherModel(win, false); len(launchRecovered.Rows) != 1 || !launchRecovered.UpdateAvailable {
		t.Fatalf("PrepareLauncherModel did not project recovered replacement catalog: %+v", launchRecovered)
	}
	if aboutRecovered := c.AboutSnapshot(win); aboutRecovered.UpdatePhase != "available" || aboutRecovered.UpdateVersion != "1.3.0" {
		t.Fatalf("AboutSnapshot did not project recovered replacement catalog: %+v", aboutRecovered)
	}
	if frameRecovered := c.FrameSnapshot(); frameRecovered.Phase != "available" {
		t.Fatalf("FrameSnapshot did not project recovered replacement catalog: %+v", frameRecovered)
	}
}

func TestDownloadFallbackFetchSanitizesUnavailableReason(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	prevLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	older := testNativeReleaseRow("0.1.0", "", "", false)
	badHost := testNativeReleaseRow("0.3.0", strings.Repeat("d", 40), "unsupported-guard", true)
	c := NewCenterForTest(nil, "0.2.2", "github")
	setPortableReleaseValidator(c)
	c.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		Initialized:  true,
		Route:        "github",
	})
	c.mu.Lock()
	c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
		return []desktopupdate.NativeRelease{older, badHost}, nil
	}
	c.mu.Unlock()
	c.Download(nil, "", false)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := c.ReleaseSnapshot()
		entries, _ := os.ReadDir(filepath.Join(dir, JournalDirectory))
		if !snap.Busy && snap.Phase == "error" && len(entries) > 0 {
			if len(snap.Rows) != 2 {
				t.Fatalf("expected 2 sanitized rows, got %+v", snap.Rows)
			}
			wantOlder := localizedIncompatibility(desktopupdate.IncompatAlreadyInstalled)
			if snap.Rows[0].UnavailableKind != desktopupdate.IncompatAlreadyInstalled || snap.Rows[0].UnavailableReason != wantOlder || strings.Contains(snap.Rows[0].UnavailableReason, "version downgrades are not allowed") {
				t.Fatalf("fallback Download exposed unsanitized downgrade reason: got kind=%s reason=%q want=%q", snap.Rows[0].UnavailableKind.ErrCopyCode(), snap.Rows[0].UnavailableReason, wantOlder)
			}
			wantHost := localizedIncompatibility(desktopupdate.IncompatHostMismatch)
			if snap.Rows[1].UnavailableKind != desktopupdate.IncompatHostMismatch || snap.Rows[1].UnavailableReason != wantHost || strings.Contains(snap.Rows[1].UnavailableReason, "unsupported-guard") {
				t.Fatalf("fallback Download exposed unsanitized host mismatch reason: got kind=%s reason=%q want=%q", snap.Rows[1].UnavailableKind.ErrCopyCode(), snap.Rows[1].UnavailableReason, wantHost)
			}
			if snap.CatalogLookupFailed || snap.CatalogRoute != "github" || snap.CatalogRouteGeneration != snap.RouteGeneration {
				t.Fatalf("unexpected catalog state after sanitized fallback fetch: %+v", snap)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for sanitized fallback Download: %+v", c.ReleaseSnapshot())
}

func TestRouteSwitchCancelsUnpinnedDownloadLookupWithoutPinningOrError(t *testing.T) {
	validRow := testNativeReleaseRow("0.3.0", "", "", false)
	validRow.Platform = runtime.GOOS
	validRow.Arch = runtime.GOARCH
	if runtime.GOOS == "darwin" {
		validRow.Format = "dmg"
		validRow.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}

	for _, tc := range []struct {
		name string
		list func(ctx context.Context, route string, started chan<- struct{}) ([]desktopupdate.NativeRelease, error)
	}{
		{
			name: "late-rows-ignored",
			list: func(_ context.Context, _ string, started chan<- struct{}) ([]desktopupdate.NativeRelease, error) {
				close(started)
				return []desktopupdate.NativeRelease{validRow}, nil
			},
		},
		{
			name: "late-error-ignored",
			list: func(_ context.Context, _ string, started chan<- struct{}) ([]desktopupdate.NativeRelease, error) {
				close(started)
				return nil, &desktopupdate.CatalogHTTPError{StatusCode: 500}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(paths.EnvUserData, dir)
			c := NewCenterForTest(nil, "0.2.2", "github")
			c.RestoreReleaseState(ReleaseState{
				CenterLoaded: true,
				Initialized:  true,
				Route:        "github",
			})
			started := make(chan struct{})
			unblock := make(chan struct{})
			c.mu.Lock()
			c.listReleases = func(ctx context.Context, route string) ([]desktopupdate.NativeRelease, error) {
				rows, err := tc.list(ctx, route, started)
				<-unblock
				return rows, err
			}
			c.mu.Unlock()

			c.Download(nil, "", false)
			<-started
			c.SetDownloadRoute("cnb")
			close(unblock)

			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				snap := c.ReleaseSnapshot()
				if !snap.Busy {
					if snap.Active.Tag != "" || snap.Staged.Path != "" || snap.Status != "" || snap.Phase != "" || snap.Err != "" || snap.CatalogFault != nil || snap.CatalogLookupFailed || snap.Phase == "error" {
						t.Fatalf("superseded unpinned Download leaked state after SetDownloadRoute: %+v", snap)
					}
					if snap.CatalogRouteGeneration == snap.RouteGeneration {
						t.Fatalf("superseded unpinned Download synchronized CatalogRouteGeneration=%d with RouteGeneration=%d", snap.CatalogRouteGeneration, snap.RouteGeneration)
					}
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatalf("timed out waiting for superseded unpinned Download (%s): %+v", tc.name, c.ReleaseSnapshot())
		})
	}
}

func TestResumedCrossRoutePausedTransferDoesNotRelabelCatalog(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skipf("native paused transfer validation targets windows/darwin, skipping on %s", runtime.GOOS)
	}
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	prevTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prevTransport })
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")

	payload := []byte("inert native installer for cross-route resume test")
	digest := sha256.Sum256(payload)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	http.DefaultTransport = server.Client().Transport

	release := updateCenterFixture()
	release.Version = "0.3.0"
	release.Tag = "v0.3.0"
	if runtime.GOOS == "darwin" {
		release.Platform = "darwin"
		release.Format = "dmg"
		release.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.3.0/WhaleIsle-MyGo-0.3.0.dmg"
	}
	release.URL = server.URL + "/fixture.exe"
	if runtime.GOOS == "darwin" {
		release.URL = server.URL + "/fixture.dmg"
	}
	release.Size = int64(len(payload))
	release.SHA256 = hex.EncodeToString(digest[:])

	seed := NewCenterForTest(nil, "0.2.2", "github")
	seed.RestoreReleaseState(ReleaseState{
		CenterLoaded: true,
		AutoDownload: false,
		Paused:       true,
		Phase:        "paused",
		Active:       release,
		Route:        "github",
		Staging:      nativeReleaseStagingDir(dir, release),
	})
	seed.Persist()

	reopened := NewCenterForTest(nil, "0.2.2", "cnb")
	reopened.EnsureLoaded()
	beforeResume := reopened.ReleaseSnapshot()
	if len(beforeResume.Rows) != 0 || beforeResume.CatalogRoute != "" || beforeResume.Initialized || beforeResume.Active.DownloadRoute != "github" {
		t.Fatalf("EnsureLoaded polluted catalog fields from paused transfer: %+v", beforeResume)
	}

	reopened.Resume(nil)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snap := reopened.ReleaseSnapshot()
		entries, _ := os.ReadDir(filepath.Join(dir, JournalDirectory))
		if !snap.Busy && snap.Phase == "ready" && len(entries) > 0 {
			if len(snap.Rows) != 0 || snap.CatalogRoute == "cnb" || snap.Initialized {
				t.Fatalf("resumed cross-route pinned transfer relabeled catalog as cnb: %+v", snap)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for cross-route Resume completion: %+v", reopened.ReleaseSnapshot())
}

func seedUpdaterCacheEntry(t *testing.T, cacheDir, version, digest, format string) {
	t.Helper()
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := []byte("cached-installer-" + version + "-" + digest[:8])
	suffix := ".exe"
	if format == "dmg" {
		suffix = ".dmg"
	}
	meta := desktopupdate.NativeRelease{
		Feed:        desktopupdate.Feed{Version: version, SHA256: digest, Size: int64(len(payload))},
		Tag:         "v" + version,
		Format:      format,
		PackageKind: "full",
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, digest+suffix), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, digest+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureLoadedRetireCompletedReclaimsPartialAndPrunesCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)

	completed := updateCenterFixture()
	completed.Version = "1.2.3"
	completed.Tag = "v1.2.3"
	rec := NativeUpdateRecord{
		Version:      nativeUpdateRecordVersion,
		Route:        "github",
		Phase:        "ready",
		AutoDownload: true,
		Active:       completed,
		Staged:       desktopupdate.ApplyResult{Path: filepath.Join(nativeReleaseStagingDir(dir, completed), "fixture.exe"), SHA256: completed.SHA256, Size: completed.Size},
		StagedTag:    completed.Tag,
	}
	if err := writeNativeUpdateRecord(dir, rec); err != nil {
		t.Fatal(err)
	}

	retiredStaging := nativeReleaseStagingDir(dir, completed)
	if err := os.MkdirAll(retiredStaging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(retiredStaging, "fixture.exe"), []byte("completed installer"), 0o600); err != nil {
		t.Fatal(err)
	}
	orphanStaging := filepath.Join(dir, "updates", "native-partials", "orphan-dir")
	if err := os.MkdirAll(orphanStaging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanStaging, "stale.part"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	cacheDir := desktopupdate.NativeInstallerCacheDir(filepath.Join(dir, "updates"))
	staleDigest := strings.Repeat("b", 64)
	currentDigest := strings.Repeat("c", 64)
	seedUpdaterCacheEntry(t, cacheDir, "1.2.0", staleDigest, "nsis")
	seedUpdaterCacheEntry(t, cacheDir, "1.2.3", currentDigest, "nsis")
	if err := os.WriteFile(filepath.Join(cacheDir, "installer-temp.part"), []byte("tmp"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := NewCenterForTest(nil, "1.2.3", "github")
	c.EnsureLoaded()

	snap := c.ReleaseSnapshot()
	if snap.Active.Tag != "" || snap.Staged.Path != "" || snap.Err != "" {
		t.Fatalf("expected completed update to retire cleanly, got %+v", snap)
	}
	if _, err := os.Stat(retiredStaging); !os.IsNotExist(err) {
		t.Fatalf("expected retired staging dir to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(orphanStaging); !os.IsNotExist(err) {
		t.Fatalf("expected orphan staging dir to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, staleDigest+".exe")); !os.IsNotExist(err) {
		t.Fatalf("expected stale cache installer to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "installer-temp.part")); !os.IsNotExist(err) {
		t.Fatalf("expected orphan .part cache file to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, currentDigest+".exe")); err != nil {
		t.Fatalf("expected current version cache installer to remain, stat err=%v", err)
	}
}

func TestEnsureLoadedMalformedRecordPreservesPartials(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	updatesDir := filepath.Join(dir, "updates")
	if err := os.MkdirAll(updatesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(updatesDir, "update-center.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	stagingDir := filepath.Join(updatesDir, "native-partials", "keep-for-forensics")
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(stagingDir, "partial.bin")
	if err := os.WriteFile(sentinel, []byte("forensic bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := NewCenterForTest(nil, "1.2.2", "github")
	c.EnsureLoaded()
	if c.ReleaseSnapshot().Err == "" {
		t.Fatal("expected corrupt update-center.json to report error")
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("malformed update-center.json must not delete staging dirs, stat err=%v", err)
	}
}

func TestEnsureLoadedMissingRecordPrunesOrphansAndCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)

	orphanDir := filepath.Join(dir, "updates", "native-partials", "leftover-v1.0.0")
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "leftover.part"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cacheDir := desktopupdate.NativeInstallerCacheDir(filepath.Join(dir, "updates"))
	staleDigest := strings.Repeat("d", 64)
	currentDigest := strings.Repeat("e", 64)
	seedUpdaterCacheEntry(t, cacheDir, "1.0.0", staleDigest, "nsis")
	seedUpdaterCacheEntry(t, cacheDir, "1.2.2", currentDigest, "nsis")

	c := NewCenterForTest(nil, "1.2.2", "github")
	c.EnsureLoaded()

	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("expected orphan partial dir to be pruned when no record exists, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, staleDigest+".exe")); !os.IsNotExist(err) {
		t.Fatalf("expected stale cache entry to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, currentDigest+".exe")); err != nil {
		t.Fatalf("expected current version cache entry to remain, stat err=%v", err)
	}
}

func TestPruneOrphanNativePartialsKeepsActiveStaging(t *testing.T) {
	dir := t.TempDir()
	keepDir := filepath.Join(dir, "updates", "native-partials", "active-target")
	orphanDir := filepath.Join(dir, "updates", "native-partials", "stale-target")
	for _, d := range []string{keepDir, orphanDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "data.part"), []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pruneOrphanNativePartials(dir, keepDir)

	if _, err := os.Stat(filepath.Join(keepDir, "data.part")); err != nil {
		t.Fatalf("expected active staging dir to be preserved, stat err=%v", err)
	}
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("expected orphan staging dir to be removed, stat err=%v", err)
	}
}

func TestDownloadSwitchTargetDiscardsPreviousStagingAndSameTargetResumes(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skipf("native download validation targets windows/darwin, skipping on %s", runtime.GOOS)
	}
	prevTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prevTransport })
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")
	t.Setenv(paths.EnvVendor, "")

	payload1 := []byte("inert native installer fixture v1.2.3")
	digest1 := sha256.Sum256(payload1)
	payload2 := []byte("inert native installer fixture v1.2.4 newer")
	digest2 := sha256.Sum256(payload2)

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "v1.2.3"):
			_, _ = w.Write(payload1)
		default:
			_, _ = w.Write(payload2)
		}
	}))
	defer server.Close()
	http.DefaultTransport = server.Client().Transport

	makeRelease := func(version string, payload []byte, digest [32]byte) desktopupdate.NativeRelease {
		rel := updateCenterFixture()
		rel.Version = version
		rel.Tag = "v" + version
		rel.Size = int64(len(payload))
		rel.SHA256 = hex.EncodeToString(digest[:])
		if runtime.GOOS == "darwin" {
			rel.Platform = "darwin"
			rel.Format = "dmg"
			rel.URL = server.URL + "/v" + version + "/fixture.dmg"
		} else {
			rel.URL = server.URL + "/v" + version + "/fixture.exe"
		}
		return rel
	}

	rel1 := makeRelease("1.2.3", payload1, digest1)
	rel2 := makeRelease("1.2.4", payload2, digest2)

	t.Run("switch-target-discards-previous-staging", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(paths.EnvUserData, dir)
		prevStaging := nativeReleaseStagingDir(dir, rel1)
		if err := os.MkdirAll(prevStaging, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prevStaging, "old.part"), []byte("old partial"), 0o600); err != nil {
			t.Fatal(err)
		}

		c := NewCenterForTest(nil, "1.2.2", "github")
		c.SetVendorReady(true)
		c.RestoreReleaseState(ReleaseState{
			CenterLoaded: true,
			Initialized:  true,
			Rows:         []desktopupdate.NativeRelease{rel1, rel2},
			Route:        "github",
			CatalogRoute: "github",
			Active:       rel1,
			Staging:      prevStaging,
			Paused:       true,
			Phase:        "paused",
		})
		c.Download(nil, rel2.PackageKey(), false)

		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			snap := c.ReleaseSnapshot()
			if !snap.Busy && snap.Phase == "ready" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		snap := c.ReleaseSnapshot()
		if snap.Phase != "ready" || snap.Active.Tag != rel2.Tag {
			t.Fatalf("expected v1.2.4 download to reach ready, got %+v", snap)
		}
		if _, err := os.Stat(prevStaging); !os.IsNotExist(err) {
			t.Fatalf("expected previous target staging dir %s to be discarded, stat err=%v", prevStaging, err)
		}
		newStaging := nativeReleaseStagingDir(dir, rel2)
		if _, err := os.Stat(newStaging); err != nil {
			t.Fatalf("expected new target staging dir %s to exist, stat err=%v", newStaging, err)
		}
	})

	t.Run("same-target-preserves-staging-for-resume", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(paths.EnvUserData, dir)
		staging := nativeReleaseStagingDir(dir, rel1)
		if err := os.MkdirAll(staging, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(staging, "resume-marker.txt")
		if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}

		c := NewCenterForTest(nil, "1.2.2", "github")
		c.SetVendorReady(true)
		c.RestoreReleaseState(ReleaseState{
			CenterLoaded: true,
			Initialized:  true,
			Rows:         []desktopupdate.NativeRelease{rel1},
			Route:        "github",
			CatalogRoute: "github",
			Active:       rel1,
			Staging:      staging,
			Paused:       true,
			Phase:        "paused",
		})
		c.Download(nil, rel1.PackageKey(), false)

		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			snap := c.ReleaseSnapshot()
			if !snap.Busy && snap.Phase == "ready" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		snap := c.ReleaseSnapshot()
		if snap.Phase != "ready" {
			t.Fatalf("expected resumed download to reach ready, got %+v", snap)
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("expected same-target staging dir to be preserved for resume, stat err=%v", err)
		}
	})
}

func TestDownloadSwitchPreflightFailureRollsBackPausedSnapshot(t *testing.T) {
	t.Setenv(paths.EnvVendor, "")

	rel1 := updateCenterFixture()
	rel1.Version = "1.2.3"
	rel1.Tag = "v1.2.3"
	rel1.Size = 16384
	if runtime.GOOS == "darwin" {
		rel1.Format = "dmg"
		rel1.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.3/fixture.dmg"
	}

	rel2 := rel1
	rel2.Version = "1.2.4"
	rel2.Tag = "v1.2.4"
	rel2.SHA256 = strings.Repeat("b", 64)
	rel2.URL = strings.ReplaceAll(rel1.URL, "v1.2.3", "v1.2.4")

	setupPaused := func(t *testing.T, rows []desktopupdate.NativeRelease) (*Center, string, string) {
		t.Helper()
		dir := t.TempDir()
		t.Setenv(paths.EnvUserData, dir)
		prevStaging := nativeReleaseStagingDir(dir, rel1)
		if err := os.MkdirAll(prevStaging, 0o700); err != nil {
			t.Fatal(err)
		}
		partialFile := filepath.Join(prevStaging, "old.part")
		if err := os.WriteFile(partialFile, []byte("partial-v1.2.3"), 0o600); err != nil {
			t.Fatal(err)
		}
		c := NewCenterForTest(nil, "1.2.2", "github")
		c.SetVendorReady(true)
		c.RestoreReleaseState(ReleaseState{
			CenterLoaded:    true,
			Initialized:     true,
			Rows:            rows,
			Route:           "github",
			CatalogRoute:    "github",
			Selected:        rel1.PackageKey(),
			Active:          rel1,
			Staging:         prevStaging,
			Received:        4096,
			Total:           16384,
			RequireRuntime:  false,
			ExplicitVersion: true,
			Paused:          true,
			Phase:           "paused",
			Status:          lifecycleText("下载已暂停，可继续。", "Download paused. You can resume it."),
		})
		c.Persist()
		return c, prevStaging, partialFile
	}

	waitIdle := func(t *testing.T, c *Center) ReleaseState {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			snap := c.ReleaseSnapshot()
			if !snap.Busy {
				return snap
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for download to settle: %+v", c.ReleaseSnapshot())
		return ReleaseState{}
	}

	assertPausedSnapshotIntact := func(t *testing.T, c *Center, snap ReleaseState, prevStaging, partialFile string) {
		t.Helper()
		if !snap.Paused || snap.Phase != "paused" {
			t.Fatalf("expected paused rollback, got Paused=%v Phase=%q", snap.Paused, snap.Phase)
		}
		if snap.Active.Tag != rel1.Tag || snap.Staging != prevStaging {
			t.Fatalf("expected active=%s staging=%s, got active=%s staging=%s", rel1.Tag, prevStaging, snap.Active.Tag, snap.Staging)
		}
		if snap.Received != 4096 || snap.Total != 16384 {
			t.Fatalf("expected progress 4096/16384 preserved, got %d/%d", snap.Received, snap.Total)
		}
		if snap.Selected != rel1.PackageKey() || snap.RequireRuntime || !snap.ExplicitVersion || snap.Route != "github" {
			t.Fatalf("expected paused metadata preserved, got Selected=%q RequireRuntime=%v ExplicitVersion=%v Route=%q", snap.Selected, snap.RequireRuntime, snap.ExplicitVersion, snap.Route)
		}
		if _, err := os.Stat(partialFile); err != nil {
			t.Fatalf("expected previous staging file %s to remain intact, stat err=%v", partialFile, err)
		}
		rec, err := c.ReadRecord()
		if err != nil {
			t.Fatalf("ReadRecord failed: %v", err)
		}
		if rec.Phase != "paused" || rec.Active.Tag != rel1.Tag || rec.Received != 4096 || rec.Total != 16384 {
			t.Fatalf("expected update-center.json paused record preserved, got %+v", rec)
		}
	}

	t.Run("catalog-list-error", func(t *testing.T) {
		c, prevStaging, partialFile := setupPaused(t, nil)
		c.mu.Lock()
		c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
			return nil, &desktopupdate.CatalogHTTPError{StatusCode: 503}
		}
		c.mu.Unlock()

		c.Download(nil, rel2.PackageKey(), false)
		snap := waitIdle(t, c)
		assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)
		if snap.Err == "" || snap.CatalogFault == nil || !snap.CatalogRetry {
			t.Fatalf("expected preflight catalog error surfaced alongside paused state, got Err=%q CatalogFault=%v CatalogRetry=%v", snap.Err, snap.CatalogFault, snap.CatalogRetry)
		}
		launch := c.PrepareLauncherModel(nil, true)
		if !launch.Paused || launch.Phase != "paused" || launch.Received != 4096 || launch.Total != 16384 || launch.Err == "" {
			t.Fatalf("expected launcher snapshot to expose paused progress alongside preflight error, got %+v", launch)
		}
	})

	t.Run("select-release-error", func(t *testing.T) {
		incompatible := rel2
		incompatible.UnavailableKind = desktopupdate.IncompatHostMismatch
		incompatible.UnavailableReason = "unsupported host"
		c, prevStaging, partialFile := setupPaused(t, []desktopupdate.NativeRelease{rel1, incompatible})

		c.Download(nil, incompatible.PackageKey(), false)
		snap := waitIdle(t, c)
		assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)
		if snap.Err == "" {
			t.Fatalf("expected incompatible selection error surfaced alongside paused state, got empty Err")
		}

		c.Download(nil, "v9.9.9-missing", false)
		snap = waitIdle(t, c)
		assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)
		if snap.Err == "" {
			t.Fatalf("expected missing selection error surfaced alongside paused state, got empty Err")
		}
	})

	t.Run("route-superseded", func(t *testing.T) {
		c, prevStaging, partialFile := setupPaused(t, nil)
		started := make(chan struct{})
		unblock := make(chan struct{})
		c.mu.Lock()
		c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
			close(started)
			<-unblock
			return []desktopupdate.NativeRelease{rel1, rel2}, nil
		}
		c.mu.Unlock()

		c.Download(nil, rel2.PackageKey(), false)
		<-started
		c.SetDownloadRoute("cnb")
		close(unblock)

		snap := waitIdle(t, c)
		assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)
		if snap.Phase == "checking" {
			t.Fatalf("expected superseded preflight not to leave Phase=checking, got %+v", snap)
		}
	})

	t.Run("preflight-cancel-restores-paused", func(t *testing.T) {
		c, prevStaging, partialFile := setupPaused(t, nil)
		started := make(chan struct{})
		c.mu.Lock()
		c.listReleases = func(ctx context.Context, _ string) ([]desktopupdate.NativeRelease, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		c.mu.Unlock()

		c.Download(nil, rel2.PackageKey(), false)
		<-started
		c.Cancel(nil)

		snap := waitIdle(t, c)
		assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)
		if snap.Err != "" {
			t.Fatalf("expected preflight cancel not to leave error text, got %q", snap.Err)
		}
	})

	t.Run("post-rollback-cancel-unlocks-refresh-and-vendor-ready", func(t *testing.T) {
		c, prevStaging, partialFile := setupPaused(t, []desktopupdate.NativeRelease{rel1})

		c.Download(nil, "v9.9.9-missing", false)
		snap := waitIdle(t, c)
		assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)

		c.Cancel(nil)
		afterCancel := c.ReleaseSnapshot()
		if afterCancel.Paused || afterCancel.Active.Tag != "" || afterCancel.Staging != "" || afterCancel.Received != 0 || afterCancel.Total != 0 {
			t.Fatalf("expected Cancel after rollback to clear transfer completely, got %+v", afterCancel)
		}
		if hasPinnedTransfer(afterCancel) {
			t.Fatalf("expected hasPinnedTransfer false after Cancel, got %+v", afterCancel)
		}
		if _, err := os.Stat(prevStaging); !os.IsNotExist(err) {
			t.Fatalf("expected previous staging dir %s removed on Cancel, stat err=%v", prevStaging, err)
		}

		c.SetVendorReady(false)
		if !c.ReleaseSnapshot().RequireRuntime {
			t.Fatalf("expected SetVendorReady(false) to update RequireRuntime after Cancel")
		}

		refreshed := make(chan error, 1)
		c.mu.Lock()
		c.listReleases = func(context.Context, string) ([]desktopupdate.NativeRelease, error) {
			return []desktopupdate.NativeRelease{rel1}, nil
		}
		c.mu.Unlock()
		if !c.RefreshOwned(nil, context.Background(), func(err error) { refreshed <- err }) {
			t.Fatalf("expected RefreshOwned to start after Cancel")
		}
		select {
		case err := <-refreshed:
			if err != nil {
				t.Fatalf("expected RefreshOwned to succeed, got %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for RefreshOwned after Cancel")
		}
	})

	t.Run("post-rollback-resume", func(t *testing.T) {
		if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
			// Verify Resume still targets rel1 and preserves staging even where native validation rejects host OS.
			c, prevStaging, partialFile := setupPaused(t, []desktopupdate.NativeRelease{rel1})
			c.Download(nil, "v9.9.9-missing", false)
			snap := waitIdle(t, c)
			assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)

			c.Resume(nil)
			resumed := waitIdle(t, c)
			if !resumed.Paused || resumed.Phase != "paused" || resumed.Active.Tag != rel1.Tag || resumed.Staging != prevStaging {
				t.Fatalf("expected Resume to remain pinned to rel1, got %+v", resumed)
			}
			if _, err := os.Stat(partialFile); err != nil {
				t.Fatalf("expected staging file preserved during Resume, stat err=%v", err)
			}
			return
		}

		prevTransport := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = prevTransport })
		t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
		t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")

		payload := []byte("inert native installer fixture v1.2.3 resume")
		digest := sha256.Sum256(payload)
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(payload)
		}))
		defer server.Close()
		http.DefaultTransport = server.Client().Transport

		resumable := rel1
		resumable.Size = int64(len(payload))
		resumable.SHA256 = hex.EncodeToString(digest[:])
		if runtime.GOOS == "darwin" {
			resumable.URL = server.URL + "/v1.2.3/fixture.dmg"
		} else {
			resumable.URL = server.URL + "/v1.2.3/fixture.exe"
		}

		dir := t.TempDir()
		t.Setenv(paths.EnvUserData, dir)
		prevStaging := nativeReleaseStagingDir(dir, resumable)
		if err := os.MkdirAll(prevStaging, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(prevStaging, "resume-marker.txt")
		if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}

		c := NewCenterForTest(nil, "1.2.2", "github")
		c.SetVendorReady(true)
		c.RestoreReleaseState(ReleaseState{
			CenterLoaded: true,
			Initialized:  true,
			Rows:         []desktopupdate.NativeRelease{resumable},
			Route:        "github",
			CatalogRoute: "github",
			Selected:     resumable.PackageKey(),
			Active:       resumable,
			Staging:      prevStaging,
			Received:     16,
			Total:        resumable.Size,
			Paused:       true,
			Phase:        "paused",
		})
		c.Persist()

		c.Download(nil, "v9.9.9-missing", false)
		rolledBack := waitIdle(t, c)
		if !rolledBack.Paused || rolledBack.Phase != "paused" || rolledBack.Active.Tag != resumable.Tag || rolledBack.Err == "" {
			t.Fatalf("expected rollback before Resume, got %+v", rolledBack)
		}

		c.Resume(nil)
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			snap := c.ReleaseSnapshot()
			if !snap.Busy && snap.Phase == "ready" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		ready := c.ReleaseSnapshot()
		if ready.Phase != "ready" || ready.Active.Tag != resumable.Tag {
			t.Fatalf("expected Resume after rollback to reach ready for %s, got %+v", resumable.Tag, ready)
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("expected staging sentinel preserved across rollback+Resume, stat err=%v", err)
		}
	})

	t.Run("dismiss-release-clears-stray-active-and-staging", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(paths.EnvUserData, dir)
		c := NewCenterForTest(nil, "1.2.2", "github")
		c.RestoreReleaseState(ReleaseState{
			CenterLoaded: true,
			Initialized:  true,
			Route:        "github",
			CatalogRoute: "github",
			Active:       rel1,
			Staging:      nativeReleaseStagingDir(dir, rel1),
			Received:     100,
			Total:        200,
			Err:          "transient failure",
			Phase:        "error",
		})

		c.DismissRelease(nil)
		snap := c.ReleaseSnapshot()
		if snap.Active.Tag != "" || snap.Staging != "" || snap.Received != 0 || snap.Total != 0 {
			t.Fatalf("expected DismissRelease to clear stray Active/Staging when unpaused and unstaged, got %+v", snap)
		}
		if hasPinnedTransfer(snap) {
			t.Fatalf("expected hasPinnedTransfer false after DismissRelease invariant cleanup, got %+v", snap)
		}
	})

	t.Run("err-route-superseded-direct-and-completed-download-invariant", func(t *testing.T) {
		c, prevStaging, partialFile := setupPaused(t, nil)
		c.mu.Lock()
		prevPaused := &pausedTransferSnapshot{
			Active:          c.releases.Active,
			Staging:         c.releases.Staging,
			Received:        c.releases.Received,
			Total:           c.releases.Total,
			Selected:        c.releases.Selected,
			RequireRuntime:  c.releases.RequireRuntime,
			ExplicitVersion: c.releases.ExplicitVersion,
			Route:           c.releases.Route,
			Status:          c.releases.Status,
		}
		routeGen := c.releases.RouteGeneration
		c.releases.Busy = true
		c.releases.Paused = false
		c.releases.Phase = "checking"
		c.releases.Received, c.releases.Total = 0, 0
		c.releases.Route = "cnb"
		c.mu.Unlock()

		c.completeDownloadResult(c.userDataDir(), "1.2.2", "github", nil, routeGen, catalogFetchNone, nil, true, prevPaused, desktopupdate.NativeRelease{}, desktopupdate.ApplyResult{}, errRouteSuperseded)
		snap := c.ReleaseSnapshot()
		if snap.Busy {
			t.Fatalf("expected Busy=false after errRouteSuperseded, got %+v", snap)
		}
		assertPausedSnapshotIntact(t, c, snap, prevStaging, partialFile)

		// Verify completedDownload invariant clears stray Active/Staging when unpaused and unstaged.
		stray := ReleaseState{
			Initialized: true,
			Route:       "github",
			Active:      rel1,
			Staging:     prevStaging,
			Received:    128,
			Total:       256,
		}
		settled, _ := completedDownload(stray, "1.2.2", "github", nil, 0, catalogFetchNone, nil, desktopupdate.NativeRelease{}, desktopupdate.ApplyResult{}, &desktopupdate.CatalogHTTPError{StatusCode: 500})
		if settled.Active.Tag != "" || settled.Staging != "" || settled.Received != 0 || settled.Total != 0 {
			t.Fatalf("expected completedDownload invariant to clear stray Active/Staging, got %+v", settled)
		}
		if hasPinnedTransfer(settled) {
			t.Fatalf("expected hasPinnedTransfer false after unpaused preflight error, got %+v", settled)
		}
	})
}
