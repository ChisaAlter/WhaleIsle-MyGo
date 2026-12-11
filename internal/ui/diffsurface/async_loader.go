package diffsurface

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"whaleisle/internal/errcopy"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
)

const (
	asyncGitReadTimeout        = 15 * time.Second
	defaultDiffCacheMaxEntries = 32
	defaultDiffCacheMaxBytes   = 32 << 20 // 32 MiB
)

type diffsurfaceGitOps struct {
	isRepository        func(root string) bool
	changes             func(root string) ([]git.Change, error)
	checkLargeFiles     func(root string) ([]git.LargeFile, error)
	diffHEAD            func(root, relPath string) (string, error)
	diffScope           func(root, relPath string, staged bool) (string, error)
	compareBranch       func(ctx context.Context, root, path, baseRef string) (string, error)
	branchesContext     func(ctx context.Context, root string) ([]git.Branch, error)
	readRepoStatus      func(ctx context.Context, root string) (git.RepositoryStatus, error)
	stagePaths          func(root string, paths ...string) (string, error)
	unstagePaths        func(root string, paths ...string) (string, error)
	stageHunk           func(root, path, patch string) error
	unstageHunk         func(root, path, patch string) error
	prepareDiscard      func(root, path string) (git.DiscardPlan, error)
	discardReviewed     func(root string, plan git.DiscardPlan) error
	prepareDiscardHunk  func(root, path, patch string) (git.HunkDiscardPlan, error)
	discardHunkReviewed func(root string, plan git.HunkDiscardPlan) error
	preparePublish      func(root string, input git.PublishInput) (git.PublishInput, error)
}

var gitOps = defaultDiffsurfaceGitOps()

func defaultDiffsurfaceGitOps() diffsurfaceGitOps {
	return diffsurfaceGitOps{
		// Leave context-unaware read/prep hooks nil by default so desktop/git
		// runs its context-aware implementations and ClosePane cancellation
		// terminates in-flight git subprocesses immediately. Tests override
		// individual hooks via withTestGitOps.
		compareBranch:   git.CompareBranch,
		branchesContext: git.BranchesContext,
		readRepoStatus:  git.ReadRepositoryStatus,
		stagePaths:      git.StagePaths,
		unstagePaths:    git.UnstagePaths,
		stageHunk:       git.StageHunk,
		unstageHunk:     git.UnstageHunk,
		discardReviewed: func(root string, plan git.DiscardPlan) error {
			_, err := git.DiscardReviewed(root, plan)
			return err
		},
		discardHunkReviewed: git.DiscardHunkReviewed,
	}
}

type reloadRequest struct {
	root   string
	gen    uint64
	seq    uint64
	cancel context.CancelFunc
}

type reloadResult struct {
	root       string
	gen        uint64
	seq        uint64
	repo       bool
	changes    []git.Change
	err        error
	largeFiles []git.LargeFile
	scanErr    error
}

type diffRequestKey struct {
	root        string
	gen         uint64
	path        string
	baseRef     string
	staged      bool
	againstHEAD bool
}

type diffRequest struct {
	key    diffRequestKey
	seq    uint64
	cancel context.CancelFunc
}

type diffCacheEntry struct {
	text     string
	errMsg   string
	seq      uint64
	prepared *preparedPatchDoc
	bytes    int
}

type diffResult struct {
	key      diffRequestKey
	seq      uint64
	text     string
	errMsg   string
	prepared *preparedPatchDoc
}

type compareBranchesRequest struct {
	root   string
	gen    uint64
	seq    uint64
	cancel context.CancelFunc
}

type compareBranchesResult struct {
	root     string
	gen      uint64
	seq      uint64
	branches []git.Branch
	err      error
}

type discardPrepRequest struct {
	root   string
	gen    uint64
	seq    uint64
	path   string
	cancel context.CancelFunc
}

type discardPrepResult struct {
	root string
	gen  uint64
	seq  uint64
	plan git.DiscardPlan
	err  error
}

type hunkDiscardPrepRequest struct {
	root   string
	gen    uint64
	seq    uint64
	path   string
	patch  string
	cancel context.CancelFunc
}

type hunkDiscardPrepResult struct {
	root string
	gen  uint64
	seq  uint64
	plan git.HunkDiscardPlan
	err  error
}

type publishPrepRequest struct {
	root   string
	gen    uint64
	seq    uint64
	cancel context.CancelFunc
}

type publishPrepResult struct {
	root  string
	gen   uint64
	seq   uint64
	input git.PublishInput
	err   error
}

// workbenchLoader owns all background single-flight git reads and generation
// fences via a heap pointer so value copies of Workbench (e.g. frame state
// snapshots) never embed a sync.Mutex value.
type workbenchLoader struct {
	mu         sync.Mutex
	closed     bool
	generation uint64
	root       string
	invalidate func()

	reloadSeq      uint64
	reloadInFlight *reloadRequest
	reloadPending  *reloadResult
	reloadReadyGen uint64

	diffSeq             uint64
	diffInFlight        *diffRequest
	diffPending         *diffResult
	diffCache           map[diffRequestKey]diffCacheEntry
	diffCacheOrder      []diffRequestKey
	diffCacheBytes      int
	diffCacheMaxEntries int
	diffCacheMaxBytes   int

	compareBranchesSeq      uint64
	compareBranchesInFlight *compareBranchesRequest
	compareBranchesPending  *compareBranchesResult
	compareBranchesReadyGen uint64

	discardPrepSeq      uint64
	discardPrepInFlight *discardPrepRequest
	discardPrepPending  *discardPrepResult

	hunkDiscardPrepSeq      uint64
	hunkDiscardPrepInFlight *hunkDiscardPrepRequest
	hunkDiscardPrepPending  *hunkDiscardPrepResult

	publishPrepSeq      uint64
	publishPrepInFlight *publishPrepRequest
	publishPrepPending  *publishPrepResult

	// tasks tracks all cancellable background read/preparation workflows
	// started for this workbench (including superseded ones still winding down)
	// so close() can cancel and deterministically drain them before returning.
	tasks map[<-chan struct{}]git.AsyncTask
}

func newWorkbenchLoader() *workbenchLoader {
	return &workbenchLoader{
		generation: 1,
		diffCache:  map[diffRequestKey]diffCacheEntry{},
		tasks:      map[<-chan struct{}]git.AsyncTask{},
	}
}

func (w *Workbench) ensureLoader() *workbenchLoader {
	if w == nil {
		return nil
	}
	if w.loader == nil {
		w.loader = newWorkbenchLoader()
	}
	return w.loader
}

func (l *workbenchLoader) cancelAllLocked() {
	if l.reloadInFlight != nil {
		l.reloadInFlight.cancel()
		l.reloadInFlight = nil
	}
	l.reloadPending = nil
	l.reloadReadyGen = 0

	if l.diffInFlight != nil {
		l.diffInFlight.cancel()
		l.diffInFlight = nil
	}
	l.diffPending = nil
	l.clearDiffCacheLocked()

	if l.compareBranchesInFlight != nil {
		l.compareBranchesInFlight.cancel()
		l.compareBranchesInFlight = nil
	}
	l.compareBranchesPending = nil
	l.compareBranchesReadyGen = 0

	if l.discardPrepInFlight != nil {
		l.discardPrepInFlight.cancel()
		l.discardPrepInFlight = nil
	}
	l.discardPrepPending = nil

	if l.hunkDiscardPrepInFlight != nil {
		l.hunkDiscardPrepInFlight.cancel()
		l.hunkDiscardPrepInFlight = nil
	}
	l.hunkDiscardPrepPending = nil

	if l.publishPrepInFlight != nil {
		l.publishPrepInFlight.cancel()
		l.publishPrepInFlight = nil
	}
	l.publishPrepPending = nil
}

func estimateDiffCacheEntryBytes(entry diffCacheEntry) int {
	n := len(entry.text) + len(entry.errMsg)
	if p := entry.prepared; p != nil {
		n += len(p.files)*128 + len(p.items)*96
		for _, f := range p.files {
			n += len(f.Path) + len(f.Rows)*64 + len(f.uniLines)*64
		}
	}
	if n < 1 {
		return 1
	}
	return n
}

func (l *workbenchLoader) diffCacheLimitsLocked() (maxEntries, maxBytes int) {
	maxEntries = l.diffCacheMaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultDiffCacheMaxEntries
	}
	maxBytes = l.diffCacheMaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultDiffCacheMaxBytes
	}
	return maxEntries, maxBytes
}

func (l *workbenchLoader) clearDiffCacheLocked() {
	clear(l.diffCache)
	l.diffCacheOrder = nil
	l.diffCacheBytes = 0
}

func (l *workbenchLoader) removeDiffCacheOrderLocked(key diffRequestKey) {
	for i, k := range l.diffCacheOrder {
		if k == key {
			copy(l.diffCacheOrder[i:], l.diffCacheOrder[i+1:])
			l.diffCacheOrder = l.diffCacheOrder[:len(l.diffCacheOrder)-1]
			return
		}
	}
}

func (l *workbenchLoader) touchDiffCacheKeyLocked(key diffRequestKey) {
	n := len(l.diffCacheOrder)
	if n > 0 && l.diffCacheOrder[n-1] == key {
		return
	}
	for i, k := range l.diffCacheOrder {
		if k == key {
			copy(l.diffCacheOrder[i:], l.diffCacheOrder[i+1:])
			l.diffCacheOrder[n-1] = key
			return
		}
	}
}

func (l *workbenchLoader) deleteDiffCacheKeyLocked(key diffRequestKey) {
	if old, ok := l.diffCache[key]; ok {
		l.diffCacheBytes -= old.bytes
		if l.diffCacheBytes < 0 {
			l.diffCacheBytes = 0
		}
		delete(l.diffCache, key)
		l.removeDiffCacheOrderLocked(key)
	}
}

func (l *workbenchLoader) putDiffCacheLocked(key diffRequestKey, entry diffCacheEntry) {
	entry.bytes = estimateDiffCacheEntryBytes(entry)
	l.deleteDiffCacheKeyLocked(key)
	maxEntries, maxBytes := l.diffCacheLimitsLocked()
	if entry.bytes > maxBytes {
		l.clearDiffCacheLocked()
		return
	}
	if l.diffCache == nil {
		l.diffCache = map[diffRequestKey]diffCacheEntry{}
	}
	for len(l.diffCacheOrder) > 0 && (len(l.diffCache) >= maxEntries || l.diffCacheBytes+entry.bytes > maxBytes) {
		oldest := l.diffCacheOrder[0]
		l.diffCacheOrder = l.diffCacheOrder[1:]
		if old, ok := l.diffCache[oldest]; ok {
			l.diffCacheBytes -= old.bytes
			if l.diffCacheBytes < 0 {
				l.diffCacheBytes = 0
			}
			delete(l.diffCache, oldest)
		}
	}
	l.diffCache[key] = entry
	l.diffCacheOrder = append(l.diffCacheOrder, key)
	l.diffCacheBytes += entry.bytes
}

func (l *workbenchLoader) switchRoot(root string, invalidate func()) uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		l.closed = false
	}
	if invalidate != nil {
		l.invalidate = invalidate
	}
	if l.root != root {
		l.generation++
		if l.generation == 0 {
			l.generation = 1
		}
		l.root = root
		l.cancelAllLocked()
	}
	return l.generation
}

func (l *workbenchLoader) bind(root string) uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.generation == 0 {
		l.generation = 1
	}
	if l.root != root {
		l.generation++
		if l.generation == 0 {
			l.generation = 1
		}
		l.root = root
		l.cancelAllLocked()
	}
	return l.generation
}

func (l *workbenchLoader) currentGen() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

func (l *workbenchLoader) currentRoot() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.root
}

func (l *workbenchLoader) notify() {
	l.mu.Lock()
	inv := l.invalidate
	closed := l.closed
	l.mu.Unlock()
	if !closed && inv != nil {
		inv()
	}
}

func (l *workbenchLoader) pruneTasksLocked() {
	for ch := range l.tasks {
		select {
		case <-ch:
			delete(l.tasks, ch)
		default:
		}
	}
}

func (l *workbenchLoader) trackLocked(task git.AsyncTask) {
	ch := task.Done()
	if ch == nil {
		return
	}
	l.pruneTasksLocked()
	if l.closed {
		task.Cancel()
	}
	if l.tasks == nil {
		l.tasks = map[<-chan struct{}]git.AsyncTask{}
	}
	l.tasks[ch] = task
}

func (w *Workbench) trackTask(task git.AsyncTask) {
	if w == nil || task.Done() == nil {
		return
	}
	l := w.ensureLoader()
	l.mu.Lock()
	if w.invalidate != nil && l.invalidate == nil {
		l.invalidate = w.invalidate
	}
	l.trackLocked(task)
	l.mu.Unlock()
}

func (l *workbenchLoader) close() {
	l.mu.Lock()
	l.closed = true
	l.generation++
	if l.generation == 0 {
		l.generation = 1
	}
	l.cancelAllLocked()
	var wait []<-chan struct{}
	for ch, task := range l.tasks {
		task.Cancel()
		select {
		case <-ch:
		default:
			wait = append(wait, ch)
		}
	}
	clear(l.tasks)
	l.mu.Unlock()
	for _, ch := range wait {
		<-ch
	}
}

// SetInvalidate stores the UI invalidation callback used when background
// loaders complete. Passing nil leaves any previously registered callback intact.
func (w *Workbench) SetInvalidate(invalidate func()) {
	w.setInvalidate(invalidate)
}

func (w *Workbench) setInvalidate(invalidate func()) {
	if w == nil || invalidate == nil {
		return
	}
	w.invalidate = invalidate
	l := w.ensureLoader()
	l.mu.Lock()
	l.invalidate = invalidate
	l.mu.Unlock()
}

func (w *Workbench) currentGen() uint64 {
	if w == nil || w.loader == nil {
		return 0
	}
	return w.loader.currentGen()
}

func (w *Workbench) bindRoot(root string) uint64 {
	if w == nil {
		return 0
	}
	l := w.ensureLoader()
	prevRoot := l.currentRoot()
	gen := l.bind(root)
	if prevRoot != root && !w.Loaded && !w.Staged && w.BaseRef == "" {
		w.AgainstHEAD = true
	}
	w.Root = root
	if w.invalidate != nil {
		l.mu.Lock()
		if l.invalidate == nil {
			l.invalidate = w.invalidate
		}
		l.mu.Unlock()
	}
	return gen
}

func (w *Workbench) hasReloadResultForRoot(root string) bool {
	if w == nil || w.loader == nil {
		return false
	}
	l := w.loader
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.root == root && l.reloadReadyGen == l.generation && l.generation != 0
}

func (w *Workbench) resetStateForRoot(root string, invalidate func()) {
	if w == nil {
		return
	}
	l := w.ensureLoader()
	operation := w.Operation
	progress := w.Progress
	w.cancelBranchList()
	w.cancelRepositoryStatus()
	w.cancelCommitPreparation()
	w.cancelRemotePreparation()
	w.CancelComparison()
	l.switchRoot(root, invalidate)
	effectiveInv := invalidate
	if effectiveInv == nil {
		l.mu.Lock()
		effectiveInv = l.invalidate
		l.mu.Unlock()
	}
	*w = Workbench{
		loader:      l,
		Root:        root,
		Operation:   operation,
		Progress:    progress,
		invalidate:  effectiveInv,
		AgainstHEAD: true,
	}
}

func (w *Workbench) isReloading(root string) bool {
	if w == nil || w.loader == nil {
		return false
	}
	l := w.loader
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reloadInFlight != nil && l.reloadInFlight.root == root && l.reloadInFlight.gen == l.generation
}

func (w *Workbench) isCompareBranchesLoading() bool {
	if w == nil || w.loader == nil {
		return false
	}
	l := w.loader
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.compareBranchesInFlight != nil && l.compareBranchesInFlight.root == w.Root && l.compareBranchesInFlight.gen == l.generation
}

func (w *Workbench) isStagingBusy() bool {
	return w != nil && w.Operation != nil && w.Operation.staging
}

func (w *Workbench) isDiscardPreparing() bool {
	if w == nil || w.loader == nil {
		return false
	}
	l := w.loader
	l.mu.Lock()
	defer l.mu.Unlock()
	fileBusy := l.discardPrepInFlight != nil && l.discardPrepInFlight.root == w.Root && l.discardPrepInFlight.gen == l.generation
	hunkBusy := l.hunkDiscardPrepInFlight != nil && l.hunkDiscardPrepInFlight.root == w.Root && l.hunkDiscardPrepInFlight.gen == l.generation
	return fileBusy || hunkBusy
}

func (w *Workbench) isPublishPreparing() bool {
	if w == nil || w.loader == nil {
		return false
	}
	l := w.loader
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.publishPrepInFlight != nil && l.publishPrepInFlight.root == w.Root && l.publishPrepInFlight.gen == l.generation
}

func (w *Workbench) requestReload(root string, force bool) {
	if w == nil {
		return
	}
	root = strings.TrimSpace(root)
	gen := w.bindRoot(root)
	if root == "" {
		w.Loaded = true
		w.Repository = false
		w.Changes = nil
		return
	}
	w.reloadRepositoryStatusForce(force)

	l := w.ensureLoader()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if !force {
		if l.reloadInFlight != nil && l.reloadInFlight.root == root && l.reloadInFlight.gen == gen {
			l.mu.Unlock()
			return
		}
		if l.reloadReadyGen == gen && l.root == root {
			l.mu.Unlock()
			return
		}
	}
	if l.reloadInFlight != nil {
		l.reloadInFlight.cancel()
		l.reloadInFlight = nil
	}
	l.reloadSeq++
	seq := l.reloadSeq
	req := &reloadRequest{root: root, gen: gen, seq: seq}
	l.reloadInFlight = req
	ops := gitOps
	task := git.StartWorkbenchReload(asyncGitReadTimeout, root, git.WorkbenchReloadOps{
		IsRepository:    ops.isRepository,
		Changes:         ops.changes,
		CheckLargeFiles: ops.checkLargeFiles,
	}, func(res git.WorkbenchReloadResult) {
		l.mu.Lock()
		valid := !l.closed && l.generation == gen && l.root == root && l.reloadInFlight == req
		if valid {
			l.reloadInFlight = nil
			l.reloadReadyGen = gen
			l.reloadPending = &reloadResult{
				root:       root,
				gen:        gen,
				seq:        seq,
				repo:       res.Repo,
				changes:    res.Changes,
				err:        res.Err,
				largeFiles: res.LargeFiles,
				scanErr:    res.ScanErr,
			}
		}
		l.mu.Unlock()
		if valid {
			l.notify()
		}
	})
	req.cancel = task.Cancel
	l.trackLocked(task)
	l.mu.Unlock()
}

func (w *Workbench) finishReload() {
	if w == nil || w.loader == nil {
		return
	}
	l := w.loader
	l.mu.Lock()
	res := l.reloadPending
	if res == nil || l.closed || res.gen != l.generation || res.root != l.root || res.root != w.Root {
		l.reloadPending = nil
		l.mu.Unlock()
		return
	}
	l.reloadPending = nil
	l.mu.Unlock()

	w.Loaded = true
	w.Repository = res.repo
	if res.err != nil {
		w.Status = errcopy.Sentence(res.err)
		w.Changes = nil
	} else {
		w.Changes = res.changes
		if w.Commit != nil {
			w.Commit.LargeFiles = res.largeFiles
			w.Commit.ScanError = ""
			if res.scanErr != nil {
				w.Commit.ScanError = errcopy.Sentence(res.scanErr)
			}
		} else if len(res.largeFiles) > 0 || res.scanErr != nil {
			s := w.commitState()
			s.LargeFiles = res.largeFiles
			if res.scanErr != nil {
				s.ScanError = errcopy.Sentence(res.scanErr)
			}
		}
	}

	// Complete deferred commit_push / commit_push_pr clean-tree redirection once
	// repository changes finish loading.
	if w.pendingCaptionAction != "" && w.pendingCaptionGen == res.gen && w.pendingCaptionRoot == res.root {
		action := w.pendingCaptionAction
		w.pendingCaptionAction = ""
		w.pendingCaptionRoot = ""
		w.pendingCaptionGen = 0
		if len(w.Changes) == 0 && (action == "commit_push" || action == "commit_push_pr") {
			w.cancelCommitPreparation()
			w.Commit = nil
			mode := "push"
			if action == "commit_push_pr" {
				mode = "pr"
			}
			w.Remote = &remoteWorkflowState{Mode: mode, Draft: true}
			if mode == "pr" {
				w.Remote.Title = strings.SplitN(w.Message, "\n", 2)[0]
			}
			if w.captionReview != nil && w.captionReview.root == res.root {
				w.captionReview.kind = "remote"
			}
		}
	}
}

func (w *Workbench) requestCompareBranches(force bool) {
	if w == nil || strings.TrimSpace(w.Root) == "" {
		return
	}
	root := w.Root
	gen := w.bindRoot(root)
	l := w.ensureLoader()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if !force {
		if l.compareBranchesInFlight != nil && l.compareBranchesInFlight.root == root && l.compareBranchesInFlight.gen == gen {
			l.mu.Unlock()
			return
		}
		if l.compareBranchesReadyGen == gen && l.root == root && w.CompareError == "" {
			l.mu.Unlock()
			return
		}
	}
	if l.compareBranchesInFlight != nil {
		l.compareBranchesInFlight.cancel()
		l.compareBranchesInFlight = nil
	}
	l.compareBranchesSeq++
	seq := l.compareBranchesSeq
	req := &compareBranchesRequest{root: root, gen: gen, seq: seq}
	l.compareBranchesInFlight = req
	ops := gitOps
	task := git.StartBranchListRead(asyncGitReadTimeout, root, ops.branchesContext, false, func(branches []git.Branch, err error) {
		l.mu.Lock()
		valid := !l.closed && l.generation == gen && l.root == root && l.compareBranchesInFlight == req
		if valid {
			l.compareBranchesInFlight = nil
			l.compareBranchesReadyGen = gen
			l.compareBranchesPending = &compareBranchesResult{
				root:     root,
				gen:      gen,
				seq:      seq,
				branches: branches,
				err:      err,
			}
		}
		l.mu.Unlock()
		if valid {
			l.notify()
		}
	})
	req.cancel = task.Cancel
	l.trackLocked(task)
	l.mu.Unlock()
}

func (w *Workbench) finishCompareBranches() {
	if w == nil || w.loader == nil {
		return
	}
	l := w.loader
	l.mu.Lock()
	res := l.compareBranchesPending
	if res == nil || l.closed || res.gen != l.generation || res.root != l.root || res.root != w.Root {
		l.compareBranchesPending = nil
		l.mu.Unlock()
		return
	}
	l.compareBranchesPending = nil
	l.mu.Unlock()

	w.CompareBranches = res.branches
	w.CompareError = ""
	if res.err != nil {
		w.CompareError = errcopy.Sentence(res.err)
	}
}

func formatDiffOutcome(out string, err error, mapNotRepo bool) (text, errMsg string) {
	if err != nil {
		if mapNotRepo && errors.Is(err, git.ErrNotRepo) {
			return "", i18n.T(i18n.KeyDiffNotRepo)
		}
		return "", errcopy.Sentence(err)
	}
	if strings.TrimSpace(out) == "" {
		return "", i18n.T(i18n.KeyDiffEmpty)
	}
	return out, ""
}

func diffKeyForWorkbench(w *Workbench, root, relPath string, gen uint64) diffRequestKey {
	key := diffRequestKey{
		root:        root,
		gen:         gen,
		path:        relPath,
		againstHEAD: true,
	}
	if w != nil {
		key.baseRef = w.BaseRef
		key.staged = w.Staged
		if w.Loaded || w.Staged || w.BaseRef != "" {
			key.againstHEAD = w.AgainstHEAD
		}
	}
	return key
}

// RequestDiffAsync starts a single-flight background diff load for
// (root, relPath) bound to w's current workspace generation and scope.
// Concurrent or repeated requests with identical scope coalesce without
// spawning duplicate git processes unless force is true.
func (w *Workbench) RequestDiffAsync(root, relPath string, force bool, invalidate func()) {
	if w == nil {
		return
	}
	if invalidate != nil {
		w.setInvalidate(invalidate)
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return
	}
	gen := w.bindRoot(root)
	key := diffKeyForWorkbench(w, root, relPath, gen)

	l := w.ensureLoader()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if !force {
		if l.diffInFlight != nil && l.diffInFlight.key == key {
			l.mu.Unlock()
			return
		}
		if _, cached := l.diffCache[key]; cached {
			l.touchDiffCacheKeyLocked(key)
			l.mu.Unlock()
			return
		}
	}
	if l.diffInFlight != nil {
		l.diffInFlight.cancel()
		l.diffInFlight = nil
	}
	if force {
		l.deleteDiffCacheKeyLocked(key)
	}
	l.diffSeq++
	seq := l.diffSeq
	req := &diffRequest{key: key, seq: seq}
	l.diffInFlight = req
	ops := gitOps
	viewSplit, viewWrap := w.View.Split, w.View.Wrap
	task := git.StartDiffRead(asyncGitReadTimeout, git.DiffReadSpec{
		Root:        key.root,
		Path:        key.path,
		BaseRef:     key.baseRef,
		Staged:      key.staged,
		AgainstHEAD: key.againstHEAD,
	}, git.DiffReadOps{
		CompareBranch: ops.compareBranch,
		DiffHEAD:      ops.diffHEAD,
		DiffScope:     ops.diffScope,
	}, false, func(out string, err error) diffCacheEntry {
		text, errMsg := formatDiffOutcome(out, err, true)
		var prepared *preparedPatchDoc
		if errMsg == "" && strings.TrimSpace(text) != "" {
			prepared = prebuildPatchDocument(text, viewSplit, viewWrap)
		}
		return diffCacheEntry{text: text, errMsg: errMsg, seq: seq, prepared: prepared}
	}, func(entry diffCacheEntry) {
		l.mu.Lock()
		valid := !l.closed && l.generation == key.gen && l.root == key.root && l.diffInFlight == req
		if valid {
			l.diffInFlight = nil
			l.putDiffCacheLocked(key, entry)
			l.diffPending = &diffResult{key: key, seq: seq, text: entry.text, errMsg: entry.errMsg, prepared: entry.prepared}
		}
		l.mu.Unlock()
		if valid {
			l.notify()
		}
	})
	req.cancel = task.Cancel
	l.trackLocked(task)
	l.mu.Unlock()
}

// PollDiffAsync checks whether a ready diff snapshot exists for (root, relPath)
// matching w's current generation and scope, returning (text, errMsg, ready, loading).
func (w *Workbench) PollDiffAsync(root, relPath string) (text, errMsg string, ready, loading bool) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", i18n.T(i18n.KeyDiffNoWorkspace), true, false
	}
	if w == nil || w.loader == nil {
		return "", "", false, false
	}
	l := w.loader
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.root != root {
		return "", "", false, false
	}
	key := diffKeyForWorkbench(w, root, relPath, l.generation)
	if res := l.diffPending; res != nil && res.key == key {
		l.diffPending = nil
		if res.prepared != nil {
			w.View.applyPrepared(res.prepared)
		}
		return res.text, res.errMsg, true, false
	}
	if entry, ok := l.diffCache[key]; ok {
		l.touchDiffCacheKeyLocked(key)
		if entry.prepared != nil {
			w.View.applyPrepared(entry.prepared)
		}
		return entry.text, entry.errMsg, true, l.diffInFlight != nil && l.diffInFlight.key == key
	}
	loading = l.diffInFlight != nil && l.diffInFlight.key == key
	return "", "", false, loading
}

// IsDiffLoading reports whether a background diff load for (root, relPath)
// matching w's current generation and scope is in progress.
func (w *Workbench) IsDiffLoading(root, relPath string) bool {
	if w == nil || w.loader == nil {
		return false
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return false
	}
	l := w.loader
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.root != root {
		return false
	}
	key := diffKeyForWorkbench(w, root, relPath, l.generation)
	return l.diffInFlight != nil && l.diffInFlight.key == key
}

// EnsureDiffAsync ensures a non-blocking diff load is started for (root, relPath)
// and populates *text and *errMsg once ready. Intended for frame callers replacing
// synchronous LoadDiff reads.
func EnsureDiffAsync(w *Workbench, root, relPath string, text, errMsg *string, invalidate func()) (loading bool) {
	root = strings.TrimSpace(root)
	if root == "" {
		if text != nil {
			*text = ""
		}
		if errMsg != nil {
			*errMsg = i18n.T(i18n.KeyDiffNoWorkspace)
		}
		return false
	}
	if w == nil {
		return defaultDiffCache.ensure(root, relPath, false, text, errMsg, invalidate)
	}
	w.RequestDiffAsync(root, relPath, false, invalidate)
	out, eMsg, ready, inflight := w.PollDiffAsync(root, relPath)
	if ready {
		if text != nil {
			*text = out
		}
		if errMsg != nil {
			*errMsg = eMsg
		}
	}
	return inflight
}

// StartDiffAsync clears current diff strings, resets branch/staged filters on w
// when present, and starts a forced non-blocking diff reload. Intended for
// click callbacks (such as frame OnShowDiff) replacing synchronous LoadDiff.
func StartDiffAsync(w *Workbench, root, relPath string, text, errMsg *string, invalidate func()) {
	if text != nil {
		*text = ""
	}
	if errMsg != nil {
		*errMsg = ""
	}
	if w != nil {
		w.CancelComparison()
		w.BaseRef = ""
		w.Staged = false
		w.AgainstHEAD = true
		w.RequestDiffAsync(root, relPath, true, invalidate)
		return
	}
	defaultDiffCache.ensure(strings.TrimSpace(root), relPath, true, text, errMsg, invalidate)
}

func (w *Workbench) invalidateDiffCache() {
	if w == nil || w.loader == nil {
		return
	}
	l := w.loader
	l.mu.Lock()
	l.clearDiffCacheLocked()
	l.diffPending = nil
	l.mu.Unlock()
}

func (w *Workbench) requestStage(m Model, ch git.Change, stage bool) {
	if w == nil || w.Operation != nil {
		return
	}
	root := strings.TrimSpace(m.WorkspaceRoot)
	if root == "" {
		return
	}
	w.bindRoot(root)
	paths := []string{ch.Path}
	if ch.Original != "" {
		paths = append(paths, ch.Original)
	}
	w.invalidateCommitReview()
	l := w.ensureLoader()
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return
	}
	label := word("正在暂存：", "Staging: ") + ch.Path
	completed := word("已暂存：", "Staged: ") + ch.Path
	if !stage {
		label = word("正在取消暂存：", "Unstaging: ") + ch.Path
		completed = word("已取消暂存：", "Unstaged: ") + ch.Path
	}
	ops := gitOps
	startGitOperation(w, label, true, func(ctx context.Context) gitOperationResult {
		if err := ctx.Err(); err != nil {
			return gitOperationResult{err: err}
		}
		var err error
		if stage {
			_, err = ops.stagePaths(root, paths...)
		} else {
			_, err = ops.unstagePaths(root, paths...)
		}
		if err != nil {
			return gitOperationResult{err: err}
		}
		return gitOperationResult{text: completed, err: err}
	})
}

func (w *Workbench) requestDiscardPrepare(m Model, path string) {
	if w == nil {
		return
	}
	root := strings.TrimSpace(m.WorkspaceRoot)
	if root == "" {
		return
	}
	gen := w.bindRoot(root)
	l := w.ensureLoader()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if l.discardPrepInFlight != nil && l.discardPrepInFlight.root == root && l.discardPrepInFlight.gen == gen && l.discardPrepInFlight.path == path {
		l.mu.Unlock()
		return
	}
	if l.discardPrepInFlight != nil {
		l.discardPrepInFlight.cancel()
		l.discardPrepInFlight = nil
	}
	l.discardPrepSeq++
	seq := l.discardPrepSeq
	req := &discardPrepRequest{root: root, gen: gen, seq: seq, path: path}
	l.discardPrepInFlight = req
	ops := gitOps
	task := git.StartDiscardPrepare(asyncGitReadTimeout, root, path, ops.prepareDiscard, func(plan git.DiscardPlan, err error) {
		l.mu.Lock()
		valid := !l.closed && l.generation == gen && l.root == root && l.discardPrepInFlight == req
		if valid {
			l.discardPrepInFlight = nil
			l.discardPrepPending = &discardPrepResult{root: root, gen: gen, seq: seq, plan: plan, err: err}
		}
		l.mu.Unlock()
		if valid {
			l.notify()
		}
	})
	req.cancel = task.Cancel
	l.trackLocked(task)
	l.mu.Unlock()

	w.Status = word("正在检查还原影响…", "Checking discard impact…")
}

func (w *Workbench) finishDiscardPrepare(m Model) {
	if w == nil || w.loader == nil {
		return
	}
	l := w.loader
	l.mu.Lock()
	res := l.discardPrepPending
	if res == nil || l.closed || res.gen != l.generation || res.root != l.root || res.root != w.Root || res.root != m.WorkspaceRoot {
		l.discardPrepPending = nil
		l.mu.Unlock()
		return
	}
	l.discardPrepPending = nil
	l.mu.Unlock()

	if res.err != nil {
		w.Status = errcopy.Sentence(res.err)
		w.Discard = nil
		return
	}
	plan := res.plan
	w.Discard = &plan
	w.Status = ""
}

func (w *Workbench) requestStageHunk(m Model, path, patch string, stage bool) {
	if w == nil || w.Operation != nil || !safePatchPath(path) || strings.TrimSpace(patch) == "" {
		return
	}
	root := strings.TrimSpace(m.WorkspaceRoot)
	if root == "" {
		return
	}
	w.bindRoot(root)
	w.invalidateCommitReview()
	w.invalidateDiffCache()
	l := w.ensureLoader()
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return
	}
	label := word("正在暂存区块：", "Staging hunk: ") + path
	completed := word("已暂存区块：", "Staged hunk: ") + path
	if !stage {
		label = word("正在取消暂存区块：", "Unstaging hunk: ") + path
		completed = word("已取消暂存区块：", "Unstaged hunk: ") + path
	}
	ops := gitOps
	startGitOperation(w, label, true, func(ctx context.Context) gitOperationResult {
		if err := ctx.Err(); err != nil {
			return gitOperationResult{err: err}
		}
		var err error
		if stage {
			err = ops.stageHunk(root, path, patch)
		} else {
			err = ops.unstageHunk(root, path, patch)
		}
		if err != nil {
			return gitOperationResult{err: err}
		}
		return gitOperationResult{text: completed}
	})
}

func (w *Workbench) requestHunkDiscardPrepare(m Model, path, patch string) {
	if w == nil || !safePatchPath(path) || strings.TrimSpace(patch) == "" {
		return
	}
	root := strings.TrimSpace(m.WorkspaceRoot)
	if root == "" {
		return
	}
	gen := w.bindRoot(root)
	l := w.ensureLoader()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if l.hunkDiscardPrepInFlight != nil && l.hunkDiscardPrepInFlight.root == root && l.hunkDiscardPrepInFlight.gen == gen && l.hunkDiscardPrepInFlight.path == path && l.hunkDiscardPrepInFlight.patch == patch {
		l.mu.Unlock()
		return
	}
	if l.hunkDiscardPrepInFlight != nil {
		l.hunkDiscardPrepInFlight.cancel()
		l.hunkDiscardPrepInFlight = nil
	}
	l.hunkDiscardPrepSeq++
	seq := l.hunkDiscardPrepSeq
	req := &hunkDiscardPrepRequest{root: root, gen: gen, seq: seq, path: path, patch: patch}
	l.hunkDiscardPrepInFlight = req
	ops := gitOps
	task := git.StartHunkDiscardPrepare(asyncGitReadTimeout, root, path, patch, ops.prepareDiscardHunk, func(plan git.HunkDiscardPlan, err error) {
		l.mu.Lock()
		valid := !l.closed && l.generation == gen && l.root == root && l.hunkDiscardPrepInFlight == req
		if valid {
			l.hunkDiscardPrepInFlight = nil
			l.hunkDiscardPrepPending = &hunkDiscardPrepResult{root: root, gen: gen, seq: seq, plan: plan, err: err}
		}
		l.mu.Unlock()
		if valid {
			l.notify()
		}
	})
	req.cancel = task.Cancel
	l.trackLocked(task)
	l.mu.Unlock()

	w.Status = word("正在检查区块还原影响…", "Checking hunk discard impact…")
}

func (w *Workbench) finishHunkDiscardPrepare(m Model) {
	if w == nil || w.loader == nil {
		return
	}
	l := w.loader
	l.mu.Lock()
	res := l.hunkDiscardPrepPending
	if res == nil || l.closed || res.gen != l.generation || res.root != l.root || res.root != w.Root || res.root != m.WorkspaceRoot {
		l.hunkDiscardPrepPending = nil
		l.mu.Unlock()
		return
	}
	l.hunkDiscardPrepPending = nil
	l.mu.Unlock()

	if res.err != nil {
		w.Status = errcopy.Sentence(res.err)
		w.HunkDiscard = nil
		return
	}
	plan := res.plan
	w.HunkDiscard = &plan
	w.Status = ""
}

func (w *Workbench) requestPublishPrepare(m Model, input git.PublishInput) {
	if w == nil {
		return
	}
	root := strings.TrimSpace(m.WorkspaceRoot)
	if root == "" {
		return
	}
	gen := w.bindRoot(root)
	l := w.ensureLoader()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if l.publishPrepInFlight != nil && l.publishPrepInFlight.root == root && l.publishPrepInFlight.gen == gen {
		l.mu.Unlock()
		return
	}
	if l.publishPrepInFlight != nil {
		l.publishPrepInFlight.cancel()
		l.publishPrepInFlight = nil
	}
	l.publishPrepSeq++
	seq := l.publishPrepSeq
	req := &publishPrepRequest{root: root, gen: gen, seq: seq}
	l.publishPrepInFlight = req
	ops := gitOps
	task := git.StartPublishPrepare(asyncGitReadTimeout, root, input, ops.preparePublish, func(resolved git.PublishInput, err error) {
		l.mu.Lock()
		valid := !l.closed && l.generation == gen && l.root == root && l.publishPrepInFlight == req
		if valid {
			l.publishPrepInFlight = nil
			l.publishPrepPending = &publishPrepResult{root: root, gen: gen, seq: seq, input: resolved, err: err}
		}
		l.mu.Unlock()
		if valid {
			l.notify()
		}
	})
	req.cancel = task.Cancel
	l.trackLocked(task)
	l.mu.Unlock()

	w.Status = word("正在核对发布目标…", "Checking publish target…")
}

func (w *Workbench) finishPublishPrepare(m Model) {
	if w == nil || w.loader == nil {
		return
	}
	l := w.loader
	l.mu.Lock()
	res := l.publishPrepPending
	if res == nil || l.closed || res.gen != l.generation || res.root != l.root || res.root != w.Root || res.root != m.WorkspaceRoot {
		l.publishPrepPending = nil
		l.mu.Unlock()
		return
	}
	l.publishPrepPending = nil
	l.mu.Unlock()

	if res.err != nil {
		w.Status = errcopy.Sentence(res.err)
		return
	}
	w.ReviewedPublish = res.input
	w.PublishReview = true
	w.Status = ""
}

func (w *Workbench) finishAsync(m Model) {
	if w == nil {
		return
	}
	w.finishReload()
	w.finishRepositoryStatus()
	w.finishCompareBranches()
	w.finishDiscardPrepare(m)
	w.finishHunkDiscardPrepare(m)
	w.finishPublishPrepare(m)
	finishComparison(m)
	finishCommitPreparation(m)
	finishRemotePreparation(m)
	finishGitOperation(m)
	applyDiffResultToModel(m)
}

func applyDiffResultToModel(m Model) {
	w := m.Workbench
	if w == nil || (m.Text == nil && m.ErrMsg == nil) {
		return
	}
	if strings.TrimSpace(m.WorkspaceRoot) == "" || w.BaseRef != "" {
		return
	}
	rel := ""
	if m.PathFilter != nil {
		rel = *m.PathFilter
	}
	if w.loader == nil {
		return
	}
	l := w.loader
	l.mu.Lock()
	res := l.diffPending
	key := diffKeyForWorkbench(w, m.WorkspaceRoot, rel, l.generation)
	if res != nil && !l.closed && res.key == key {
		l.diffPending = nil
		l.mu.Unlock()
		if m.Text != nil {
			*m.Text = res.text
		}
		if m.ErrMsg != nil {
			*m.ErrMsg = res.errMsg
		}
		return
	}
	entry, cached := l.diffCache[key]
	if cached {
		l.touchDiffCacheKeyLocked(key)
	}
	inflight := l.diffInFlight != nil && l.diffInFlight.key == key
	l.mu.Unlock()

	if cached && !inflight && (m.Text == nil || *m.Text == "") && (m.ErrMsg == nil || *m.ErrMsg == "") {
		if m.Text != nil {
			*m.Text = entry.text
		}
		if m.ErrMsg != nil {
			*m.ErrMsg = entry.errMsg
		}
	}
}

// fallbackDiffLoader handles View/EnsureDiffAsync calls when Workbench is nil.
type fallbackDiffLoader struct {
	mu       sync.Mutex
	gen      uint64
	inFlight map[diffRequestKey]*fallbackDiffReq
	cache    map[diffRequestKey]diffCacheEntry
	tasks    map[<-chan struct{}]git.AsyncTask
}

type fallbackDiffReq struct {
	key    diffRequestKey
	cancel context.CancelFunc
}

var defaultDiffCache = &fallbackDiffLoader{
	inFlight: map[diffRequestKey]*fallbackDiffReq{},
	cache:    map[diffRequestKey]diffCacheEntry{},
	tasks:    map[<-chan struct{}]git.AsyncTask{},
}

func (f *fallbackDiffLoader) reset() {
	f.mu.Lock()
	clear(f.cache)
	for k, req := range f.inFlight {
		req.cancel()
		delete(f.inFlight, k)
	}
	var wait []<-chan struct{}
	for ch, task := range f.tasks {
		task.Cancel()
		select {
		case <-ch:
		default:
			wait = append(wait, ch)
		}
	}
	clear(f.tasks)
	f.gen++
	f.mu.Unlock()
	for _, ch := range wait {
		<-ch
	}
}

func (f *fallbackDiffLoader) ensure(root, relPath string, force bool, text, errMsg *string, invalidate func()) bool {
	if root == "" {
		if text != nil {
			*text = ""
		}
		if errMsg != nil {
			*errMsg = i18n.T(i18n.KeyDiffNoWorkspace)
		}
		return false
	}
	f.mu.Lock()
	if f.gen == 0 {
		f.gen = 1
	}
	key := diffRequestKey{root: root, gen: f.gen, path: relPath, againstHEAD: true}
	if !force {
		if entry, ok := f.cache[key]; ok {
			f.mu.Unlock()
			if text != nil {
				*text = entry.text
			}
			if errMsg != nil {
				*errMsg = entry.errMsg
			}
			return false
		}
		if f.inFlight[key] != nil {
			f.mu.Unlock()
			return true
		}
	} else {
		delete(f.cache, key)
		if old := f.inFlight[key]; old != nil {
			old.cancel()
			delete(f.inFlight, key)
		}
	}
	// Bound fallback cache size to avoid unbounded memory growth.
	if len(f.cache) >= 64 {
		clear(f.cache)
	}
	req := &fallbackDiffReq{key: key}
	f.inFlight[key] = req
	ops := gitOps
	task := git.StartDiffRead(asyncGitReadTimeout, git.DiffReadSpec{
		Root:        root,
		Path:        relPath,
		AgainstHEAD: true,
	}, git.DiffReadOps{
		DiffHEAD: ops.diffHEAD,
	}, false, func(out string, err error) diffCacheEntry {
		t, e := formatDiffOutcome(out, err, true)
		var prepared *preparedPatchDoc
		if e == "" && strings.TrimSpace(t) != "" {
			prepared = prebuildPatchDocument(t, false, false)
		}
		return diffCacheEntry{text: t, errMsg: e, prepared: prepared}
	}, func(entry diffCacheEntry) {
		f.mu.Lock()
		active := f.inFlight[key] == req && f.gen == key.gen
		if active {
			delete(f.inFlight, key)
			f.cache[key] = entry
		}
		f.mu.Unlock()
		if active && invalidate != nil {
			invalidate()
		}
	})
	req.cancel = task.Cancel
	for ch := range f.tasks {
		select {
		case <-ch:
			delete(f.tasks, ch)
		default:
		}
	}
	if ch := task.Done(); ch != nil {
		f.tasks[ch] = task
	}
	f.mu.Unlock()
	return true
}
