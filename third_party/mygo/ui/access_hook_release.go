//go:build release

package ui

import "github.com/egoist/mygo/internal/platform"

// SetAccessTreeHook is a no-op in release builds.
func SetAccessTreeHook(func([]AccessNodeInfo)) {}

func hasAccessTreeHook() bool { return false }

func notifyAccessTreeHook(*platform.AccessTree) {}
