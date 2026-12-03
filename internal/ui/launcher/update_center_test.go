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
	if !tt.HasText("incompatible Host runtime") {
		t.Fatalf("row was not auto-expanded with localized ErrCopyCode reason: %v", tt.Texts())
	}
	if err := tt.Click("Open Releases"); err != nil {
		t.Fatalf("click Open Releases: %v", err)
	}
	if opened != 1 {
		t.Fatalf("opened = %d, want 1", opened)
	}
}
