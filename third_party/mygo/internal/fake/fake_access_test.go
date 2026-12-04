package fake

import (
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func TestSurfaceUpdateAccessibilityClonesMutableBuffers(t *testing.T) {
	s := &Surface{}
	tree := &platform.AccessTree{
		Nodes: []platform.AccessNode{
			{ID: 1, Parent: -1, Role: platform.RoleButton, Label: "First"},
		},
		Focus:         1,
		Announcements: []string{"Ready"},
		Seq:           1,
		Delta: &platform.AccessDelta{
			Base:    0,
			Changed: []int{0},
		},
	}

	s.UpdateAccessibility(tree)
	saved, count := s.Accessibility()
	if count != 1 || saved == nil {
		t.Fatalf("unexpected accessibility state: saved=%v count=%d", saved, count)
	}

	// Simulate engine double-buffered slot reuse mutating caller slices in place.
	tree.Nodes[0].Label = "Reused"
	tree.Announcements[0] = "Mutated"
	tree.Delta.Changed[0] = 99

	if saved.Nodes[0].Label != "First" {
		t.Fatalf("fake surface aliased Nodes slice: got %q", saved.Nodes[0].Label)
	}
	if saved.Announcements[0] != "Ready" {
		t.Fatalf("fake surface aliased Announcements slice: got %q", saved.Announcements[0])
	}
	if saved.Delta == nil || saved.Delta.Changed[0] != 0 {
		t.Fatalf("fake surface aliased Delta.Changed slice: %+v", saved.Delta)
	}
}
