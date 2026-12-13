//go:build windows

package launcherctl

import (
	"fmt"

	"whaleisle/internal/credentials"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
)

// ClaimDesktopProfile acquires Chromium's Windows lockfile strictly inside the
// profile root so only one desktop instance can own the data directory.
func ClaimDesktopProfile() (func(), error) {
	if paths.IsolatedDesktopRun() {
		canonDir, root, _, ok := paths.BoundIsolatedUserData()
		if !ok || root == nil {
			return nil, fmt.Errorf("isolated desktop profile must be prepared and bound before claiming")
		}
		release, err := credentials.ClaimDesktopProfileWriterInRoot(root, canonDir, "")
		if err != nil {
			return nil, wrapDesktopProfileClaimError(err)
		}
		return release, nil
	}
	return ClaimDesktopProfileAt(paths.UserDataDir())
}

// ClaimDesktopProfileAt exclusively locks <profile>/lockfile without truncating it.
func ClaimDesktopProfileAt(profile string) (func(), error) {
	release, err := credentials.ClaimDesktopProfileWriter(profile)
	if err != nil {
		return nil, wrapDesktopProfileClaimError(err)
	}
	return release, nil
}

func wrapDesktopProfileClaimError(err error) error {
	msg := "此共享数据目录正由另一个鲸屿 MyGo / 鲸屿桌面占用，或无法取得独占访问。请先关闭其他桌面实例，或使用独立数据目录。"
	if i18n.Locale() == i18n.LocaleEN {
		msg = "This shared profile is in use by another Whale Isle MyGo / Whale Isle desktop, or exclusive access is unavailable. Close the other desktop or choose an independent data directory."
	}
	return fmt.Errorf("%s: %w", msg, err)
}
