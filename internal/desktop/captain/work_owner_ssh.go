package captain

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/paths"
)

// Owner actions for ssh executions: the same rules as the local carrier
// (inspect facts, merge CAS + no-ff + conflict abort, discard root guard)
// executed over SSH in the remote repo/worktree. Nothing is ever pushed.

// sshExecFactoryFor builds the default machine connector for owner actions.
// Tests inject their own through SetSSHExecFactory.
func (s *Service) sshExecutor(ctx context.Context, machine SSHMachine) (SSHExecutor, error) {
	s.mu.Lock()
	factory := s.sshExecFactory
	userData := s.userData
	s.mu.Unlock()
	if factory != nil {
		return factory(ctx, machine)
	}
	connector := machineConnector{
		remoteRoot:     filepath.Join(paths.DshHome(), "remote-workspaces"),
		knownHostsFile: sshremote.KnownHostsPath(userData),
	}
	return connector.executor(ctx, machine)
}

// SetSSHExecFactory overrides how owner actions reach ssh machines (tests).
func (s *Service) SetSSHExecFactory(factory func(ctx context.Context, machine SSHMachine) (SSHExecutor, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sshExecFactory = factory
}

// inspectWorkSSH collects the merge-review facts of one ssh execution over
// remote git, mirroring InspectWork's layout.
func (s *Service) inspectWorkSSH(ctx context.Context, x *Execution) (*WorkInspection, error) {
	ex, err := s.sshExecutor(ctx, *x.SSH)
	if err != nil {
		return nil, err
	}
	defer ex.Close()
	repo := x.SSH.RemoteRepo
	wt := x.RemoteWT
	out := &WorkInspection{
		RepoRoot:     repo,
		WorktreePath: wt,
		BaseRef:      x.Spec.BaseRef,
		Isolated:     wt != "",
	}
	if out.Isolated {
		out.Branch = branchOfExecution(x)
	}
	if head, headErr := sshRevParse(ctx, ex, repo, "HEAD"); headErr == nil {
		out.TargetOid = head
	} else if IsTransportError(headErr) {
		return nil, headErr
	}
	if clean, cleanErr := sshStatusPorcelain(ctx, ex, repo); cleanErr == nil {
		out.RepoClean = clean
	} else if IsTransportError(cleanErr) {
		return nil, cleanErr
	}
	if branch, branchErr := sshCurrentBranch(ctx, ex, repo); branchErr == nil {
		out.TargetBranch = branch
	}
	if wt != "" {
		if head, headErr := sshRevParse(ctx, ex, wt, "HEAD"); headErr == nil {
			out.CandidateOid = head
			if tree, treeErr := sshTreeOf(ctx, ex, repo, head); treeErr == nil {
				out.TreeOid = tree
			}
		} else if IsTransportError(headErr) {
			return nil, headErr
		}
		if clean, cleanErr := sshStatusPorcelain(ctx, ex, wt); cleanErr == nil {
			out.WorktreeDirty = !clean
		}
	}
	base := ""
	if x.Receipt != nil && x.Receipt.Worktree != nil && x.Receipt.Worktree.BaseSHA != "" {
		base = x.Receipt.Worktree.BaseSHA
	} else if trimmed := strings.TrimSpace(x.Spec.BaseRef); trimmed != "" && trimmed != "HEAD" {
		base = trimmed
	}
	if base != "" && wt != "" {
		if stat, ahead, statErr := sshDiffStatShort(ctx, ex, wt, base); statErr == nil {
			out.DiffStat = stat
			out.Ahead = ahead
		}
	}
	if out.Isolated && out.CandidateOid != "" && out.TargetOid != "" {
		if merged, ancErr := sshIsAncestor(ctx, ex, repo, out.CandidateOid, out.TargetOid); ancErr == nil {
			out.AlreadyMerged = merged
		}
	}
	return out, nil
}

// mergeWorkSSH runs the owner merge rules over SSH: settled-succeeded gate,
// target/tree CAS, clean-checkout gate, no-ff merge with the captain message,
// conflict abort, reclaim of remote worktree + branch + captain mirror, and
// the auto-accept. Never pushes.
func (s *Service) mergeWorkSSH(ctx context.Context, x *Execution, expectedTargetOid, expectedSourceTreeOid string) (*MergeOutcome, error) {
	outcome := &MergeOutcome{Branch: branchOfExecution(x)}
	if x.RemoteWT == "" {
		return nil, fail(ErrCodeNotIsolated, "execution "+x.DispatchID+" has no remote worktree; it never started")
	}
	ex, err := s.sshExecutor(ctx, *x.SSH)
	if err != nil {
		return nil, err
	}
	defer ex.Close()
	repo := x.SSH.RemoteRepo
	branch := outcome.Branch
	sourceOid, err := sshRevParse(ctx, ex, repo, branch)
	if err != nil {
		return nil, fail(ErrCodeInvalidArgument, "cannot resolve branch "+branch) // detail-ok: coded domain error message detail, not view state
	}
	targetOid, err := sshRevParse(ctx, ex, repo, "HEAD")
	if err != nil {
		if IsTransportError(err) {
			return nil, err
		}
		return nil, fail(ErrCodeItemsUnavailable, "cannot read the remote repository HEAD")
	}
	if expectedTargetOid != "" && !strings.EqualFold(expectedTargetOid, targetOid) {
		return nil, fail(ErrCodeWorkChanged, fmt.Sprintf("target moved from %s to %s; review the changes again before merging", shortOid(expectedTargetOid), shortOid(targetOid)))
	}
	sourceTree, err := sshTreeOf(ctx, ex, repo, sourceOid)
	if err != nil {
		if IsTransportError(err) {
			return nil, err
		}
		return nil, fail(ErrCodeItemsUnavailable, "cannot read the source tree on the remote machine")
	}
	if expectedSourceTreeOid != "" && !strings.EqualFold(expectedSourceTreeOid, sourceTree) {
		return nil, fail(ErrCodeWorkChanged, "the worktree changed since the review; inspect it again before merging")
	}
	clean, err := sshStatusPorcelain(ctx, ex, repo)
	if err != nil {
		return nil, err
	}
	if !clean {
		return nil, fail(ErrCodeDirtyTargetWorktree, "the repository checkout has uncommitted changes; commit or stash them before merging")
	}
	if merged, ancErr := sshIsAncestor(ctx, ex, repo, sourceOid, targetOid); ancErr == nil && merged {
		outcome.Merged = true
		outcome.AlreadyMerged = true
		outcome.CommitOid = targetOid
		s.finishMergeSSH(ctx, ex, x, outcome, targetOid)
		return outcome, nil
	}
	message := s.mergeMessage(x)
	conflictFiles, err := sshMergeNoFF(ctx, ex, repo, branch, message)
	if err != nil {
		return nil, err
	}
	if len(conflictFiles) > 0 {
		outcome.ConflictFiles = conflictFiles
		return outcome, fail(ErrCodePublishConflict, fmt.Sprintf("the merge conflicts in %d file(s) and was aborted; the repository is unchanged", len(conflictFiles)))
	}
	head, err := sshRevParse(ctx, ex, repo, "HEAD")
	if err != nil {
		return nil, err
	}
	outcome.Merged = true
	outcome.CommitOid = head
	s.finishMergeSSH(ctx, ex, x, outcome, targetOid)
	return outcome, nil
}

// finishMergeSSH journals the merge and reclaims the remote worktree, the
// remote branch and the captain mirror, then auto-accepts the linked item.
func (s *Service) finishMergeSSH(ctx context.Context, ex SSHExecutor, x *Execution, outcome *MergeOutcome, previousTargetOid string) {
	if err := s.markWorkMerged(x.DispatchID, &MergedInfo{
		CommitOid: outcome.CommitOid,
		Branch:    outcome.Branch,
		TargetOid: previousTargetOid,
		At:        s.now().UnixMilli(),
	}); err != nil {
		outcome.ReclaimError = err.Error() // detail-ok: reclaim failure detail surfaced for retry, not view state
		return
	}
	repo := x.SSH.RemoteRepo
	if err := sshWorktreeRemove(ctx, ex, repo, x.RemoteWT); err != nil {
		outcome.ReclaimError = err.Error() // detail-ok: reclaim failure detail surfaced for retry, not view state
	} else if branchErr := sshBranchDelete(ctx, ex, repo, outcome.Branch); branchErr != nil {
		outcome.ReclaimError = branchErr.Error() // detail-ok: reclaim failure detail surfaced for retry, not view state
	}
	s.removeCaptainMirrorSSH(x)
	s.autoAcceptMergedItem(x, outcome)
}

// discardWorkSSH removes the remote worktree and branch, refusing paths
// outside the app-owned remote root, marks the row discarded and comments on
// the linked item.
func (s *Service) discardWorkSSH(ctx context.Context, x *Execution) error {
	if x.RemoteWT != "" {
		root := strings.TrimRight(x.RemoteHome, "/\\") + "/.whaleisle-captain/worktrees"
		if x.RemoteHome == "" || x.RemoteWT != root+"/"+x.DispatchID && !strings.HasPrefix(x.RemoteWT, root+"/") {
			return fail(ErrCodeInvalidArgument, "refusing to discard: the worktree path is outside the captain worktrees root")
		}
		ex, err := s.sshExecutor(ctx, *x.SSH)
		if err != nil {
			return err
		}
		defer ex.Close()
		if err := sshWorktreeRemove(ctx, ex, x.SSH.RemoteRepo, x.RemoteWT); err != nil {
			return err
		}
		_ = sshBranchDelete(ctx, ex, x.SSH.RemoteRepo, branchOfExecution(x))
	}
	if err := s.markWorkDiscarded(x.DispatchID); err != nil {
		return err
	}
	s.removeCaptainMirrorSSH(x)
	if x.ItemUID != "" {
		comment := fmt.Sprintf("所有者已丢弃本次工作的成果（%s）。工作区与分支已回收，如需重试请重新分派。", x.DispatchID)
		if _, err := s.Apply(Command{
			Type:      CmdComment,
			UID:       x.ItemUID,
			RequestID: x.DispatchID + "/discard",
			Text:      &comment,
		}, OwnerPrincipal()); err != nil {
			if coded, ok := err.(*Error); !ok || coded.Code != ErrCodeNotFound {
				return err
			}
		}
	}
	return nil
}

// removeCaptainMirrorSSH deletes the execution's captain mirror locally,
// guarded to captain-prefixed dirs inside the registry.
func (s *Service) removeCaptainMirrorSSH(x *Execution) {
	if strings.TrimSpace(x.MirrorDir) == "" {
		return
	}
	s.mu.Lock()
	root := s.sshMirrorRoot
	s.mu.Unlock()
	if root == "" {
		root = filepath.Join(paths.DshHome(), "remote-workspaces")
	}
	_ = sshremote.RemoveCaptainMirror(root, x.MirrorDir)
}

// SetSSHMirrorRoot overrides the mirror registry root for tests; production
// leaves it empty so the real DSH home is used.
func (s *Service) SetSSHMirrorRoot(root string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sshMirrorRoot = root
}
