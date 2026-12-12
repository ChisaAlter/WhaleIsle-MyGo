//go:build !windows && !unix

package launcherctl

// ClaimDesktopProfile returns a no-op releaser on non-Windows, non-Unix hosts.
func ClaimDesktopProfile() (func(), error) { return func() {}, nil }

// ClaimDesktopProfileAt returns a no-op releaser on non-Windows, non-Unix hosts.
func ClaimDesktopProfileAt(string) (func(), error) { return func() {}, nil }
