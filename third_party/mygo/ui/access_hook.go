//go:build !release

package ui

import (
	"sync/atomic"

	"github.com/egoist/mygo/internal/platform"
)

var accessTreeHook atomic.Pointer[func([]AccessNodeInfo)]

// SetAccessTreeHook registers or clears an in-process observer for the
// accessibility tree of every frame after zoom, before the surface forwards it
// to assistive technology. It is safe for concurrent use by acceptance drivers
// and is stripped to a no-op in release builds.
func SetAccessTreeHook(fn func([]AccessNodeInfo)) {
	if fn == nil {
		accessTreeHook.Store(nil)
		return
	}
	accessTreeHook.Store(&fn)
}

func hasAccessTreeHook() bool {
	return accessTreeHook.Load() != nil
}

func notifyAccessTreeHook(tree *platform.AccessTree) {
	p := accessTreeHook.Load()
	if p == nil || *p == nil {
		return
	}
	(*p)(accessTreeInfos(tree))
}

func accessTreeInfos(tree *platform.AccessTree) []AccessNodeInfo {
	if tree == nil {
		return nil
	}
	out := make([]AccessNodeInfo, len(tree.Nodes))
	for i, n := range tree.Nodes {
		out[i] = AccessNodeInfo{
			ID: n.ID, Parent: n.Parent, Role: int(n.Role), Label: n.Label,
			X: n.Bounds.X, Y: n.Bounds.Y, W: n.Bounds.W, H: n.Bounds.H,
		}
	}
	return out
}
