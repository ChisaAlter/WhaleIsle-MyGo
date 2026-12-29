package captain

// Owner actions on executions, ported from Wisle's rpc-work-items.js
// (bots.work.diff/merge/discard), git-worktree.mjs inspect/merge/reclaim and
// botsService.stopWork — behavior spec only. These methods are reachable
// only with the owner principal through the app layer; the Host bridge never
// sees them. Every mutation is journaled and conditional like the item
// commands; git work runs outside the service lock so neither the UI thread
// nor other writers stall on a child process.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/git"
)

// Owner-action error codes, mirroring git-worktree-ops.mjs merge outcomes
// and rpc-work-items.js publish errors.
const (
	ErrCodeWorkChanged         = "work_changed"
	ErrCodePublishConflict     = "publish_conflict"
	ErrCodeDirtyTargetWorktree = "dirty_target_worktree"
	ErrCodeNotIsolated         = "not_isolated"
)

// MergedInfo journals a successful owner merge on the execution row.
type MergedInfo struct {
	CommitOid string `json:"commitOid"`
	Branch    string `json:"branch"`
	TargetOid string `json:"targetOid,omitempty"`
	At        int64  `json:"at"`
}

// WorkInspection mirrors git-worktree.mjs inspect's merge-review facts:
// target/candidate object ids, the source tree id used for the merge CAS,
// ahead count, diffstat and the dirty flags of both checkouts.
type WorkInspection struct {
	RepoRoot      string `json:"repoRoot"`
	WorktreePath  string `json:"worktreePath"`
	Branch        string `json:"branch"`
	BaseRef       string `json:"baseRef"`
	TargetOid     string `json:"targetOid"`
	TargetBranch  string `json:"targetBranch"`
	CandidateOid  string `json:"candidateOid"`
	TreeOid       string `json:"treeOid"`
	Ahead         int    `json:"ahead"`
	DiffStat      string `json:"diffStat"`
	WorktreeDirty bool   `json:"worktreeDirty"`
	RepoClean     bool   `json:"repoClean"`
	Isolated      bool   `json:"isolated"`
	AlreadyMerged bool   `json:"alreadyMerged"`
}

// MergeOutcome mirrors executeMergeOrPublish's result payload.
type MergeOutcome struct {
	Merged              bool     `json:"merged"`
	AlreadyMerged       bool     `json:"alreadyMerged"`
	CommitOid           string   `json:"commitOid,omitempty"`
	Branch              string   `json:"branch,omitempty"`
	ConflictFiles       []string `json:"conflictFiles,omitempty"`
	ItemAccepted        bool     `json:"itemAccepted"`
	AcceptBlockedReason string   `json:"acceptBlockedReason,omitempty"`
	ReclaimError        string   `json:"reclaimError,omitempty"`
}

// InspectWork collects the merge-review facts for one execution. Reads only;
// safe to call any number of times. Same-folder executions inspect as their
// repository's own state with Isolated false — there is nothing to merge.
func (s *Service) InspectWork(ctx context.Context, dispatchID string) (*WorkInspection, error) {
	x, err := s.GetWork(dispatchID)
	if err != nil {
		return nil, err
	}
	if x.SSH != nil {
		return s.inspectWorkSSH(ctx, x)
	}
	out := &WorkInspection{
		RepoRoot:     x.RepoRoot,
		WorktreePath: x.WorktreePath,
		BaseRef:      x.Spec.BaseRef,
		Isolated:     x.WorktreePath != "" && x.RepoRoot != "" && !pathsEqual(x.WorktreePath, strings.TrimSpace(x.Spec.Cwd)),
	}
	if x.RepoRoot == "" {
		return nil, fail(ErrCodeInvalidArgument, "execution "+dispatchID+" has no repository facts; it never started")
	}
	if out.Isolated {
		out.Branch = branchOfExecution(x)
	}
	// Target facts: the main repository checkout.
	if head, headErr := git.HeadSHA(ctx, x.RepoRoot); headErr == nil {
		out.TargetOid = head
	}
	if clean, cleanErr := git.RepoClean(ctx, x.RepoRoot); cleanErr == nil {
		out.RepoClean = clean
	}
	if branch, branchErr := git.CurrentBranch(ctx, x.RepoRoot); branchErr == nil {
		out.TargetBranch = branch
	}
	// Candidate facts: the worktree checkout.
	candidateDir := x.WorktreePath
	if candidateDir == "" {
		candidateDir = strings.TrimSpace(x.Spec.Cwd)
	}
	if candidateDir != "" {
		if head, headErr := git.HeadSHA(ctx, candidateDir); headErr == nil {
			out.CandidateOid = head
			if tree, treeErr := git.TreeOfCommit(ctx, x.RepoRoot, head); treeErr == nil {
				out.TreeOid = tree
			}
		}
		if files, dirtyErr := git.DirtyFiles(ctx, candidateDir); dirtyErr == nil {
			out.WorktreeDirty = len(files) > 0
		}
	}
	// Diffstat vs base, recomputed live like the receipt evidence. HEAD is
	// not a stable anchor after submission, so without a journaled base sha
	// the diffstat is skipped rather than wrong.
	base := ""
	if x.Receipt != nil && x.Receipt.Worktree != nil && x.Receipt.Worktree.BaseSHA != "" {
		base = x.Receipt.Worktree.BaseSHA
	} else if trimmed := strings.TrimSpace(x.Spec.BaseRef); trimmed != "" && trimmed != "HEAD" {
		base = trimmed
	}
	if base != "" && candidateDir != "" && git.ValidateBaseRef(base) {
		if stat, ahead, statErr := git.WorktreeDiffStat(ctx, candidateDir, base); statErr == nil {
			out.DiffStat = stat
			out.Ahead = ahead
		}
	}
	if out.Isolated && out.CandidateOid != "" && out.TargetOid != "" {
		out.AlreadyMerged = git.IsAncestor(ctx, x.RepoRoot, out.CandidateOid, out.TargetOid)
	}
	return out, nil
}

// branchOfExecution prefers the journaled receipt branch and falls back to
// the spec name / default naming of the preparation step.
func branchOfExecution(x *Execution) string {
	if x.Receipt != nil && x.Receipt.Worktree != nil && x.Receipt.Worktree.Branch != "" {
		return x.Receipt.Worktree.Branch
	}
	if strings.TrimSpace(x.Spec.BranchName) != "" {
		return strings.TrimSpace(x.Spec.BranchName)
	}
	return defaultWorkBranch(x)
}

// MergeWork merges the execution's worktree branch into the repository's
// checked-out target, mirroring executeMergeOrPublish + mergeWorktreeOp:
//
//   - the execution must be settled succeeded and not already merged;
//   - CAS: target HEAD must equal expectedTargetOid and the source tree must
//     equal expectedSourceTreeOid, otherwise work_changed (the UI
//     re-inspects before retrying), mirroring target_ref_drifted /
//     source_tree_mismatch;
//   - the repository checkout must be clean (dirty_target_worktree);
//   - an already-merged source short-circuits like mergeWorktreeOp;
//   - merge runs --no-ff with the captain message; a conflict aborts and
//     reports publish_conflict with the conflicted files; nothing is pushed;
//   - on success the worktree and branch are reclaimed through the journaled
//     cleanup path, the execution row gains its MergedInfo, and a linked
//     item is owner-accepted with the 已合并 note when the item rules allow
//     it (Wisle's autoApprove); the block reason is returned otherwise.
func (s *Service) MergeWork(ctx context.Context, dispatchID, expectedTargetOid, expectedSourceTreeOid string) (*MergeOutcome, error) {
	x, err := s.GetWork(dispatchID)
	if err != nil {
		return nil, err
	}
	outcome := &MergeOutcome{Branch: branchOfExecution(x)}
	if x.Merged != nil {
		outcome.Merged = true
		outcome.AlreadyMerged = true
		outcome.CommitOid = x.Merged.CommitOid
		return outcome, nil
	}
	if x.State != WorkSucceeded {
		return nil, fail(ErrCodeInvalidArgument, "only a succeeded execution can be merged (state "+x.State+")")
	}
	if x.SSH != nil {
		return s.mergeWorkSSH(ctx, x, expectedTargetOid, expectedSourceTreeOid)
	}
	if x.WorktreePath == "" || x.RepoRoot == "" || pathsEqual(x.WorktreePath, strings.TrimSpace(x.Spec.Cwd)) {
		return nil, fail(ErrCodeNotIsolated, "execution "+dispatchID+" ran in the same folder; there is no isolated branch to merge")
	}
	branch := outcome.Branch
	sourceOid, err := git.BranchHead(ctx, x.RepoRoot, branch)
	if err != nil {
		return nil, fail(ErrCodeInvalidArgument, "cannot resolve branch "+branch) // detail-ok: coded domain error message detail, not view state
	}
	targetOid, err := git.HeadSHA(ctx, x.RepoRoot)
	if err != nil {
		return nil, fail(ErrCodeItemsUnavailable, err.Error()) // detail-ok: coded domain error message detail, not view state
	}
	if expectedTargetOid != "" && !strings.EqualFold(expectedTargetOid, targetOid) {
		return nil, fail(ErrCodeWorkChanged, fmt.Sprintf("target moved from %s to %s; review the changes again before merging", shortOid(expectedTargetOid), shortOid(targetOid)))
	}
	sourceTree, err := git.TreeOfCommit(ctx, x.RepoRoot, sourceOid)
	if err != nil {
		return nil, fail(ErrCodeItemsUnavailable, err.Error()) // detail-ok: coded domain error message detail, not view state
	}
	if expectedSourceTreeOid != "" && !strings.EqualFold(expectedSourceTreeOid, sourceTree) {
		return nil, fail(ErrCodeWorkChanged, "the worktree changed since the review; inspect it again before merging")
	}
	clean, err := git.RepoClean(ctx, x.RepoRoot)
	if err != nil {
		return nil, fail(ErrCodeItemsUnavailable, err.Error()) // detail-ok: coded domain error message detail, not view state
	}
	if !clean {
		return nil, fail(ErrCodeDirtyTargetWorktree, "the repository checkout has uncommitted changes; commit or stash them before merging")
	}
	if git.IsAncestor(ctx, x.RepoRoot, sourceOid, targetOid) {
		outcome.Merged = true
		outcome.AlreadyMerged = true
		outcome.CommitOid = targetOid
		s.finishMerge(ctx, x, outcome, targetOid)
		return outcome, nil
	}
	message := s.mergeMessage(x)
	result := git.MergeNoFF(ctx, x.RepoRoot, branch, message)
	if !result.Merged {
		outcome.ConflictFiles = result.ConflictFiles
		return outcome, fail(ErrCodePublishConflict, fmt.Sprintf("the merge conflicts in %d file(s) and was aborted; the repository is unchanged", len(result.ConflictFiles)))
	}
	outcome.Merged = true
	outcome.CommitOid = result.CommitID
	s.finishMerge(ctx, x, outcome, targetOid)
	return outcome, nil
}

// finishMerge journals the merge, reclaims the worktree and branch, and
// auto-accepts the linked item when the owner_accept rules allow it.
func (s *Service) finishMerge(ctx context.Context, x *Execution, outcome *MergeOutcome, previousTargetOid string) {
	if err := s.markWorkMerged(x.DispatchID, &MergedInfo{
		CommitOid: outcome.CommitOid,
		Branch:    outcome.Branch,
		TargetOid: previousTargetOid,
		At:        s.now().UnixMilli(),
	}); err != nil {
		outcome.ReclaimError = err.Error() // detail-ok: reclaim failure detail surfaced for retry, not view state
		return
	}
	row := WorktreeCleanup{
		DispatchID: x.DispatchID,
		RepoRoot:   x.RepoRoot,
		Path:       x.WorktreePath,
		Branch:     outcome.Branch,
	}
	if err := s.JournalWorktreeCleanup(row); err == nil {
		if rmErr := removeWorktree(ctx, row); rmErr != nil {
			outcome.ReclaimError = rmErr.Error() // detail-ok: reclaim failure detail surfaced for retry, not view state
		} else if branchErr := git.DeleteBranch(ctx, x.RepoRoot, outcome.Branch); branchErr != nil {
			outcome.ReclaimError = branchErr.Error() // detail-ok: reclaim failure detail surfaced for retry, not view state
		} else {
			_ = s.MarkCleanupDone(x.DispatchID)
		}
	}
	s.autoAcceptMergedItem(x, outcome)
}

// autoAcceptMergedItem mirrors Wisle's autoApprove: a merged execution that
// tracks an item accepts it with the 已合并 note; the owner_accept rules
// (dependencies and the waiting period still gate) decide whether it is
// allowed.
func (s *Service) autoAcceptMergedItem(x *Execution, outcome *MergeOutcome) {
	if x.ItemUID == "" {
		return
	}
	note := "已合并 " + outcome.Branch
	_, err := s.Apply(Command{
		Type:      CmdOwnerAccept,
		UID:       x.ItemUID,
		RequestID: x.DispatchID + "/merge-accept",
		Note:      &note,
	}, OwnerPrincipal())
	if err == nil {
		outcome.ItemAccepted = true
		return
	}
	if coded, ok := err.(*Error); ok {
		outcome.AcceptBlockedReason = coded.Message
	} else {
		outcome.AcceptBlockedReason = err.Error() // detail-ok: accept block reason detail returned to the owner, not view state
	}
}

// DiscardWork reclaims the execution's worktree and branch and marks the row
// discarded, mirroring bots.work.discard + reclaimWorktreeIfNeeded. The
// worktree path must sit under the app-owned captain/worktrees root — an
// execution whose facts point anywhere else is never deleted. The linked
// item gets an owner comment.
func (s *Service) DiscardWork(ctx context.Context, userData, dispatchID string) error {
	x, err := s.GetWork(dispatchID)
	if err != nil {
		return err
	}
	if !x.Terminal() {
		return fail(ErrCodeInvalidArgument, "only a settled execution can be discarded; stop it first")
	}
	if x.SSH != nil {
		return s.discardWorkSSH(ctx, x)
	}
	if x.Discarded {
		return nil
	}
	isolated := x.WorktreePath != "" && x.RepoRoot != "" && !pathsEqual(x.WorktreePath, strings.TrimSpace(x.Spec.Cwd))
	if isolated {
		root := filepath.Clean(WorktreeRoot(userData))
		target := filepath.Clean(x.WorktreePath)
		if target != root && !strings.HasPrefix(target, root+string(filepath.Separator)) {
			return fail(ErrCodeInvalidArgument, "refusing to discard: the worktree path is outside the captain worktrees root")
		}
		branch := branchOfExecution(x)
		row := WorktreeCleanup{
			DispatchID: x.DispatchID,
			RepoRoot:   x.RepoRoot,
			Path:       x.WorktreePath,
			Branch:     branch,
		}
		if err := s.JournalWorktreeCleanup(row); err != nil {
			return err
		}
		if err := removeWorktree(ctx, row); err != nil {
			return err
		}
		_ = git.DeleteBranch(ctx, x.RepoRoot, branch)
		_ = s.MarkCleanupDone(x.DispatchID)
	}
	if err := s.markWorkDiscarded(dispatchID); err != nil {
		return err
	}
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

// StopWork settles a queued execution canceled immediately, or an active one
// with the cancel receipt. The caller (app layer) cancels the Host turn on
// the worker session first when needsHostCancel is true; either way the
// conditional settle keyed by the current epoch means a late success can
// never overwrite the owner's cancel. The item outcome (comment + needs_you)
// commits atomically with the cancellation through SettleWorkOutcome.
func (s *Service) StopWork(dispatchID string) (x *Execution, needsHostCancel bool, err error) {
	current, err := s.GetWork(dispatchID)
	if err != nil {
		return nil, false, err
	}
	if current.Terminal() {
		dup := *current
		return &dup, false, nil
	}
	receipt := &Receipt{
		Passed:   false,
		ExitCode: -1,
		Error:    "stopped by the owner",
	}
	if len(current.Spec.VerifyArgv) > 0 {
		receipt.VerifyStatus = "not_run"
	} else {
		receipt.VerifyStatus = "not_requested"
	}
	verifyDisplay := ""
	if len(current.Spec.VerifyArgv) > 0 {
		verifyDisplay = FormatVerifyCommand(current.Spec.VerifyArgv)
	}
	comment := FormatWorkerOutcomeComment(false, nil, verifyDisplay, receipt.VerifyStatus, receipt.Error, current.DispatchID, nil)
	expected := []string{WorkQueued, WorkRunning, WorkVerifying}
	settled, err := s.SettleWorkOutcome(dispatchID, current.AttemptEpoch, expected, WorkCanceled, receipt, &ItemOutcome{
		Comment:  comment,
		NeedsYou: true,
	})
	if err != nil {
		return nil, false, err
	}
	return settled, current.State == WorkRunning || current.State == WorkVerifying, nil
}

// markWorkMerged / markWorkDiscarded journal the owner-action facts on the
// execution row.
func (s *Service) markWorkMerged(dispatchID string, info *MergedInfo) error {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	if x.Merged != nil {
		return nil
	}
	updated := *x
	updated.Merged = info
	updated.UpdatedAt = s.now().UnixMilli()
	decision := Decision{
		BotID:      x.BotID,
		ItemUID:    x.ItemUID,
		DispatchID: x.DispatchID,
		Ts:         updated.UpdatedAt,
		Actor:      "owner",
		Phase:      "review",
		Decision:   "merged",
		Evidence:   clipDecisionText(fmt.Sprintf("branch=%s commit=%s", info.Branch, shortOid(info.CommitOid)), limitDecisionEv),
	}
	records := []record{{Type: "execution", Execution: &updated}, decisionRecord(decision)}
	if err := s.commit(records...); err != nil {
		return err
	}
	s.executions[dispatchID] = &updated
	s.storeDecisionLocked(decision)
	s.version.Add(1)
	s.notifySubsLocked()
	return nil
}

func (s *Service) markWorkDiscarded(dispatchID string) error {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	if x.Discarded {
		return nil
	}
	updated := *x
	updated.Discarded = true
	updated.UpdatedAt = s.now().UnixMilli()
	decision := Decision{
		BotID:      x.BotID,
		ItemUID:    x.ItemUID,
		DispatchID: x.DispatchID,
		Ts:         updated.UpdatedAt,
		Actor:      "owner",
		Phase:      "review",
		Decision:   "discarded",
		Evidence:   clipDecisionText("dispatch="+x.DispatchID, limitDecisionEv),
	}
	records := []record{{Type: "execution", Execution: &updated}, decisionRecord(decision)}
	if err := s.commit(records...); err != nil {
		return err
	}
	s.executions[dispatchID] = &updated
	s.storeDecisionLocked(decision)
	s.version.Add(1)
	s.notifySubsLocked()
	return nil
}

func shortOid(oid string) string {
	if len(oid) > 12 {
		return oid[:12]
	}
	return oid
}

// mergeMessage mirrors the Wisle merge commit subject: the item number when
// the execution tracks one.
func (s *Service) mergeMessage(x *Execution) string {
	title := strings.TrimSpace(x.Spec.Title)
	if title == "" {
		title = x.DispatchID
	}
	if x.ItemUID != "" {
		if show, err := s.ShowItem(x.ItemUID, ""); err == nil && show.Item.Number > 0 {
			return fmt.Sprintf("Merge captain work #%d %s", show.Item.Number, title)
		}
	}
	return fmt.Sprintf("Merge captain work %s %s", x.DispatchID, title)
}
