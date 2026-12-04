package session

import "testing"

func TestFrameSnapshotOwnerMatchIsImmutableAndNilSafe(t *testing.T) {
	first, second := New(), New()
	var absent *FrameSnapshot
	if absent.BelongsTo(first) {
		t.Fatal("nil pass matched a Store")
	}
	pass := first.BeginFrame()
	if !pass.BelongsTo(first) || pass.BelongsTo(second) || pass.BelongsTo(nil) {
		t.Fatal("pass owner match was not exact")
	}
	first.Select("current")
	if !pass.BelongsTo(first) {
		t.Fatal("selection changed immutable pass owner")
	}
	pass.EndFrame()
	if !pass.BelongsTo(first) {
		t.Fatal("ending pass changed its Store identity")
	}
}

func TestFrameSnapshotKeepsAndReleasesClaimAcrossStateOnlyRevision(t *testing.T) {
	s := benchmarkStore(4)
	first := s.BeginFrame()
	second := s.BeginFrame()
	defer second.EndFrame()

	// Populate a cached message projection and let first claim it.
	_ = first.View()
	s.mu.Lock()
	claimed := s.viewCacheFrameClaimed
	owner := s.viewCacheClaimOwner
	s.mu.Unlock()
	if !claimed || owner != first {
		t.Fatalf("first handle did not claim cache: claimed=%v owner=%v", claimed, owner)
	}

	// Trigger a state-only revision without invalidating message arrays, then re-read on first.
	s.SetLastAction("status updated")
	if v := first.View(); v.LastAction != "status updated" {
		t.Fatalf("expected updated LastAction, got %q", v.LastAction)
	}
	first.EndFrame()

	// Claim must now be released so a second handle can claim the cached projection cleanly.
	_ = second.View()
	s.mu.Lock()
	claimedAfter := s.viewCacheFrameClaimed
	ownerAfter := s.viewCacheClaimOwner
	s.mu.Unlock()
	if !claimedAfter || ownerAfter != second {
		t.Fatalf("claim stranded after EndFrame: claimed=%v owner=%v", claimedAfter, ownerAfter)
	}
}
