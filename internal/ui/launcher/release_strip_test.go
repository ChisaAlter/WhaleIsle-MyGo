package launcher

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The failed-download state renders its controls inside the same install-card
// slot as the idle CTA, and 清除 dismisses back to that CTA without touching
// any other state.
func TestReleaseStripDismissRestoresIdleSlot(t *testing.T) {
	dismissed := false
	m := func() Model {
		return Model{
			ThemeID: "light", Version: "dev",
			// ReleaseStatus + ReleaseError reproduce the visible strip state
			// observed on a failed desktop install.
			ReleaseStatus:    "Downloading and verifying the installer…",
			ReleaseError:     "no compatible native package for this selection; a full runtime package is required when Host is missing",
			OnDismissRelease: func() { dismissed = true },
			OnInstallRuntime: func() {},
		}
	}
	tt := ui.NewTester(func(c *ui.Context) { UpdateCenter(c, m()) }, 1025, 703)
	if err := tt.Click(releaseText("清除", "Dismiss")); err != nil {
		t.Fatal(err)
	}
	if !dismissed {
		t.Fatal("dismiss callback not consumed")
	}
}

// A long error message must stay inside the stage column: buttons remain
// findable at the supported widths.
func TestReleaseStripLongErrorDoesNotWiden(t *testing.T) {
	longErr := "download failed: read tcp 192.0.2.1:443->198.51.100.7:51322: wsarecv: an existing connection was forcibly closed by the remote host while reading https://objects.example.invalid/release.tar.gz segment 4123 of 9000"
	m := func() Model {
		return Model{
			ThemeID: "light", Version: "dev",
			ReleaseError:           longErr,
			OnDismissRelease:       func() {},
			OnInstallRuntime:       func() {},
			ReleaseSelectedPackage: "",
		}
	}
	for _, size := range [][2]int{{1025, 703}, {760, 540}, {560, 420}} {
		tt := ui.NewTester(func(c *ui.Context) { UpdateCenter(c, m()) }, size[0], size[1])
		if !tt.HasText(releaseText("清除", "Dismiss")) {
			t.Fatalf("dismiss control not reachable at %dx%d", size[0], size[1])
		}
		if !tt.HasText(releaseText("重试", "Retry")) {
			t.Fatalf("retry control not reachable at %dx%d", size[0], size[1])
		}
	}
}

// Controls without a callback must not render as dead UI.
func TestUnwiredControlsDoNotRender(t *testing.T) {
	base := func() Model {
		return Model{ThemeID: "light", Version: "dev"}
	}
	dead := ui.NewTester(func(c *ui.Context) { UpdateCenter(c, base()) }, 1025, 703)
	if dead.HasText(releaseText("有新版本时在后台自动下载", "Download new versions automatically in the background")) {
		t.Fatal("auto-download checkbox rendered without OnSetAutoDownload")
	}

	m := base()
	m.OnSetAutoDownload = func(bool) {}
	wired := ui.NewTester(func(c *ui.Context) { UpdateCenter(c, m) }, 1025, 703)
	if !wired.HasText(releaseText("有新版本时在后台自动下载", "Download new versions automatically in the background")) {
		t.Fatal("auto-download checkbox missing when OnSetAutoDownload wired")
	}
}

func TestReleaseStripSuppressesRetryOnIncompatibleAndCurrent(t *testing.T) {
	for _, phase := range []string{"incompatible", "current"} {
		dismissed := false
		m := Model{
			ThemeID:                "light",
			Version:                "0.3.0",
			ReleasePhase:           phase,
			ReleaseStatus:          "Status without error",
			ReleaseSelectedPackage: "v0.4.0/windows/amd64/full/runtime",
			OnInstallRelease:       func(string) {},
			OnInstallRuntime:       func() {},
			OnDismissRelease:       func() { dismissed = true },
		}
		tt := ui.NewTester(func(c *ui.Context) { UpdateCenter(c, m) }, 960, 720)
		if tt.HasText(releaseText("重试", "Retry")) {
			t.Fatalf("phase %q unexpectedly rendered Retry button", phase)
		}
		if err := tt.Click(releaseText("清除", "Dismiss")); err != nil {
			t.Fatalf("phase %q dismiss click: %v", phase, err)
		}
		if !dismissed {
			t.Fatalf("phase %q dismiss callback not invoked", phase)
		}
	}
}
