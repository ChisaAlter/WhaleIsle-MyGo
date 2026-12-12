package browserpreview

import (
	"context"
	"testing"

	"whaleisle/internal/desktop/localservers"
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
