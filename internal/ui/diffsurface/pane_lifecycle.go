package diffsurface

import "whaleisle/internal/desktop/git"

// CopyPanePresentation intentionally excludes commit/remote drafts, reviewed
// operations, progress pointers and async request ownership.
func (w *Workbench) CopyPanePresentation() Workbench {
	if w == nil {
		return Workbench{AgainstHEAD: true}
	}
	copy := Workbench{Root: w.Root, BaseRef: w.BaseRef, CommitRef: w.CommitRef, CommitShortHash: w.CommitShortHash, StashRef: w.StashRef, Staged: w.Staged, AgainstHEAD: w.AgainstHEAD, Loaded: w.Loaded, Repository: w.Repository, Changes: append([]git.Change(nil), w.Changes...), Branches: append([]git.Branch(nil), w.Branches...)}
	copy.View.Split, copy.View.Wrap = w.View.Split, w.View.Wrap
	return copy
}

// RetireLocalWorkspace detaches local read/review ownership without waiting on
// background work. An already-started local write may finish, but its result
// never refreshes a remote or unverified workspace.
func (w *Workbench) RetireLocalWorkspace() {
	if w == nil {
		return
	}
	if w.Root != "" {
		w.resetStateForRoot("", nil)
	}
	finishGitOperation(Model{Workbench: w})
	w.Progress = nil
}

func (w *Workbench) ClosePane() {
	if w == nil {
		return
	}
	var wait []<-chan struct{}
	addWait := func(ch <-chan struct{}) {
		if ch != nil {
			wait = append(wait, ch)
		}
	}
	if w.branchesRequest != nil {
		addWait(w.branchesRequest.exited)
	}
	if w.stashListRequest != nil {
		addWait(w.stashListRequest.exited)
	}
	if w.historyRequest != nil {
		addWait(w.historyRequest.exited)
	}
	if w.commitDetailRequest != nil {
		addWait(w.commitDetailRequest.exited)
	}
	if w.repositoryStatusRequest != nil {
		addWait(w.repositoryStatusRequest.exited)
	}
	if w.comparison != nil {
		addWait(w.comparison.exited)
	}
	if w.hunkReview != nil {
		addWait(w.hunkReview.task.Done())
	}
	if w.hunkDiscard != nil {
		addWait(w.hunkDiscard.task.Done())
	}
	if w.Commit != nil {
		if w.Commit.Task != nil {
			addWait(w.Commit.Task.exited)
		}
		if w.Commit.headMessageTask != nil {
			addWait(w.Commit.headMessageTask.exited)
		}
	}
	if w.Remote != nil {
		if w.Remote.Task != nil {
			addWait(w.Remote.Task.exited)
		}
		if w.Remote.Generation != nil {
			addWait(w.Remote.Generation.exited)
		}
	}
	w.cancelHunkReview()
	w.cancelHunkDiscard()
	w.cancelBranchList()
	w.cancelStashList()
	w.cancelCommitHistory()
	w.cancelCommitDetail()
	w.cancelRepositoryStatus()
	w.CancelComparison()
	w.cancelCommitPreparation()
	w.cancelRemotePreparation()
	if w.loader != nil {
		w.loader.close()
	}
	for _, ch := range wait {
		<-ch
	}
}
