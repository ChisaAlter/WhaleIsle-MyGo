//go:build !release

package ui

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func TestAccessTreeHookSetNotifyAndConcurrentToggle(t *testing.T) {
	defer SetAccessTreeHook(nil)
	SetAccessTreeHook(nil)
	if hasAccessTreeHook() {
		t.Fatal("cleared hook still reported active")
	}

	tree := &platform.AccessTree{
		Nodes: []platform.AccessNode{
			{
				ID:     7,
				Parent: -1,
				Role:   platform.AccessRole(RoleButton),
				Label:  "Open sidebar",
				Bounds: platform.RectF{X: 10, Y: 20, W: 30, H: 40},
			},
		},
	}

	var got []AccessNodeInfo
	SetAccessTreeHook(func(nodes []AccessNodeInfo) {
		got = append([]AccessNodeInfo(nil), nodes...)
	})
	if !hasAccessTreeHook() {
		t.Fatal("registered hook not reported active")
	}
	notifyAccessTreeHook(tree)
	if len(got) != 1 || got[0].ID != 7 || got[0].Parent != -1 || got[0].Role != int(RoleButton) || got[0].Label != "Open sidebar" || got[0].X != 10 || got[0].Y != 20 || got[0].W != 30 || got[0].H != 40 {
		t.Fatalf("unexpected converted AccessNodeInfo: %+v", got)
	}

	// Concurrent set/clear and notify must neither race nor panic.
	var invoked atomic.Int64
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				SetAccessTreeHook(func(nodes []AccessNodeInfo) {
					if len(nodes) == 1 {
						invoked.Add(1)
					}
				})
				SetAccessTreeHook(nil)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 500 {
			_ = hasAccessTreeHook()
			notifyAccessTreeHook(tree)
		}
		close(stop)
	}()
	wg.Wait()
	SetAccessTreeHook(nil)
	if hasAccessTreeHook() {
		t.Fatal("hook remained active after final clear")
	}
}
