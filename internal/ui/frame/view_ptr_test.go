package frame

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
)

func TestViewPtrReusedModelDoesNotRewrapPreviewCallbacks(t *testing.T) {
	store := session.New()
	layout := DefaultLayout()
	draft := ""
	rightTab := "files"

	previewCalls := 0
	presentationCalls := 0
	trailingCalls := 0
	var capturedPreview func(string) error

	m := Model{
		Store:        store,
		Sizes:        &layout,
		Draft:        &draft,
		RightPaneTab: &rightTab,
		ThemeID:      "deepseek.light",
		OnPreviewDeliverable: func(path string) error {
			previewCalls++
			return nil
		},
		OnPreviewDeliverablePresentation: func(path, mode string) error {
			presentationCalls++
			return nil
		},
	}
	m.WorkspaceTrailing = func(c *ui.Context, _ string, _ bool) {
		trailingCalls++
		capturedPreview = m.OnPreviewDeliverable
	}

	renderPasses := 0
	tt := ui.NewTester(func(c *ui.Context) {
		renderPasses++
		ViewPtr(c, &m)
	}, 1280, 800)

	const frames = 5
	for i := 0; i < frames; i++ {
		tt.Frame()
	}

	if trailingCalls != renderPasses {
		t.Fatalf("WorkspaceTrailing called %d times across %d render passes, want %d (must not recursively wrap)", trailingCalls, renderPasses, renderPasses)
	}
	if capturedPreview == nil {
		t.Fatal("expected wrapped OnPreviewDeliverable during ViewPtr frame")
	}
	if err := capturedPreview("report.md"); err != nil {
		t.Fatalf("captured OnPreviewDeliverable failed: %v", err)
	}
	if previewCalls != 1 {
		t.Fatalf("OnPreviewDeliverable called %d times on single invocation after %d frames, want 1", previewCalls, frames)
	}

	// Caller-owned callbacks on the reused *Model must remain unwrapped after ViewPtr returns.
	if err := m.OnPreviewDeliverable("direct.md"); err != nil {
		t.Fatalf("direct OnPreviewDeliverable failed: %v", err)
	}
	if previewCalls != 2 {
		t.Fatalf("direct OnPreviewDeliverable called %d total times, want 2", previewCalls)
	}
	if err := m.OnPreviewDeliverablePresentation("direct.md", "dock"); err != nil {
		t.Fatalf("direct OnPreviewDeliverablePresentation failed: %v", err)
	}
	if presentationCalls != 1 {
		t.Fatalf("OnPreviewDeliverablePresentation called %d times, want 1", presentationCalls)
	}
}

func TestViewPtrNavigationAdapterRebindsOnStoreAndSizesChange(t *testing.T) {
	storeA := session.New()
	storeB := session.New()
	sizesA := DefaultLayout()
	sizesB := DefaultLayout()
	draft := ""
	rightTab := "files"

	m := Model{
		Store:        storeA,
		Sizes:        &sizesA,
		Draft:        &draft,
		RightPaneTab: &rightTab,
		ThemeID:      "deepseek.light",
	}

	var adapter *navigationAdapter
	tt := ui.NewTester(func(c *ui.Context) {
		ViewPtr(c, &m)
		adapter = ui.Local(c.Root(), "frame-navigation-adapter", func() navigationAdapter { return navigationAdapter{} })
	}, 1280, 800)

	tt.Frame()
	if adapter == nil {
		t.Fatal("expected retained navigationAdapter")
	}
	if adapter.store != storeA || adapter.sizes != &sizesA {
		t.Fatalf("initial adapter bound to (%p, %p), want (%p, %p)", adapter.store, adapter.sizes, storeA, &sizesA)
	}

	// Verify initial callbacks target storeA and sizesA.
	collapsedABefore := sizesA.sidebarCollapsed()
	collapsedBBefore := sizesB.sidebarCollapsed()
	adapter.sidebar.OnToggle()
	if sizesA.sidebarCollapsed() == collapsedABefore {
		t.Fatal("expected OnToggle to update sizesA")
	}
	if sizesB.sidebarCollapsed() != collapsedBBefore {
		t.Fatal("expected sizesB to remain unchanged while bound to sizesA")
	}
	adapter.sidebar.OnSelect("sess-a")
	if got := storeA.SelectedSessionID(); got != "sess-a" {
		t.Fatalf("storeA SelectedSessionID = %q, want %q", got, "sess-a")
	}
	if got := storeB.SelectedSessionID(); got != "" {
		t.Fatalf("storeB SelectedSessionID = %q, want empty", got)
	}

	// Swap both Store and Sizes on the reused *Model and re-render.
	m.Store = storeB
	m.Sizes = &sizesB
	tt.Frame()
	if adapter.store != storeB || adapter.sizes != &sizesB {
		t.Fatalf("rebound adapter has (%p, %p), want (%p, %p)", adapter.store, adapter.sizes, storeB, &sizesB)
	}

	collapsedAAfterSwap := sizesA.sidebarCollapsed()
	collapsedBAfterSwap := sizesB.sidebarCollapsed()
	adapter.sidebar.OnToggle()
	if sizesB.sidebarCollapsed() == collapsedBAfterSwap {
		t.Fatal("expected OnToggle after rebind to update sizesB")
	}
	if sizesA.sidebarCollapsed() != collapsedAAfterSwap {
		t.Fatal("expected retired sizesA to remain unchanged after rebind")
	}
	adapter.sidebar.OnSelect("sess-b")
	if got := storeB.SelectedSessionID(); got != "sess-b" {
		t.Fatalf("storeB SelectedSessionID = %q, want %q", got, "sess-b")
	}
	if got := storeA.SelectedSessionID(); got != "sess-a" {
		t.Fatalf("retired storeA SelectedSessionID changed to %q, want %q", got, "sess-a")
	}

	// Dynamic per-frame callback overrides must take effect without changing Store/Sizes.
	var selectedOverride string
	m.OnSelectSession = func(id string) {
		selectedOverride = id
	}
	tt.Frame()
	adapter.sidebar.OnSelect("sess-override")
	if selectedOverride != "sess-override" {
		t.Fatalf("OnSelectSession override got %q, want %q", selectedOverride, "sess-override")
	}
}

func TestNavigationShellPtrNilModelStillRendersContent(t *testing.T) {
	called := false
	tt := ui.NewTester(func(c *ui.Context) {
		NavigationShellPtr(c, nil, func() {
			called = true
		})
	}, 1280, 800)
	tt.Frame()
	if !called {
		t.Fatal("expected NavigationShellPtr with nil model to render content")
	}
}
