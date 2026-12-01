package git

import (
	"context"
	"errors"
	"strings"
	"time"
)

// WorkbenchReloadOps provides repository inspection operations for
// StartWorkbenchReload; nil fields default to this package's implementations.
type WorkbenchReloadOps struct {
	IsRepository    func(root string) bool
	Changes         func(root string) ([]Change, error)
	CheckLargeFiles func(root string) ([]LargeFile, error)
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
func StartWorkbenchReload(timeout time.Duration, root string, ops WorkbenchReloadOps, onDone func(WorkbenchReloadResult)) context.CancelFunc {
	if ops.IsRepository == nil {
		ops.IsRepository = IsRepository
	}
	if ops.Changes == nil {
		ops.Changes = Changes
	}
	if ops.CheckLargeFiles == nil {
		ops.CheckLargeFiles = CheckLargeFiles
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	go func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		repo := ops.IsRepository(root)
		if ctx.Err() != nil {
			return
		}
		changes, err := ops.Changes(root)
		if ctx.Err() != nil {
			return
		}
		var large []LargeFile
		var scanErr error
		if repo && err == nil {
			large, scanErr = ops.CheckLargeFiles(root)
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
	return cancel
}

// StartBranchListRead enumerates repository branches asynchronously.
// When notifyOnCancel is true, onDone is invoked even if ctx was canceled so
// channel-backed callers never deadlock; otherwise canceled reads drop silently.
func StartBranchListRead(timeout time.Duration, root string, read func(context.Context, string) ([]Branch, error), notifyOnCancel bool, onDone func([]Branch, error)) context.CancelFunc {
	if read == nil {
		read = BranchesContext
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	go func() {
		defer cancel()
		branches, err := read(ctx, root)
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(branches, err)
		}
	}()
	return cancel
}

// StartRepositoryStatusRead reads repository branch/dirty/upstream metadata
// asynchronously.
func StartRepositoryStatusRead(timeout time.Duration, root string, read func(context.Context, string) (RepositoryStatus, error), onDone func(RepositoryStatus, error)) context.CancelFunc {
	if read == nil {
		read = ReadRepositoryStatus
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	go func() {
		defer cancel()
		status, err := read(ctx, root)
		if onDone != nil {
			onDone(status, err)
		}
	}()
	return cancel
}

// DiffReadSpec identifies the diff scope to compute in StartDiffRead.
type DiffReadSpec struct {
	Root        string
	Path        string
	BaseRef     string
	Staged      bool
	AgainstHEAD bool
}

// DiffReadOps supplies diff execution functions for StartDiffRead.
type DiffReadOps struct {
	CompareBranch func(ctx context.Context, root, path, baseRef string) (string, error)
	DiffHEAD      func(root, relPath string) (string, error)
	DiffScope     func(root, relPath string, staged bool) (string, error)
}

// StartDiffRead computes a Git diff in the background and optionally transforms
// its raw output before invoking onDone.
func StartDiffRead[T any](timeout time.Duration, spec DiffReadSpec, ops DiffReadOps, notifyOnCancel bool, transform func(out string, err error) T, onDone func(T)) context.CancelFunc {
	if ops.CompareBranch == nil {
		ops.CompareBranch = CompareBranch
	}
	if ops.DiffHEAD == nil {
		ops.DiffHEAD = DiffHEAD
	}
	if ops.DiffScope == nil {
		ops.DiffScope = DiffScope
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	go func() {
		defer cancel()
		if !notifyOnCancel && ctx.Err() != nil {
			return
		}
		var out string
		var err error
		if spec.BaseRef != "" {
			out, err = ops.CompareBranch(ctx, spec.Root, spec.Path, spec.BaseRef)
		} else if spec.AgainstHEAD {
			out, err = ops.DiffHEAD(spec.Root, spec.Path)
		} else {
			out, err = ops.DiffScope(spec.Root, spec.Path, spec.Staged)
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
	return cancel
}

// StartDiscardPrepare computes a discard impact plan asynchronously.
func StartDiscardPrepare(timeout time.Duration, root, path string, prepare func(string, string) (DiscardPlan, error), onDone func(DiscardPlan, error)) context.CancelFunc {
	if prepare == nil {
		prepare = PrepareDiscard
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	go func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		plan, err := prepare(root, path)
		if ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(plan, err)
		}
	}()
	return cancel
}

// StartPublishPrepare resolves a repository publish target asynchronously.
func StartPublishPrepare(timeout time.Duration, root string, input PublishInput, prepare func(string, PublishInput) (PublishInput, error), onDone func(PublishInput, error)) context.CancelFunc {
	if prepare == nil {
		prepare = PreparePublish
	}
	ctx, cancel := contextWithOptionalTimeout(timeout)
	go func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		resolved, err := prepare(root, input)
		if ctx.Err() != nil {
			return
		}
		if onDone != nil {
			onDone(resolved, err)
		}
	}()
	return cancel
}

// PRGenerationPhases carries localized terminal progress phases for
// StartPRGeneration.
type PRGenerationPhases struct {
	Done   string
	Failed string
}

// StartPRGeneration generates pull-request title and body copy asynchronously
// and finalizes progress.
func StartPRGeneration(timeout time.Duration, root string, progress *Progress, phases PRGenerationPhases, onDone func(GeneratedPRContent, error)) context.CancelFunc {
	ctx, cancel := contextWithOptionalTimeout(timeout)
	if progress != nil {
		ctx = WithProgress(ctx, progress)
	}
	go func() {
		defer cancel()
		result, err := GeneratePullRequestContent(ctx, root)
		if progress != nil {
			phase := phases.Done
			if err != nil {
				phase = phases.Failed
			}
			progress.Finish(phase, err != nil)
		}
		if onDone != nil {
			onDone(result, err)
		}
	}()
	return cancel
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
func StartRemotePreparation(timeout time.Duration, progress *Progress, in RemotePreparationInput, onDone func(RemotePreparationOutput)) context.CancelFunc {
	ctx, cancel := contextWithOptionalTimeout(timeout)
	if progress != nil {
		ctx = WithProgress(ctx, progress)
	}
	go func() {
		defer cancel()
		out := RemotePreparationOutput{}
		out.Push, out.Err = PreparePush(in.Root)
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
			}
			progress.Finish(phase, out.Err != nil)
		}
		if onDone != nil {
			onDone(out)
		}
	}()
	return cancel
}

// CommitPreparationInput configures StartCommitPreparation.
type CommitPreparationInput struct {
	Root                   string
	Paths                  []string
	Branch                 string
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
func StartCommitPreparation(timeout time.Duration, progress *Progress, in CommitPreparationInput, onDone func(CommitPreparationOutput)) context.CancelFunc {
	ctx, cancel := contextWithOptionalTimeout(timeout)
	if progress != nil {
		ctx = WithProgress(ctx, progress)
	}
	paths := append([]string(nil), in.Paths...)
	go func() {
		defer cancel()
		out := CommitPreparationOutput{Message: in.Message}
		out.Plan, out.Err = PrepareSelectedCommit(ctx, in.Root, paths, in.Branch)
		if out.Err == nil && len(out.Plan.LargeFiles) > 0 && !in.LargeAcknowledged {
			out.Err = errors.New("selected file size changed; refresh and review the large-file warning")
		}
		if out.Err == nil && strings.TrimSpace(in.Message) == "" {
			if progress != nil {
				progress.Phase(in.GeneratingMessagePhase)
			}
			var generated GeneratedCommitMessage
			generated, out.Err = GenerateSelectedCommitMessage(ctx, in.Root, out.Plan)
			out.Message, out.Source = generated.Text(), generated.Source
		}
		if out.Err == nil && in.Push {
			if in.Branch != "" {
				out.Push, out.Err = PreparePushForNewBranch(in.Root, in.Branch)
			} else {
				out.Push, out.Err = PreparePush(in.Root)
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
			}
			progress.Finish(phase, out.Err != nil)
		}
		if onDone != nil {
			onDone(out)
		}
	}()
	return cancel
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
			details := result.Text
			if result.Err != nil {
				if details != "" {
					details += "\n"
				}
				details += result.Err.Error()
			}
			if details != "" {
				progress.SetDetails(details)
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

func contextWithOptionalTimeout(timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(context.Background(), timeout)
	}
	return context.WithCancel(context.Background())
}
