//go:build !windows

package pluginmanager

import "io/fs"

// Do not present a local-only read on a platform whose profile/share
// volume boundary this implementation cannot verify.
func readmeLocalVolume(string) string         { return "" }
func isReadmePlainDirectory(fs.FileInfo) bool { return false }
