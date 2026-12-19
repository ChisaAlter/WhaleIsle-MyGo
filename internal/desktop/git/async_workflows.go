package git

import (
	"context"
	"errors"
	"strings"
	"time"
)

// AsyncTask represents a cancellable background Git workflow owned by
// desktop/git. Cancel aborts the workflow context (and kills any active child
// git process), and Done closes once the worker goroutine and its child
// processes have exited.
type AsyncTask struct {
	cancel context.CancelFunc
	done   <-chan struct{}
}

// Cancel requests cancellation of the background workflow.
func (t AsyncTask) Cancel() {
	if t.cancel != nil {
		t.cancel()
	}
}

// Done returns a channel that is closed when the background workflow exits.
func (t AsyncTask) Done() <-chan struct{} {
	return t.done
}

// Wait blocks until the background workflow exits.
func (t AsyncTask) Wait() {
	if t.done != nil {
		<-t.done
	}
}

// WorkbenchReloadOps provides repository inspection operations for
// StartWorkbenchReload; nil fields default to this package's context-aware
// implementations.
type WorkbenchReloadOps struct {
	IsRepository           func(root string) bool
	Changes                func(root string) ([]Change, error)
	CheckLargeFiles        func(root string) ([]LargeFile, error)
	IsRepositoryContext    func(ctx context.Context, root string) bool
	ChangesContext         func(ctx context.Context, root string) ([]Change, error)
	CheckLargeFilesContext func(ctx context.Context, root string) ([]LargeFile, error)
}

// WorkbenchReloadResult is the completed output of StartWorkbenchReload.
type WorkbenchReloadResult struct {
	Repo       bool
	Changes    []Change
	Err        error
	LargeFiles []LargeFile
	ScanErr    error
}

// StartWorkbenchReload inspects repository status, changes, and large files on
// a background goroutine owned by desktop/git.
func StartWorkbenchReload(timeout time.Duration, root string, ops WorkbenchReloadOps, onDone func(WorkbenchReloadResult)) AsyncTask {
	isRepo := ops.IsRepositoryContext
	if isRepo == nil {
		if ops.IsRepository != nil {
			fn := ops.IsRepository
			isRepo = func(_ context.Context, r string) bool { return fn(r) }
		} else {
			isRepo = IsRepositoryContext
		}
	}
	readChanges := ops.ChangesContext
	if readChanges == nil {
		if ops.Changes != nil {
			fn := ops.Changes
			readChanges = func(_ context.Context, r string) ([]Change, error) { return fn(r) }
		} else {
			readChanges = ChangesContext
		}
	}
	checkLarge := ops.CheckLargeFilesContext
	if checkLarge == nil {
		if ops.CheckLargeFiles != nil {
			fn := ops.CheckLargeFiles
			checkLarge = func(_ context.Context, r string) ([]LargeFile, error) { return fn(r) }
		} else {
			checkLarge = CheckLargeFilesContext
		}
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		repo := isRepo(ctx, root)
		if ctx.Err() != nil {
			return
		}
		changes, err := readChanges(ctx, root)
		if ctx.Err() != nil {
			return
		}
		var large []LargeFile
		var scanErr error
		if repo && err == nil {
			large, scanErr = checkLarge(ctx, root)
		}
		if ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(WorkbenchReloadResult{
				Repo:       repo,
				Changes:    changes,
				Err:        err,
				LargeFiles: large,
				ScanErr:    scanErr,
			})
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// StartBranchListRead enumerates repository branches asynchronously.
// When notifyOnCancel is true, onDone is invoked even if ctx was canceled so
// channel-backed callers never deadlock; otherwise canceled reads drop silently.
func StartBranchListRead(timeout time.Duration, root string, read func(context.Context, string) ([]Branch, error), notifyOnCancel bool, onDone func([]Branch, error)) AsyncTask {
	if read == nil {
		read = BranchesContext
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		branches, err := read(ctx, root)
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(branches, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// StartRepositoryStatusRead reads repository branch/dirty/upstream metadata
// asynchronously.
func StartRepositoryStatusRead(timeout time.Duration, root string, read func(context.Context, string) (RepositoryStatus, error), onDone func(RepositoryStatus, error)) AsyncTask {
	if read == nil {
		read = ReadRepositoryStatus
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		status, err := read(ctx, root)
		if ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(status, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// DiffReadSpec identifies the diff scope to compute in StartDiffRead.
type DiffReadSpec struct {
	Root        string
	Path        string
	BaseRef     string
	CommitRef   string
	StashRef    string
	Staged      bool
	AgainstHEAD bool
}

// DiffReadOps supplies diff execution functions for StartDiffRead.
type DiffReadOps struct {
	CompareBranch    func(ctx context.Context, root, path, baseRef string) (string, error)
	ShowCommitDiff   func(ctx context.Context, root, hash, path string) (string, error)
	ShowStashDiff    func(ctx context.Context, root, ref, path string) (string, error)
	DiffHEAD         func(root, relPath string) (string, error)
	DiffScope        func(root, relPath string, staged bool) (string, error)
	DiffHEADContext  func(ctx context.Context, root, relPath string) (string, error)
	DiffScopeContext func(ctx context.Context, root, relPath string, staged bool) (string, error)
}

// StartDiffRead computes a Git diff in the background and optionally transforms
// its raw output before invoking onDone.
func StartDiffRead[T any](timeout time.Duration, spec DiffReadSpec, ops DiffReadOps, notifyOnCancel bool, transform func(out string, err error) T, onDone func(T)) AsyncTask {
	if ops.CompareBranch == nil {
		ops.CompareBranch = CompareBranch
	}
	if ops.ShowCommitDiff == nil {
		ops.ShowCommitDiff = ShowCommitDiff
	}
	if ops.ShowStashDiff == nil {
		ops.ShowStashDiff = ShowStashDiff
	}
	diffHEAD := ops.DiffHEADContext
	if diffHEAD == nil {
		if ops.DiffHEAD != nil {
			fn := ops.DiffHEAD
			diffHEAD = func(_ context.Context, root, relPath string) (string, error) { return fn(root, relPath) }
		} else {
			diffHEAD = DiffHEADContext
		}
	}
	diffScope := ops.DiffScopeContext
	if diffScope == nil {
		if ops.DiffScope != nil {
			fn := ops.DiffScope
			diffScope = func(_ context.Context, root, relPath string, staged bool) (string, error) {
				return fn(root, relPath, staged)
			}
		} else {
			diffScope = DiffScopeContext
		}
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		var out string
		var err error
		if spec.CommitRef != "" {
			out, err = ops.ShowCommitDiff(ctx, spec.Root, spec.CommitRef, spec.Path)
		} else if spec.StashRef != "" {
			out, err = ops.ShowStashDiff(ctx, spec.Root, spec.StashRef, spec.Path)
		} else if spec.BaseRef != "" {
			out, err = ops.CompareBranch(ctx, spec.Root, spec.Path, spec.BaseRef)
		} else if spec.AgainstHEAD {
			out, err = diffHEAD(ctx, spec.Root, spec.Path)
		} else {
			out, err = diffScope(ctx, spec.Root, spec.Path, spec.Staged)
		}
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		value := transform(out, err)
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(value)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// StartDiscardPrepare computes a discard impact plan asynchronously.
func StartDiscardPrepare(timeout time.Duration, root, path string, prepare func(string, string) (DiscardPlan, error), onDone func(DiscardPlan, error)) AsyncTask {
	run := PrepareDiscardContext
	if prepare != nil {
		fn := prepare
		run = func(_ context.Context, r, p string) (DiscardPlan, error) { return fn(r, p) }
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		plan, err := run(ctx, root, path)
		if ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(plan, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// StartPublishPrepare resolves a repository publish target asynchronously.
func StartPublishPrepare(timeout time.Duration, root string, input PublishInput, prepare func(string, PublishInput) (PublishInput, error), onDone func(PublishInput, error)) AsyncTask {
	run := PreparePublishContext
	if prepare != nil {
		fn := prepare
		run = func(_ context.Context, r string, in PublishInput) (PublishInput, error) { return fn(r, in) }
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		resolved, err := run(ctx, root, input)
		if ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(resolved, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// PRGenerationPhases carries localized terminal progress phases for
// StartPRGeneration.
type PRGenerationPhases struct {
	Done   string
	Failed string
}

// StartPRGeneration generates pull-request title and body copy asynchronously
// and finalizes progress.
func StartPRGeneration(timeout time.Duration, root string, progress *Progress, phases PRGenerationPhases, onDone func(GeneratedPRContent, error)) AsyncTask {
	ctx, cancel := contextWithOptionalTimeout(timeout)
	if progress != nil {
		ctx = WithProgress(ctx, progress)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		result, err := GeneratePullRequestContent(ctx, root)
		if progress != nil {
			phase := phases.Done
			if err != nil {
				phase = phases.Failed
				progress.RecordFailureDetails("", err)
			}
			progress.Finish(phase, err != nil)
		}
		if onDone != nil {
			onDone(result, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// RemotePreparationInput configures StartRemotePreparation.
type RemotePreparationInput struct {
	Root        string
	Mode        string
	Title       string
	Body        string
	Draft       bool
	DonePhase   string
	FailedPhase string
}

// RemotePreparationOutput holds the prepared push/PR/stack plans.
type RemotePreparationOutput struct {
	Push PushPlan
	PR   *PullRequestPlan
	Plan StackPlan
	Err  error
}

// StartRemotePreparation orchestrates PreparePush -> PreparePullRequestMode ->
// PrepareStack asynchronously and updates progress.
func StartRemotePreparation(timeout time.Duration, progress *Progress, in RemotePreparationInput, onDone func(RemotePreparationOutput)) AsyncTask {
	ctx, cancel := contextWithOptionalTimeout(timeout)
	if progress != nil {
		ctx = WithProgress(ctx, progress)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		out := RemotePreparationOutput{}
		out.Push, out.Err = PreparePushContext(ctx, in.Root)
		if out.Err == nil && in.Mode == "pr" {
			var p PullRequestPlan
			p, out.Err = PreparePullRequestMode(ctx, in.Root, out.Push, in.Title, in.Body, in.Draft)
			out.PR = &p
		}
		if out.Err == nil {
			var push *PushPlan
			if in.Mode == "push" {
				push = &out.Push
			}
			out.Plan, out.Err = PrepareStack(ctx, in.Root, nil, "", push, out.PR)
		}
		if progress != nil {
			phase := in.DonePhase
			if out.Err != nil {
				phase = in.FailedPhase
				progress.RecordFailureDetails("", out.Err)
			}
			progress.Finish(phase, out.Err != nil)
		}
		if onDone != nil {
			onDone(out)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// CommitPreparationInput configures StartCommitPreparation.
type CommitPreparationInput struct {
	Root                   string
	Paths                  []string
	Branch                 string
	Amend                  bool
	Message                string
	LargeAcknowledged      bool
	Push                   bool
	CreatePR               bool
	PRTitle                string
	PRBody                 string
	PRDraft                bool
	GeneratingMessagePhase string
	DonePhase              string
	FailedPhase            string
}

// CommitPreparationOutput holds the prepared selected-commit workflow artifacts.
type CommitPreparationOutput struct {
	Plan    SelectedCommitPlan
	Message string
	Source  string
	Push    PushPlan
	PR      *PullRequestPlan
	Stack   StackPlan
	Err     error
}

// StartCommitPreparation orchestrates PrepareSelectedCommit, optional commit
// message generation, push/PR planning, and stack review asynchronously.
func StartCommitPreparation(timeout time.Duration, progress *Progress, in CommitPreparationInput, onDone func(CommitPreparationOutput)) AsyncTask {
	ctx, cancel := contextWithOptionalTimeout(timeout)
	if progress != nil {
		ctx = WithProgress(ctx, progress)
	}
	paths := append([]string(nil), in.Paths...)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		out := CommitPreparationOutput{Message: in.Message}
		if in.Amend {
			out.Plan, out.Err = PrepareSelectedAmendCommit(ctx, in.Root, paths)
		} else {
			out.Plan, out.Err = PrepareSelectedCommit(ctx, in.Root, paths, in.Branch)
		}
		if out.Err == nil && len(out.Plan.LargeFiles) > 0 && !in.LargeAcknowledged {
			out.Err = errors.New("selected file size changed; refresh and review the large-file warning")
		}
		if out.Err == nil && strings.TrimSpace(in.Message) == "" {
			if in.Amend {
				out.Message, out.Err = ReadHeadCommitMessage(ctx, in.Root)
			} else {
				if progress != nil {
					progress.Phase(in.GeneratingMessagePhase)
				}
				var generated GeneratedCommitMessage
				generated, out.Err = GenerateSelectedCommitMessage(ctx, in.Root, out.Plan)
				out.Message, out.Source = generated.Text(), generated.Source
			}
		}
		if out.Err == nil && in.Push {
			if in.Branch != "" {
				out.Push, out.Err = PreparePushForNewBranchContext(ctx, in.Root, in.Branch)
			} else {
				out.Push, out.Err = PreparePushContext(ctx, in.Root)
			}
		}
		if out.Err == nil && in.CreatePR {
			prTitle, prBody := in.PRTitle, in.PRBody
			if strings.TrimSpace(prTitle) == "" {
				prTitle = strings.SplitN(out.Message, "\n", 2)[0]
			}
			if strings.TrimSpace(prBody) == "" {
				prBody = out.Plan.Summary
			}
			var pr PullRequestPlan
			pr, out.Err = PreparePullRequestForNewBranch(ctx, in.Root, out.Push, prTitle, prBody, in.PRDraft, in.Branch)
			out.PR = &pr
		}
		if out.Err == nil {
			var pushPlan *PushPlan
			if in.Push {
				pushPlan = &out.Push
			}
			out.Stack, out.Err = PrepareStack(ctx, in.Root, &out.Plan, out.Message, pushPlan, out.PR)
		}
		if progress != nil {
			phase := in.DonePhase
			if out.Err != nil {
				phase = in.FailedPhase
				progress.RecordFailureDetails("", out.Err)
			}
			progress.Finish(phase, out.Err != nil)
		}
		if onDone != nil {
			onDone(out)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// ProgressOperationOutcome describes the outcome of a mutating Git operation.
type ProgressOperationOutcome struct {
	Text          string
	RepositoryURL string
	Err           error
	Committed     bool
	Stack         *StackResult
}

// ProgressOperationPhases carries localized terminal progress phases for
// StartProgressOperation.
type ProgressOperationPhases struct {
	Done                string
	Failed              string
	PartialCommitFailed string
}

// StartProgressOperation runs a mutating Git operation in the background,
// recording bounded verbatim failure diagnostics and repository links on
// progress before delivering the outcome.
func StartProgressOperation(timeout time.Duration, progress *Progress, phases ProgressOperationPhases, run func(context.Context) ProgressOperationOutcome, onDone func(ProgressOperationOutcome)) {
	go func() {
		base := context.Background()
		if progress != nil {
			base = WithProgress(base, progress)
		}
		ctx, cancel := context.WithTimeout(base, timeout)
		defer cancel()
		result := run(ctx)
		if progress != nil {
			phase := phases.Done
			if result.Err != nil {
				phase = phases.Failed
			}
			if result.Committed && result.Err != nil {
				phase = phases.PartialCommitFailed
			}
			if result.Err != nil {
				progress.RecordFailureDetails(result.Text, result.Err)
			} else if result.Text != "" {
				progress.SetDetails(result.Text)
			}
			if result.Err == nil && result.RepositoryURL != "" {
				progress.SetRepositoryAction(result.RepositoryURL)
			}
			progress.Finish(phase, result.Err != nil)
		}
		if onDone != nil {
			onDone(result)
		}
	}()
}

// StartStashListRead enumerates repository stashes asynchronously.
func StartStashListRead(timeout time.Duration, root string, read func(context.Context, string) ([]StashEntry, error), notifyOnCancel bool, onDone func([]StashEntry, error)) AsyncTask {
	if read == nil {
		read = ListStashes
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		entries, err := read(ctx, root)
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(entries, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// StartCommitListRead reads a page of commit history asynchronously.
func StartCommitListRead(timeout time.Duration, root string, limit, skip int, read func(context.Context, string, int, int) ([]CommitEntry, bool, error), notifyOnCancel bool, onDone func([]CommitEntry, bool, error)) AsyncTask {
	if read == nil {
		read = ListCommits
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		entries, hasMore, err := read(ctx, root, limit, skip)
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(entries, hasMore, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// StartCommitDetailRead reads full metadata and body for a single commit asynchronously.
func StartCommitDetailRead(timeout time.Duration, root, hash string, read func(context.Context, string, string) (CommitDetail, error), notifyOnCancel bool, onDone func(CommitDetail, error)) AsyncTask {
	if read == nil {
		read = GetCommitDetailContext
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		detail, err := read(ctx, root, hash)
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(detail, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// StartHeadCommitMessageRead reads the HEAD commit message asynchronously.
func StartHeadCommitMessageRead(timeout time.Duration, root string, read func(context.Context, string) (string, error), notifyOnCancel bool, onDone func(string, error)) AsyncTask {
	if read == nil {
		read = ReadHeadCommitMessage
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		msg, err := read(ctx, root)
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(msg, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

func contextWithOptionalTimeout(timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(context.Background(), timeout)
	}
	return context.WithCancel(context.Background())
}
