package webview

import (
	"testing"

	"github.com/egoist/mygo"
	"whaleisle/internal/desktop/pluginslots"
	"whaleisle/internal/product"
)

func TestValidateHTTPURL(t *testing.T) {
	if err := validateHTTPURL("http://127.0.0.1/"); err != nil {
		t.Fatal(err)
	}
	if err := validateHTTPURL("file:///tmp"); err == nil {
		t.Fatal("expected reject")
	}
}

func TestURLOrigin(t *testing.T) {
	if got := urlOrigin("http://127.0.0.1:3080/path"); got != "http://127.0.0.1:3080" {
		t.Fatalf("got %q", got)
	}
}

// TestWindowTitleIsNeverEmpty covers the caption a hosted page window carries: a
// caller that names no page still gets this product's name, so the taskbar and
// Alt-Tab list never show a blank entry.
func TestWindowTitleIsNeverEmpty(t *testing.T) {
	for _, title := range []string{"", "   ", "\t"} {
		if got := windowTitle(title); got != product.Name {
			t.Fatalf("windowTitle(%q) = %q, want %q", title, got, product.Name)
		}
	}
	if got := windowTitle("  文档  "); got != "文档" {
		t.Fatalf("windowTitle trimmed to %q", got)
	}
}

func stubDestroyHostWindow(t *testing.T) *int {
	t.Helper()
	prev := destroyHostWindow
	destroyed := 0
	destroyHostWindow = func(win *mygo.Window) {
		if win != nil {
			destroyed++
		}
	}
	t.Cleanup(func() { destroyHostWindow = prev })
	return &destroyed
}

func TestBrowserProfileCloseAndClosedTearDownHostImmediately(t *testing.T) {
	for _, tc := range []struct {
		name    string
		trigger func(h *Host)
	}{
		{
			name: "OnClose",
			trigger: func(h *Host) {
				var ev mygo.CloseEvent
				h.handleChildClose(&ev)
			},
		},
		{
			name: "OnClosed",
			trigger: func(h *Host) {
				h.handleChildClosed()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			destroyed := stubDestroyHostWindow(t)
			var offMove, offResize, offShow, offHide, closedCallbacks int
			h := &Host{
				browserProfile: true,
				win:            &mygo.Window{},
				offMove:        func() { offMove++ },
				offResize:      func() { offResize++ },
				offParentShow:  func() { offShow++ },
				offParentHide:  func() { offHide++ },
				onClosed:       func() { closedCallbacks++ },
			}
			if !h.Alive() {
				t.Fatal("expected BrowserProfile host to start alive")
			}

			tc.trigger(h)

			if h.Alive() {
				t.Fatalf("%s left BrowserProfile host alive", tc.name)
			}
			if *destroyed != 1 {
				t.Fatalf("expected child window destroy count 1, got %d", *destroyed)
			}
			if offMove != 1 || offResize != 1 || offShow != 1 || offHide != 1 {
				t.Fatalf("parent listeners not cleared: move=%d resize=%d show=%d hide=%d", offMove, offResize, offShow, offHide)
			}
			if closedCallbacks != 1 {
				t.Fatalf("expected onClosed callback once, got %d", closedCallbacks)
			}
			// Subsequent teardown is idempotent and does not double-destroy.
			h.handleChildClosed()
			if *destroyed != 1 || closedCallbacks != 1 {
				t.Fatalf("repeated close should be idempotent: destroyed=%d closed=%d", *destroyed, closedCallbacks)
			}
		})
	}
}

func TestRenderProcessGoneClosesBrowserProfileAndGatewayHosts(t *testing.T) {
	for _, tc := range []struct {
		name           string
		browserProfile bool
		withGateway    bool
	}{
		{name: "BrowserProfile", browserProfile: true},
		{name: "Gateway", withGateway: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			destroyed := stubDestroyHostWindow(t)
			var offMove, offResize, offShow, offHide, failures int
			var gw *pluginslots.Gateway
			if tc.withGateway {
				var err error
				gw, err = pluginslots.NewGateway("http://127.0.0.1:18080", "session=test")
				if err != nil {
					t.Fatalf("NewGateway failed: %v", err)
				}
			}
			h := &Host{
				browserProfile: tc.browserProfile,
				gateway:        gw,
				win:            &mygo.Window{},
				offMove:        func() { offMove++ },
				offResize:      func() { offResize++ },
				offParentShow:  func() { offShow++ },
				offParentHide:  func() { offHide++ },
				failure:        func(PageFailure) { failures++ },
			}

			h.handleRenderProcessGone("crashed")

			if h.Alive() {
				t.Fatalf("OnRenderProcessGone left %s host alive", tc.name)
			}
			if *destroyed != 1 {
				t.Fatalf("expected child window destroy count 1 for %s, got %d", tc.name, *destroyed)
			}
			if offMove != 1 || offResize != 1 || offShow != 1 || offHide != 1 {
				t.Fatalf("parent listeners not cleared for %s: move=%d resize=%d show=%d hide=%d", tc.name, offMove, offResize, offShow, offHide)
			}
			if failures != 1 {
				t.Fatalf("expected 1 failure report for %s, got %d", tc.name, failures)
			}
			if got := h.State().Error; got != "Page process exited: crashed" {
				t.Fatalf("unexpected error state for %s: %q", tc.name, got)
			}
		})
	}
}
