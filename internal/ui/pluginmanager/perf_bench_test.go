package pluginmanager

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/media"
	manager "whaleisle/internal/pluginmanager"
)

func perfPluginManagerModel(t testing.TB, tab string) (*media.Service, Model) {
	t.Helper()
	f := newReviewFixture()
	for i := 0; i < 8; i++ {
		f.bundles = append(f.bundles, manager.Bundle{
			Name: "fixture-bundle-" + string(rune('a'+i)), Version: "1.2.0", Availability: "profile",
			Installed: true, Removable: true, Enabled: i%2 == 0,
			Official:    i < 4,
			Description: "Bundle description for benchmarking",
			Meta:        &manager.Meta{Title: manager.Text(`"Plugin Bundle"`), Icon: builtInArtwork("default")},
		})
	}
	ctrl := manager.New()
	ctrl.Attach(f, nil)
	if err := ctrl.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	owner := ctrl.Snapshot().Value.Owner
	if err := ctrl.LoadIndexes(context.Background(), owner); err != nil {
		t.Fatal(err)
	}
	svc := media.Init(media.Config{Workers: -1})
	t.Cleanup(func() { media.Init(media.Config{}) })
	m := Model{
		Media:      svc.NewOwner(nil, nil),
		Controller: ctrl,
		Contributions: []Contribution{
			{Kind: "item", Key: "shell", Title: "Shell", Summary: "Run commands", Order: 1},
			{Kind: "item", Key: "agent-loop", Title: "Agent loop", Summary: "Loop", Order: 2},
			{Kind: "item", Key: "subagent", Title: "Subagent", Summary: "Delegate", Order: 3},
			{Kind: "item", Key: "web-search", Title: "Web search", Summary: "Search web", Order: 4},
		},
	}
	if tab == "discover" {
		ctrl.Actions(owner).SelectTab("discover")
	}
	return svc, m
}

func BenchmarkPluginManagerRebuildInstalled(b *testing.B) {
	svc, m := perfPluginManagerModel(b, "installed")
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { View(c, m) })
	}, 1200, 900)
	svc.RunPending()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			m.OnOpenURL = nil
		} else {
			m.OnOpenURL = func(string) {}
		}
		tt.Frame()
	}
}

func BenchmarkPluginManagerSteadyInstalled(b *testing.B) {
	svc, m := perfPluginManagerModel(b, "installed")
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { View(c, m) })
	}, 1200, 900)
	svc.RunPending()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkPluginManagerDiscoverRebuild(b *testing.B) {
	svc, m := perfPluginManagerModel(b, "discover")
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { View(c, m) })
	}, 1200, 900)
	svc.RunPending()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			m.OnOpenURL = nil
		} else {
			m.OnOpenURL = func(string) {}
		}
		tt.Frame()
	}
}
