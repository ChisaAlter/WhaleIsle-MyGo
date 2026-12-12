package browserpreview

import (
	"context"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/localservers"
	"whaleisle/internal/ui/i18n"
)

func TestDiscoveryRejectsReplacedWorkspaceAndKeepsDraft(t *testing.T) {
	owner := WorkspaceOwner{Authority: "desktop", Cwd: "/one", SessionID: "session", Ready: true}
	b := NewController(nil)
	b.SetWorkspaceOwner(func() WorkspaceOwner { return owner })
	scope, _ := b.browserWorkspace()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := &localDiscovery{cancel: cancel, workspace: scope.key}
	b.discovery = request
	tab := &Tab{Draft: "https://existing.example/path", workspace: scope, toolsExpanded: true}
	b.Tabs = []*Tab{tab}
	if _, live := b.localDiscoveryOwner(tab, request); !live {
		t.Fatal("current tab should own its discovery controls")
	}
	found := localservers.Discovery{Servers: []localservers.Server{{URL: "http://127.0.0.1:3000", Port: 3000}}}
	if !b.applyLocalServers(ctx, request, found) || len(request.servers) != 1 || !request.checked {
		t.Fatal("current discovery rejected")
	}
	if b.current().Draft != "https://existing.example/path" {
		t.Fatal("discovery changed current URL")
	}
	tab.toolsExpanded = false
	if _, live := b.localDiscoveryOwner(tab, request); live {
		t.Fatal("hidden strip still accepted discover or open actions")
	}
	tab.toolsExpanded = true
	owner.Cwd = "/two"
	if _, live := b.localDiscoveryOwner(tab, request); live {
		t.Fatal("stale discovery affordance could operate in a new workspace")
	}
	if b.applyLocalServers(ctx, request, found) {
		t.Fatal("accepted previous workspace discovery")
	}
	b.stopLocalDiscovery()
	if b.discovery != nil || ctx.Err() == nil {
		t.Fatal("hide/close must cancel and clear discovery")
	}
	if b.applyLocalServers(ctx, request, found) {
		t.Fatal("accepted stopped discovery")
	}
}

func TestLocalServerDockNarrowKeyboardTabScrollsOffscreenPortsIntoView(t *testing.T) {
	prior := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prior) })
	i18n.SetLocale(i18n.LocaleZH)

	servers := make([]localservers.Server, 0, 14)
	for i := 0; i < 14; i++ {
		port := 3000 + i
		servers = append(servers, localservers.Server{
			Port: port,
			URL:  fmt.Sprintf("http://127.0.0.1:%d", port),
		})
	}
	request := &localDiscovery{checked: true, servers: servers}
	var opened []string
	const width = 220

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			localServerDock(c, request, true, nil, func(server localservers.Server) {
				opened = append(opened, server.URL)
			})
		})
	}, width, 78)

	target := servers[len(servers)-1]
	targetLabel := browserChromeLabel("打开本机服务 ", "Open local service ") + target.URL
	before, ok := tt.Find(targetLabel)
	if !ok {
		t.Fatalf("missing target port chip %q", targetLabel)
	}
	if before.X+before.W <= float32(width) {
		t.Fatalf("expected last of %d chips to start offscreen in %d DIP dock, got rect %+v", len(servers), width, before)
	}

	// Tab through all 14 port chips until the last chip takes focus and scrolls into view.
	reached := false
	for step := 0; step < len(servers)+4; step++ {
		tt.Key(0, ui.KeyTab)
		if tt.Focused(targetLabel) {
			reached = true
			break
		}
	}
	if !reached {
		t.Fatalf("Tab never reached target port chip %q", targetLabel)
	}

	after, ok := tt.Find(targetLabel)
	if !ok {
		t.Fatalf("target port chip disappeared after Tab")
	}
	if after.X >= before.X {
		t.Fatalf("horizontal scroll did not advance on keyboard focus: before=%+v after=%+v", before, after)
	}
	if after.X < 0 || after.X+after.W > float32(width)+1 {
		t.Fatalf("focused port chip not scrolled into %d DIP viewport: rect=%+v", width, after)
	}

	tt.Key(0, ui.KeyEnter)
	if len(opened) != 1 || opened[0] != target.URL {
		t.Fatalf("activating focused scrolled chip opened %v, want [%s]", opened, target.URL)
	}
}
