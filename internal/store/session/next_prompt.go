package session

import (
	"context"
	"sync"
	"sync/atomic"
	"whaleisle/internal/dsh"
)

// NextPromptSuggestion is transient and belongs to one visible composer.
type NextPromptSuggestion struct {
	SessionID string
	Turn, Seq float64
	Text      string
}

type nextPromptRequest struct {
	client       *dsh.Client
	sessionID    string
	completedSeq float64
	generation   uint64
	loopGen      uint64
	ctx          context.Context
	cancel       context.CancelFunc
	result       NextPromptSuggestion
}

type completedSeqMemoKey struct {
	sessionID     string
	generation    uint64
	historyRev    uint64
	count         int
	tailID        string
	tailSeq       float64
	tailEventType string
}

type nextPromptState struct {
	request    *nextPromptRequest
	hasRequest atomic.Bool
	eligible   atomic.Bool
	loopGen    uint64
	loopStop   chan struct{}
	wakeOnce   sync.Once
	wake       chan struct{}
	published  atomic.Pointer[NextPromptSuggestion]
	accepted   map[string]float64
	// completedSeqMemo caches the latest turn/end scan keyed by session,
	// follow generation, history revision, and tail message identity so
	// reconciliations stay O(1) unless the transcript actually changes.
	completedSeqMemo      float64
	completedSeqMemoKey   completedSeqMemoKey
	completedSeqMemoValid bool
}

func (s *Store) nextPromptWake() chan struct{} {
	s.nextPrompt.wakeOnce.Do(func() {
		s.nextPrompt.wake = make(chan struct{}, 1)
	})
	return s.nextPrompt.wake
}

func (s *Store) publishNextPromptLocked(sugg NextPromptSuggestion) {
	if sugg.Text == "" {
		s.nextPrompt.published.Store(nil)
		return
	}
	cp := sugg
	s.nextPrompt.published.Store(&cp)
}

func (s *Store) clearNextPromptLocked() {
	s.nextPrompt.completedSeqMemoValid = false
	s.nextPrompt.published.Store(nil)
	if s.nextPrompt.request == nil {
		// Nothing to clear: the empty-state call runs while the transcript is not
		// shown, and advancing the revision there rebuilt every following frame.
		return
	}
	s.invalidateViewLocked()
	s.nextPrompt.request.cancel()
	s.nextPrompt.request = nil
	s.nextPrompt.hasRequest.Store(false)
}

// NextPromptSnapshot returns the latest published next-prompt suggestion in
// O(1) without locking or triggering/cancelling any RPC. Callers on the UI
// draw path read this snapshot instead of driving request lifecycles inline.
func (s *Store) NextPromptSnapshot() NextPromptSuggestion {
	if p := s.nextPrompt.published.Load(); p != nil {
		return *p
	}
	return NextPromptSuggestion{}
}

// SetNextPromptEligible updates whether the visible composer surface is
// eligible to display a next-prompt suggestion. Steady frames with unchanged
// eligibility perform a single atomic load and never lock or start/cancel RPCs
// inline; edges serialize with async RPC publication under s.mu and wake
// RunNextPromptLoop.
func (s *Store) SetNextPromptEligible(eligible bool) {
	if s.nextPrompt.eligible.Load() == eligible {
		return
	}
	s.mu.Lock()
	prev := s.nextPrompt.eligible.Swap(eligible)
	if !eligible {
		// Serialized with the RPC completion goroutine under s.mu so an
		// in-flight response cannot re-publish after the composer became
		// ineligible.
		s.nextPrompt.published.Store(nil)
	}
	s.mu.Unlock()
	if prev == eligible {
		return
	}
	select {
	case s.nextPromptWake() <- struct{}{}:
	default:
	}
}

// RunNextPromptLoop owns the asynchronous conversation.next-prompt RPC
// lifecycle outside the UI draw path. It reacts to store mutations (Changed)
// and composer eligibility edges (SetNextPromptEligible), and cancels any
// in-flight request when ctx ends unless a newer Host generation has already
// superseded this loop on the same Store.
func (s *Store) RunNextPromptLoop(ctx context.Context) {
	wake := s.nextPromptWake()
	s.mu.Lock()
	if s.nextPrompt.loopStop != nil {
		close(s.nextPrompt.loopStop)
	}
	s.nextPrompt.loopGen++
	gen := s.nextPrompt.loopGen
	stop := make(chan struct{})
	s.nextPrompt.loopStop = stop
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if s.nextPrompt.loopGen == gen {
			s.clearNextPromptLocked()
			s.nextPrompt.loopStop = nil
		}
		s.mu.Unlock()
	}()

	for {
		s.mu.Lock()
		current := s.nextPrompt.loopGen == gen
		if current && s.viewChanged == nil {
			s.viewChanged = make(chan struct{})
		}
		changed := s.viewChanged
		s.mu.Unlock()
		if !current || ctx.Err() != nil {
			return
		}
		s.reconcileNextPromptForGen(ctx, s.nextPrompt.eligible.Load(), gen)
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-wake:
		case <-changed:
		}
	}
}

func (s *Store) completedTurnEndSeqKeyLocked() completedSeqMemoKey {
	key := completedSeqMemoKey{
		sessionID:  s.selectedID,
		generation: s.followGeneration,
		historyRev: s.historyRev,
		count:      len(s.messages),
	}
	if n := len(s.messages); n > 0 {
		tail := s.messages[n-1]
		key.tailID = tail.ID
		key.tailSeq = tail.Seq
		key.tailEventType = tail.EventType
	}
	return key
}

func (s *Store) completedTurnEndSeqLocked() (float64, completedSeqMemoKey) {
	key := s.completedTurnEndSeqKeyLocked()
	if s.nextPrompt.completedSeqMemoValid && s.nextPrompt.completedSeqMemoKey == key {
		return s.nextPrompt.completedSeqMemo, key
	}
	completedSeq := float64(0)
	for _, message := range s.messages {
		if message.EventType == "turn/end" && message.Seq > completedSeq {
			completedSeq = message.Seq
		}
	}
	s.nextPrompt.completedSeqMemo = completedSeq
	s.nextPrompt.completedSeqMemoKey = key
	s.nextPrompt.completedSeqMemoValid = true
	return completedSeq, key
}

// SyncNextPrompt tracks the same empty, idle composer lifetime as InputBar.
// An accepted suggestion stays consumed for its completed turn.
func (s *Store) SyncNextPrompt(ctx context.Context, eligible bool) NextPromptSuggestion {
	s.mu.Lock()
	s.nextPrompt.eligible.Store(eligible)
	if !eligible {
		s.nextPrompt.published.Store(nil)
	}
	s.mu.Unlock()
	return s.reconcileNextPromptForGen(ctx, eligible, 0)
}

func (s *Store) reconcileNextPromptForGen(ctx context.Context, eligible bool, gen uint64) NextPromptSuggestion {
	if gen == 0 && !eligible && !s.nextPrompt.hasRequest.Load() {
		return NextPromptSuggestion{}
	}
	s.mu.Lock()
	if gen != 0 && s.nextPrompt.loopGen != gen {
		s.mu.Unlock()
		return NextPromptSuggestion{}
	}
	client, id := s.client, s.selectedID
	if !eligible || !s.nextPrompt.eligible.Load() || ctx.Err() != nil || client == nil || !s.nextPromptSessionEligibleLocked() {
		s.clearNextPromptLocked()
		s.mu.Unlock()
		return NextPromptSuggestion{}
	}
	completedSeq, memoKey := s.completedTurnEndSeqLocked()
	current := s.nextPrompt.request
	if current != nil &&
		(gen == 0 || current.loopGen == gen) &&
		(current.ctx == nil || current.ctx.Err() == nil) &&
		current.client == client &&
		current.sessionID == id &&
		current.generation == s.followGeneration &&
		current.completedSeq == completedSeq {
		result := current.result
		s.publishNextPromptLocked(result)
		s.mu.Unlock()
		return result
	}
	s.clearNextPromptLocked()
	s.nextPrompt.completedSeqMemo = completedSeq
	s.nextPrompt.completedSeqMemoKey = memoKey
	s.nextPrompt.completedSeqMemoValid = true
	requestCtx, cancel := context.WithCancel(ctx)
	request := &nextPromptRequest{
		client:       client,
		sessionID:    id,
		generation:   s.followGeneration,
		completedSeq: completedSeq,
		loopGen:      gen,
		ctx:          requestCtx,
		cancel:       cancel,
	}
	s.nextPrompt.request = request
	s.nextPrompt.hasRequest.Store(true)
	s.mu.Unlock()
	go func() {
		result, err := client.NextPrompt(requestCtx, id)
		s.mu.Lock()
		if requestCtx.Err() != nil || (gen != 0 && s.nextPrompt.loopGen != gen) || !s.nextPrompt.eligible.Load() || s.nextPrompt.request != request || s.client != client || s.selectedID != id || s.followGeneration != request.generation || !s.nextPromptSessionEligibleLocked() {
			s.mu.Unlock()
			return
		}
		if err == nil && result.Text != nil && result.Seq != nil && result.Turn != nil {
			accepted, seen := s.nextPrompt.accepted[id]
			if !seen || accepted != *result.Seq {
				request.result = NextPromptSuggestion{SessionID: id, Turn: *result.Turn, Seq: *result.Seq, Text: *result.Text}
				s.publishNextPromptLocked(request.result)
			}
		}
		s.mu.Unlock()
		s.fire()
	}()
	return NextPromptSuggestion{}
}

// AcceptNextPrompt consumes the displayed suggestion without submitting a turn.
func (s *Store) AcceptNextPrompt(suggestion NextPromptSuggestion) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	request := s.nextPrompt.request
	if request == nil || (request.ctx != nil && request.ctx.Err() != nil) || request.client != s.client || request.sessionID != s.selectedID || request.generation != s.followGeneration || request.result != suggestion || !s.nextPromptSessionEligibleLocked() {
		return ""
	}
	if s.nextPrompt.accepted == nil {
		s.nextPrompt.accepted = map[string]float64{}
	}
	s.nextPrompt.accepted[s.selectedID] = suggestion.Seq
	request.result = NextPromptSuggestion{}
	s.nextPrompt.published.Store(nil)
	return suggestion.Text
}

// The native frame owns draft/popup and interaction gates; the Store checks the
// current Session again at asynchronous completion and acceptance, like the
// original aborted effect and keyboard.snapshot checks. A retained suggestion
// must not cross a reopen of the same ID or a managed-presentation transition.
func (s *Store) nextPromptSessionEligibleLocked() bool {
	if s.selectedID == "" || !s.historyReady || s.historyLoading || s.historyFault != nil || s.promptBusy || s.composerPromptBusyLocked() || s.composerPendingForSelectedLocked() || s.historyBranchBusy || s.turnStartMs > 0 {
		return false
	}
	for _, item := range s.items {
		if item.SessionID == s.selectedID {
			return !item.Running && !item.Blank && item.Origin != "subagent" && (item.Presentation == nil || item.Presentation.Composer != "managed")
		}
	}
	return false
}
