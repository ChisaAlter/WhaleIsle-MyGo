package launcher

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/update"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/i18n"
)

func TestUpdateCenterPauseResumePreferenceAndUnavailableRoute(t *testing.T) {
	busy, paused, automatic := true, false, false
	var pauses, resumes int
	model := func() Model {
		status := releaseText("正在下载并校验安装包", "Downloading and verifying installer")
		if paused {
			status = releaseText("下载已暂停，可继续。", "Download paused. You can resume it.")
		}
		return Model{VendorReady: true, Version: "0.3.13", ReleaseBusy: busy, ReleasePaused: paused, ReleaseAutoDownload: automatic, ReleasePhase: "downloading", ReleaseStatus: status, ReleaseReceived: 8 << 20, ReleaseTotal: 32 << 20,
			OnCancelRelease: func() {}, OnPauseRelease: func() { pauses++; busy = false; paused = true }, OnResumeRelease: func() { resumes++; busy = true; paused = false }, OnSetAutoDownload: func(v bool) { automatic = v }}
	}
	tt := ui.NewTester(func(c *ui.Context) { UpdateCenter(c, model()) }, 1060, 660)
	save := func(name string) {
		if dir := os.Getenv("WHALEISLE_LIFECYCLE_SHOTS"); dir != "" {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()
		}
	}
	save("update-center-downloading.png")
	if err := tt.Click(releaseText("有新版本时在后台自动下载", "Download new versions automatically in the background")); err != nil {
		t.Fatal(err)
	}
	if !automatic {
		t.Fatal("auto-download preference callback not consumed")
	}
	if err := tt.Click(releaseText("暂停", "Pause")); err != nil {
		t.Fatal(err)
	}
	if pauses != 1 || !paused {
		t.Fatal("pause callback not consumed")
	}
	save("update-center-paused.png")
	if err := tt.Click(releaseText("继续下载", "Resume download")); err != nil {
		t.Fatal(err)
	}
	if resumes != 1 || paused {
		t.Fatal("resume callback not consumed")
	}

	route := "github"
	reason := releaseText("CNB 尚未配置 鲸屿 MyGo 原生发布源，请使用 GitHub。", "CNB has no configured Whale Isle MyGo native release source. Use GitHub.")
	blocked := ui.NewTester(func(c *ui.Context) {
		Maintenance(c, MaintenancePreferences, Model{DownloadRoute: &route, RouteUnavailable: map[string]string{"cnb": reason}})
	}, 600, 320)
	if !blocked.HasText(reason) {
		t.Fatal("unavailable channel reason missing")
	}
	_ = blocked.Click("CNB")
	if route != "github" {
		t.Fatal("unconfigured native channel was selectable")
	}
}

func TestUpdateCenterInstallingDoesNotOfferDownloadCancellation(t *testing.T) {
	m := Model{ReleaseBusy: true, ReleasePhase: "installing", OnCancelRelease: func() { t.Fatal("install exposed download cancellation") }}
	tt := ui.NewTester(func(c *ui.Context) { UpdateCenterFooter(c, m) }, 600, 240)
	if _, ok := tt.Find(releaseText("取消", "Cancel")); ok {
		t.Fatal("the download cancel action cannot cancel installation admission")
	}
}

func TestUpdateCenterIncompatibleBannerAutoExpandsAndOpensReleases(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	opened := 0
	row := update.NativeRelease{
		Feed:              update.Feed{Version: "0.4.0", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe", SHA256: strings.Repeat("a", 64), Size: 2 << 20},
		Tag:               "v0.4.0",
		Platform:          runtime.GOOS,
		Arch:              runtime.GOARCH,
		Format:            "nsis",
		PackageKind:       "full",
		RuntimeIncluded:   true,
		UnavailableKind:   update.IncompatHostMismatch,
		UnavailableReason: "raw unlocalized reason",
	}
	m := Model{
		ThemeID:            "light",
		Version:            "0.3.0",
		VendorReady:        false,
		Releases:           []update.NativeRelease{row},
		OnOpenReleasesPage: func() { opened++ },
	}
	tt := ui.NewTester(func(c *ui.Context) { UpdateCenter(c, m) }, 960, 720)
	if !tt.HasText("New version v0.4.0 found (manual update)") {
		t.Fatalf("missing incompatible warning banner: %v", tt.Texts())
	}
	if !tt.HasText("Manual update") || !tt.HasText("Latest") {
		t.Fatalf("missing Manual update / Latest badge on newer incompatible row: %v", tt.Texts())
	}
	if !tt.HasText("Full installer") || !tt.HasText("Download this version") {
		t.Fatalf("row body did not expand to show package details/button: %v", tt.Texts())
	}
	reasonMatches := 0
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "incompatible Host runtime") {
			reasonMatches++
		}
	}
	if reasonMatches < 2 {
		t.Fatalf("expected localized reason in both banner and expanded row body, got %d matches: %v", reasonMatches, tt.Texts())
	}
	if err := tt.Click("Open Releases"); err != nil {
		t.Fatalf("click Open Releases: %v", err)
	}
	if opened != 1 {
		t.Fatalf("opened = %d, want 1", opened)
	}
}

func TestUpdateCenterAutoExpandsMountedRowWhenVendorReadinessDrops(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	row := update.NativeRelease{
		Feed:            update.Feed{Version: "0.4.0", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe", SHA256: strings.Repeat("a", 64), Size: 2 << 20},
		Tag:             "v0.4.0",
		Platform:        runtime.GOOS,
		Arch:            runtime.GOARCH,
		Format:          "nsis",
		PackageKind:     "full",
		RuntimeIncluded: false,
	}
	vendorReady := true
	tt := ui.NewTester(func(c *ui.Context) {
		UpdateCenter(c, Model{
			ThemeID:     "light",
			Version:     "0.3.0",
			VendorReady: vendorReady,
			Releases:    []update.NativeRelease{row},
		})
	}, 960, 720)
	if tt.HasText("Full installer") {
		t.Fatalf("compatible shell-only row unexpectedly started expanded: %v", tt.Texts())
	}

	vendorReady = false
	tt.Frame()
	if !tt.HasText("Full installer") {
		t.Fatalf("previously mounted row stayed collapsed after VendorReady dropped to false: %v", tt.Texts())
	}
	wantRuntimeErr := errcopy.SentenceFor("UPDATE_RUNTIME_REQUIRED", "")
	if !tt.HasText(wantRuntimeErr) {
		t.Fatalf("missing runtime-required explanation %q after auto-expand: %v", wantRuntimeErr, tt.Texts())
	}

	if err := tt.Click("v0.4.0"); err != nil {
		t.Fatalf("click row header v0.4.0 to collapse: %v", err)
	}
	if tt.HasText("Full installer") {
		t.Fatalf("manual collapse of auto-expanded row did not stick: %v", tt.Texts())
	}
}

func TestUpdateCenterMasksUnmappedUnavailableReason(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	row := update.NativeRelease{
		Feed:              update.Feed{Version: "0.4.0", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe", SHA256: strings.Repeat("a", 64), Size: 2 << 20},
		Tag:               "v0.4.0",
		Platform:          runtime.GOOS,
		Arch:              runtime.GOARCH,
		Format:            "nsis",
		PackageKind:       "full",
		RuntimeIncluded:   true,
		UnavailableKind:   update.IncompatNone,
		UnavailableReason: "raw internal detail",
	}
	tt := ui.NewTester(func(c *ui.Context) {
		UpdateCenter(c, Model{
			ThemeID:  "light",
			Version:  "0.3.0",
			Releases: []update.NativeRelease{row},
		})
	}, 960, 720)
	want := errcopy.SentenceFor(update.IncompatMetadata.ErrCopyCode(), "")
	if !tt.HasText(want) {
		t.Fatalf("missing localized metadata fallback %q in %v", want, tt.Texts())
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "raw internal detail") {
			t.Fatalf("raw diagnostic leaked into UpdateCenter UI: %q", text)
		}
	}
}

func TestUpdateCenterDisablesDownloadForUnknownUnavailableKindWithoutReason(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	installed := 0
	row := update.NativeRelease{
		Feed:            update.Feed{Version: "0.4.0", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe", SHA256: strings.Repeat("a", 64), Size: 2 << 20},
		Tag:             "v0.4.0",
		Platform:        runtime.GOOS,
		Arch:            runtime.GOARCH,
		Format:          "nsis",
		PackageKind:     "full",
		RuntimeIncluded: true,
		UnavailableKind: update.IncompatibilityKind(255),
	}
	tt := ui.NewTester(func(c *ui.Context) {
		UpdateCenter(c, Model{
			ThemeID:          "light",
			Version:          "0.3.0",
			VendorReady:      true,
			Releases:         []update.NativeRelease{row},
			OnInstallRelease: func(string) { installed++ },
		})
	}, 960, 720)
	want := errcopy.SentenceFor(update.IncompatMetadata.ErrCopyCode(), "")
	if !tt.HasText(want) {
		t.Fatalf("missing localized metadata fallback %q for unknown kind in %v", want, tt.Texts())
	}
	_ = tt.Click("Download this version")
	if installed != 0 {
		t.Fatalf("download clicked through unknown UnavailableKind: installed=%d", installed)
	}
}

func TestUpdateCenterRefreshPreservesStagedInstallAction(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	started := 0
	tt := ui.NewTester(func(c *ui.Context) {
		UpdateCenterFooter(c, Model{
			ThemeID:              "light",
			ReleaseRefreshing:    true,
			ReleaseBusy:          false,
			ReleaseStagedTag:     "v0.3.0",
			OnStartStagedRelease: func() { started++ },
			OnCancelRelease:      func() { t.Fatal("staged refresh exposed download cancel button") },
		})
	}, 640, 240)
	if _, ok := tt.Find("Cancel"); ok {
		t.Fatal("staged refresh footer unexpectedly showed Cancel")
	}
	installLabel := releaseText("安装并退出", "Install and quit")
	if runtime.GOOS == "darwin" {
		installLabel = releaseText("打开磁盘映像并退出", "Open disk image and quit")
	}
	if err := tt.Click(installLabel); err != nil {
		t.Fatalf("click %q during refresh: %v", installLabel, err)
	}
	if started != 1 {
		t.Fatalf("started = %d, want 1", started)
	}

	cancelled := 0
	ttIdle := ui.NewTester(func(c *ui.Context) {
		UpdateCenterFooter(c, Model{
			ThemeID:           "light",
			ReleaseRefreshing: true,
			ReleaseBusy:       false,
			OnCancelRefresh:   func() { cancelled++ },
			OnCancelRelease:   func() { t.Fatal("idle refresh exposed download cancel callback") },
		})
	}, 640, 240)
	if err := ttIdle.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel on idle refresh: %v", err)
	}
	if cancelled != 1 {
		t.Fatalf("cancelled = %d, want 1", cancelled)
	}
}

func TestUpdateCenterKeyedFooterButtonsRejectCrossFrameClick(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	cancelSeq1, cancelSeq2, started := 0, 0, 0
	current := Model{
		ThemeID:                "light",
		ReleaseRefreshing:      true,
		ReleaseRefreshSequence: 1,
		OnCancelRefresh:        func() { cancelSeq1++ },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		UpdateCenterFooter(c, current)
	}, 640, 240)
	rect, ok := tt.Find("Cancel")
	if !ok {
		t.Fatal("missing initial Cancel button")
	}
	cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
	tt.Press(cx, cy)
	current = Model{
		ThemeID:                "light",
		ReleaseRefreshing:      true,
		ReleaseRefreshSequence: 2,
		OnCancelRefresh:        func() { cancelSeq2++ },
	}
	tt.Release(cx, cy)
	if cancelSeq1 != 0 || cancelSeq2 != 0 {
		t.Fatalf("cross-sequence click triggered handler: seq1=%d seq2=%d", cancelSeq1, cancelSeq2)
	}

	current = Model{
		ThemeID:                "light",
		ReleaseRefreshing:      true,
		ReleaseRefreshSequence: 3,
		OnCancelRefresh:        func() { cancelSeq1++ },
	}
	tt.Frame()
	rect, ok = tt.Find("Cancel")
	if !ok {
		t.Fatal("missing seq-3 Cancel button")
	}
	cx, cy = rect.X+rect.W/2, rect.Y+rect.H/2
	tt.Press(cx, cy)
	current = Model{
		ThemeID:              "light",
		ReleaseStagedTag:     "v0.3.0",
		OnStartStagedRelease: func() { started++ },
	}
	tt.Release(cx, cy)
	if started != 0 {
		t.Fatalf("cross-action click fired staged Install: started=%d", started)
	}
}

func TestUpdateCenterCatalogErrorRetryRefreshesInsteadOfInstalling(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	for _, tc := range []struct {
		name  string
		model Model
	}{
		{
			name: "failed-lookup",
			model: Model{
				ThemeID:                "light",
				ReleaseError:           "catalog lookup failed",
				ReleasePhase:           "error",
				ReleaseCatalogRetry:    true,
				ReleaseSelectedPackage: "v0.3.0/windows/amd64/full/desktop",
			},
		},
		{
			name: "cancelled-lookup",
			model: Model{
				ThemeID:                "light",
				ReleaseStatus:          "Release lookup cancelled.",
				ReleaseCatalogRetry:    true,
				ReleaseSelectedPackage: "v0.3.0/windows/amd64/full/desktop",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refreshed := 0
			m := tc.model
			m.OnRefreshReleases = func() { refreshed++ }
			m.OnInstallRelease = func(string) { t.Fatal("catalog retry triggered package download instead of refresh") }
			m.OnInstallRuntime = func() { t.Fatal("catalog retry triggered runtime download instead of refresh") }
			tt := ui.NewTester(func(c *ui.Context) {
				UpdateCenterFooter(c, m)
			}, 640, 240)
			if err := tt.Click("Retry"); err != nil {
				t.Fatalf("click Retry on %s: %v", tc.name, err)
			}
			if refreshed != 1 {
				t.Fatalf("%s refreshed = %d, want 1", tc.name, refreshed)
			}
		})
	}
}
