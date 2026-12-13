package gitwork

import (
	"testing"
	"time"

	desktopgit "whaleisle/internal/desktop/git"
)

func TestControllerPublishedTracksStateChanges(t *testing.T) {
	c := NewController(HostDeps{})
	if got := c.Published(); got.Branch != "" || got.CommitOpen || got.PR.Open {
		t.Fatalf("initial Published = %+v, want zero value", got)
	}

	c.SeedStatus("/repo", &desktopgit.RepositoryStatus{IsRepo: true, Branch: "main", Dirty: true}, time.Now())
	c.SetCommitOpen(true)
	c.SetPROpen(true)

	got := c.Published()
	if got.Branch != "main" || !got.Dirty || !got.CommitOpen || !got.PR.Open {
		t.Fatalf("Published after mutations = %+v", got)
	}

	c.CloseCommitStrip()
	c.ClosePR()
	got = c.Published()
	if got.CommitOpen || got.PR.Open {
		t.Fatalf("Published after close = %+v", got)
	}
}
