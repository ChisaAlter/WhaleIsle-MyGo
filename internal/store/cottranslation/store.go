// Package cottranslation manages native Host-backed Chain-of-Thought
// reasoning translation, capability probing, fragment caching, and immutable
// UI snapshots.
package cottranslation

import (
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/state"
)

const maxCacheEntries = 4096

// Preferences mirrors the Host's CoT translation provider and target language.
type Preferences struct {
	Provider       string
	TargetLanguage string
}

// BlockRequest describes one expanded thinking block requesting translation.
type BlockRequest struct {
	BlockKey     string
	SessionID    string
	Body         string
	Streaming    bool
	TargetLocale string
}

// BlockState is the immutable UI-facing translation state for one thinking block.
type BlockState struct {
	SourceHash     [32]byte
	Provider       string
	TargetLanguage string
	TranslatedText string
	Translating    bool
	Failed         bool
	Complete       bool
}

// ViewState is an immutable UI-safe snapshot of the CoT translation store.
type ViewState struct {
	ClientReady        bool
	Probed             bool
	Available          bool
	MaxTextChars       int
	Preferences        Preferences
	AvailableProviders []string
	Blocks             map[string]BlockState
}

type cacheKey struct {
	provider   string
	targetLang string
	textHash   [32]byte
}

type inflightCall struct {
	done chan struct{}
	text string
	err  error
}

type activeBlock struct {
	sourceHash [32]byte
	provider   string
	targetLang string
	streaming  bool
	cancel     context.CancelFunc
}

type blockInput struct {
	body       string
	streaming  bool
	provider   string
	targetLang string
	maxChars   int
}

// Store owns Host RPC capability probing, fragment caching, in-flight
// deduplication, and Host-attachment lease fencing for CoT translation.
type Store struct {
	mu      sync.Mutex
	client  *dsh.Client
	notify  func()
	attach  state.LeaseOwner
	attachL state.Lease

	probed             bool
	available          bool
	maxTextChars       int
	preferences        Preferences
	availableProviders []string

	cache       map[cacheKey]string
	cacheOrder  []cacheKey
	inflight    map[cacheKey]*inflightCall
	blocks      map[string]BlockState
	blockInputs map[string]blockInput
	active      map[string]*activeBlock

	pub state.Published[ViewState]
}

// New returns an empty CoT translation store.
func New() *Store {
	s := &Store{
		maxTextChars: DefaultMaxTextChars,
		cache:        map[cacheKey]string{},
		inflight:     map[cacheKey]*inflightCall{},
		blocks:       map[string]BlockState{},
		blockInputs:  map[string]blockInput{},
		active:       map[string]*activeBlock{},
	}
	s.publishLocked()
	return s
}

// Published returns the current immutable ViewState without locking.
func (s *Store) Published() *state.Version[ViewState] {
	if s == nil {
		return &state.Version[ViewState]{}
	}
	if v := s.pub.Load(); v != nil {
		return v
	}
	return &state.Version[ViewState]{}
}

// Attach binds a Host dsh.Client and optional UI refresh callback, renews the
// Host-attachment lease, resets host-scoped capability state, and probes
// cotTranslation/limits in the background.
func (s *Store) Attach(client *dsh.Client, notify func()) {
	s.mu.Lock()
	s.cancelAllBlocksLocked()
	s.client = client
	s.notify = notify
	s.probed = false
	s.available = false
	s.maxTextChars = DefaultMaxTextChars
	s.preferences = Preferences{}
	s.availableProviders = nil
	s.inflight = map[cacheKey]*inflightCall{}
	s.blocks = map[string]BlockState{}
	s.blockInputs = map[string]blockInput{}
	if client == nil {
		s.attach.Retire()
		s.attachL = state.Lease{}
		s.publishLocked()
		s.mu.Unlock()
		return
	}
	lease := s.attach.Renew(context.Background())
	s.attachL = lease
	s.publishLocked()
	s.mu.Unlock()

	go s.probeLimits(client, lease)
}

// Detach retires the active Host-attachment lease and cancels all in-flight RPCs.
func (s *Store) Detach() {
	s.Attach(nil, nil)
}

// RefreshLimits re-queries cotTranslation/limits on the currently attached Host.
func (s *Store) RefreshLimits() {
	s.mu.Lock()
	client := s.client
	lease := s.attachL
	s.mu.Unlock()
	if client == nil || !lease.Valid() {
		return
	}
	go s.probeLimits(client, lease)
}

// ApplyPreferences updates active provider and target language preferences and
// invalidates active block states bound to stale settings so subsequent
// expansions translate with the new settings.
func (s *Store) ApplyPreferences(provider, targetLanguage string) {
	provider = strings.TrimSpace(provider)
	targetLanguage = strings.TrimSpace(targetLanguage)

	s.mu.Lock()
	changed := s.preferences.Provider != provider || s.preferences.TargetLanguage != targetLanguage
	s.preferences.Provider = provider
	s.preferences.TargetLanguage = targetLanguage
	if changed {
		s.cancelAllBlocksLocked()
		s.blocks = map[string]BlockState{}
		s.blockInputs = map[string]blockInput{}
	}
	notify := s.notify
	s.publishLocked()
	s.mu.Unlock()

	if changed && notify != nil {
		notify()
	}
}

// RequestBlock ensures translation is computed or in flight for an expanded
// thinking block. It is safe and cheap to call on every UI render frame:
// cached blocks resolve synchronously with zero RPC calls, and duplicate
// requests for an in-flight block are ignored.
func (s *Store) RequestBlock(req BlockRequest) {
	s.requestBlock(req, false)
}

// RetryBlock clears any failed state on a block and re-requests translation.
func (s *Store) RetryBlock(req BlockRequest) {
	s.requestBlock(req, true)
}

func (s *Store) requestBlock(req BlockRequest, forceRetry bool) {
	if s == nil || req.BlockKey == "" || strings.TrimSpace(req.Body) == "" {
		return
	}

	s.mu.Lock()
	if s.client == nil || !s.available || !s.attachL.Valid() {
		s.mu.Unlock()
		return
	}
	client := s.client
	lease := s.attachL
	provider := s.resolveProviderLocked()
	targetLang := resolveTargetLanguage(s.preferences.TargetLanguage, req.TargetLocale)
	maxChars := s.maxTextChars
	if maxChars <= 0 {
		maxChars = DefaultMaxTextChars
	}
	input := blockInput{
		body:       req.Body,
		streaming:  req.Streaming,
		provider:   provider,
		targetLang: targetLang,
		maxChars:   maxChars,
	}
	if !forceRetry && s.steadyStateHitLocked(req.BlockKey, input) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	segments := SegmentText(req.Body, maxChars, req.Streaming)
	sourceHash := sha256.Sum256([]byte(req.Body))
	segKeys := make([]cacheKey, len(segments))
	hasTranslatable := false
	for i, seg := range segments {
		if !seg.Translatable {
			continue
		}
		hasTranslatable = true
		segKeys[i] = makeCacheKey(provider, targetLang, seg.Text)
	}

	s.mu.Lock()
	if !s.leaseCurrentLocked(lease) || s.client != client || !s.available {
		s.mu.Unlock()
		return
	}
	curProvider := s.resolveProviderLocked()
	curTargetLang := resolveTargetLanguage(s.preferences.TargetLanguage, req.TargetLocale)
	curMaxChars := s.maxTextChars
	if curMaxChars <= 0 {
		curMaxChars = DefaultMaxTextChars
	}
	if curProvider != provider || curTargetLang != targetLang || curMaxChars != maxChars {
		s.mu.Unlock()
		return
	}
	if !forceRetry && s.steadyStateHitLocked(req.BlockKey, input) {
		s.mu.Unlock()
		return
	}

	// Check if every translatable segment is already in memory cache.
	allCached := true
	if hasTranslatable {
		for i, seg := range segments {
			if !seg.Translatable {
				continue
			}
			if _, ok := s.cache[segKeys[i]]; !ok {
				allCached = false
				break
			}
		}
	}

	if !hasTranslatable {
		// Streaming with no completed paragraph yet, or pure code block:
		// emit zero RPCs and clear any stale translating flag.
		prev, existed := s.blocks[req.BlockKey]
		next := BlockState{
			SourceHash:     sourceHash,
			Provider:       provider,
			TargetLanguage: targetLang,
			TranslatedText: "",
			Translating:    false,
			Failed:         false,
			Complete:       !req.Streaming,
		}
		if !req.Streaming {
			next.TranslatedText = req.Body
		}
		if prevAct := s.active[req.BlockKey]; prevAct != nil {
			prevAct.cancel()
			delete(s.active, req.BlockKey)
		}
		s.blockInputs[req.BlockKey] = input
		if !existed || prev != next {
			s.blocks[req.BlockKey] = next
			s.publishLocked()
		}
		s.mu.Unlock()
		return
	}

	if allCached {
		assembled := s.assembleLocked(segments, segKeys)
		prev, existed := s.blocks[req.BlockKey]
		next := BlockState{
			SourceHash:     sourceHash,
			Provider:       provider,
			TargetLanguage: targetLang,
			TranslatedText: assembled,
			Translating:    false,
			Failed:         false,
			Complete:       !req.Streaming,
		}
		if prevAct := s.active[req.BlockKey]; prevAct != nil {
			prevAct.cancel()
			delete(s.active, req.BlockKey)
		}
		s.blockInputs[req.BlockKey] = input
		if !existed || prev != next {
			s.blocks[req.BlockKey] = next
			s.publishLocked()
		}
		s.mu.Unlock()
		return
	}

	// If already failed for this exact input and settings, wait for explicit retry.
	if !forceRetry {
		if prev, ok := s.blocks[req.BlockKey]; ok && prev.Failed &&
			prev.SourceHash == sourceHash && prev.Provider == provider && prev.TargetLanguage == targetLang {
			s.blockInputs[req.BlockKey] = input
			s.mu.Unlock()
			return
		}
	}

	// Deduplicate identical in-flight block work.
	if act, ok := s.active[req.BlockKey]; ok &&
		act.sourceHash == sourceHash && act.provider == provider && act.targetLang == targetLang && act.streaming == req.Streaming {
		s.blockInputs[req.BlockKey] = input
		s.mu.Unlock()
		return
	}
	if prevAct := s.active[req.BlockKey]; prevAct != nil {
		prevAct.cancel()
	}

	blockCtx, blockCancel := context.WithCancel(lease.Context())
	s.blockInputs[req.BlockKey] = input
	s.active[req.BlockKey] = &activeBlock{
		sourceHash: sourceHash,
		provider:   provider,
		targetLang: targetLang,
		streaming:  req.Streaming,
		cancel:     blockCancel,
	}

	// Preserve any already-cached partial translation while new segments load.
	partial := s.assemblePartialLocked(segments, segKeys)
	s.blocks[req.BlockKey] = BlockState{
		SourceHash:     sourceHash,
		Provider:       provider,
		TargetLanguage: targetLang,
		TranslatedText: partial,
		Translating:    true,
		Failed:         false,
		Complete:       false,
	}
	notify := s.notify
	s.publishLocked()
	s.mu.Unlock()

	if notify != nil {
		notify()
	}

	go s.runBlockTranslation(blockCtx, client, lease, req, segments, segKeys, sourceHash, provider, targetLang)
}

func (s *Store) steadyStateHitLocked(blockKey string, input blockInput) bool {
	prev, ok := s.blockInputs[blockKey]
	if !ok || prev != input {
		return false
	}
	if _, hasBlock := s.blocks[blockKey]; hasBlock {
		return true
	}
	_, hasActive := s.active[blockKey]
	return hasActive
}

func (s *Store) runBlockTranslation(
	ctx context.Context,
	client *dsh.Client,
	lease state.Lease,
	req BlockRequest,
	segments []Segment,
	segKeys []cacheKey,
	sourceHash [32]byte,
	provider string,
	targetLang string,
) {
	var translateErr error
	for i, seg := range segments {
		if !seg.Translatable {
			continue
		}
		if ctx.Err() != nil || !lease.Valid() {
			return
		}
		_, err := s.translateSegment(ctx, client, lease, req.SessionID, provider, targetLang, seg.Text, segKeys[i])
		if err != nil {
			if ctx.Err() != nil || !lease.Valid() {
				return
			}
			log.Printf("[cottranslation] translate failed (block=%s provider=%s target=%s): %v", req.BlockKey, provider, targetLang, err)
			translateErr = err
			break
		}
	}

	s.mu.Lock()
	if !s.leaseCurrentLocked(lease) {
		s.mu.Unlock()
		return
	}
	act := s.active[req.BlockKey]
	if act == nil || act.sourceHash != sourceHash || act.provider != provider || act.targetLang != targetLang || act.streaming != req.Streaming {
		// Superseded by a newer request for the same block.
		s.mu.Unlock()
		return
	}
	delete(s.active, req.BlockKey)

	if translateErr != nil {
		s.blocks[req.BlockKey] = BlockState{
			SourceHash:     sourceHash,
			Provider:       provider,
			TargetLanguage: targetLang,
			TranslatedText: "",
			Translating:    false,
			Failed:         true,
			Complete:       false,
		}
	} else {
		assembled := s.assembleLocked(segments, segKeys)
		s.blocks[req.BlockKey] = BlockState{
			SourceHash:     sourceHash,
			Provider:       provider,
			TargetLanguage: targetLang,
			TranslatedText: assembled,
			Translating:    false,
			Failed:         false,
			Complete:       !req.Streaming,
		}
	}
	notify := s.notify
	s.publishLocked()
	s.mu.Unlock()

	if notify != nil {
		notify()
	}
}

func (s *Store) translateSegment(
	ctx context.Context,
	client *dsh.Client,
	lease state.Lease,
	sessionID string,
	provider string,
	targetLang string,
	text string,
	key cacheKey,
) (string, error) {
	s.mu.Lock()
	if cached, ok := s.cache[key]; ok {
		s.mu.Unlock()
		return cached, nil
	}
	if call, ok := s.inflight[key]; ok {
		s.mu.Unlock()
		select {
		case <-call.done:
			return call.text, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	s.inflight[key] = call
	s.mu.Unlock()

	// Tie the shared RPC to the Host-attachment lease so one block cancelling
	// does not abort another block waiting on the same deduplicated fragment.
	rpcCtx := lease.Context()
	rpcReq := api.TranslationRequest{
		Text:           text,
		TargetLanguage: targetLang,
	}
	if provider != "" {
		p := provider
		rpcReq.Provider = &p
	}
	if sessionID != "" {
		sid := sessionID
		rpcReq.SessionId = &sid
	}

	var result api.TranslateResult
	err := client.Call(rpcCtx, "cotTranslation/translate", map[string]any{"request": rpcReq}, &result)
	translated := string(result)

	s.mu.Lock()
	if s.leaseCurrentLocked(lease) && err == nil {
		s.putCacheLocked(key, translated)
	}
	if s.inflight[key] == call {
		delete(s.inflight, key)
	}
	call.text = translated
	call.err = err
	close(call.done)
	s.mu.Unlock()

	if err != nil {
		return "", err
	}
	return translated, nil
}

func (s *Store) probeLimits(client *dsh.Client, lease state.Lease) {
	var snap api.CotTranslationSnapshot
	err := client.Call(lease.Context(), "cotTranslation/limits", nil, &snap)

	s.mu.Lock()
	if !s.leaseCurrentLocked(lease) {
		s.mu.Unlock()
		return
	}
	s.probed = true
	if err != nil {
		if isUnsupportedLimitsError(err) {
			s.available = false
		} else {
			log.Printf("[cottranslation] cotTranslation/limits failed: %v", err)
			s.available = false
		}
		notify := s.notify
		s.publishLocked()
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		return
	}

	maxChars := int(snap.MaxTextChars)
	if maxChars <= 0 {
		maxChars = DefaultMaxTextChars
	}
	s.available = true
	s.maxTextChars = maxChars
	s.preferences = Preferences{
		Provider:       strings.TrimSpace(snap.Preferences.Provider),
		TargetLanguage: strings.TrimSpace(snap.Preferences.TargetLanguage),
	}
	s.availableProviders = slices.Clone(snap.AvailableProviders)
	notify := s.notify
	s.publishLocked()
	s.mu.Unlock()

	if notify != nil {
		notify()
	}
}

func isUnsupportedLimitsError(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *dsh.HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Status == 404 || httpErr.Status == 405 || httpErr.Status == 501
	}
	var pluginHTTP *pluginrpc.HTTPError
	if errors.As(err, &pluginHTTP) {
		return pluginHTTP.StatusCode == 404 || pluginHTTP.StatusCode == 405 || pluginHTTP.StatusCode == 501
	}
	var rpcErr *dsh.Error
	if errors.As(err, &rpcErr) {
		code := strings.ToUpper(strings.TrimSpace(rpcErr.Code))
		msg := strings.ToLower(rpcErr.Message)
		if code == "METHOD_NOT_FOUND" || code == "NOT_FOUND" || code == "UNIMPLEMENTED" ||
			strings.Contains(msg, "method not found") || strings.Contains(msg, "unknown method") || strings.Contains(msg, "not implemented") {
			return true
		}
	}
	return false
}

func (s *Store) resolveProviderLocked() string {
	if p := strings.TrimSpace(s.preferences.Provider); p != "" {
		return p
	}
	if len(s.availableProviders) > 0 {
		return strings.TrimSpace(s.availableProviders[0])
	}
	return ""
}

func resolveTargetLanguage(pref, locale string) string {
	pref = strings.TrimSpace(pref)
	if pref != "" && !strings.EqualFold(pref, "auto") {
		return pref
	}
	locale = strings.TrimSpace(locale)
	if locale != "" {
		return locale
	}
	return "zh"
}

func makeCacheKey(provider, targetLang, text string) cacheKey {
	return cacheKey{
		provider:   provider,
		targetLang: targetLang,
		textHash:   sha256.Sum256([]byte(text)),
	}
}

func (s *Store) putCacheLocked(key cacheKey, value string) {
	if _, exists := s.cache[key]; exists {
		s.cache[key] = value
		return
	}
	if len(s.cacheOrder) >= maxCacheEntries {
		evict := s.cacheOrder[0]
		s.cacheOrder = s.cacheOrder[1:]
		delete(s.cache, evict)
	}
	s.cache[key] = value
	s.cacheOrder = append(s.cacheOrder, key)
}

func (s *Store) assembleLocked(segments []Segment, segKeys []cacheKey) string {
	var b strings.Builder
	for i, seg := range segments {
		if !seg.Translatable {
			b.WriteString(seg.Text)
			continue
		}
		if translated, ok := s.cache[segKeys[i]]; ok {
			b.WriteString(translated)
		} else {
			b.WriteString(seg.Text)
		}
	}
	return b.String()
}

func (s *Store) assemblePartialLocked(segments []Segment, segKeys []cacheKey) string {
	anyCached := false
	for i, seg := range segments {
		if seg.Translatable {
			if _, ok := s.cache[segKeys[i]]; ok {
				anyCached = true
				break
			}
		}
	}
	if !anyCached {
		return ""
	}
	return s.assembleLocked(segments, segKeys)
}

func (s *Store) cancelAllBlocksLocked() {
	for k, act := range s.active {
		if act != nil && act.cancel != nil {
			act.cancel()
		}
		delete(s.active, k)
	}
}

func (s *Store) leaseCurrentLocked(lease state.Lease) bool {
	return lease.Valid() && s.attachL == lease
}

func (s *Store) publishLocked() {
	s.pub.Publish(ViewState{
		ClientReady:        s.client != nil,
		Probed:             s.probed,
		Available:          s.available,
		MaxTextChars:       s.maxTextChars,
		Preferences:        s.preferences,
		AvailableProviders: slices.Clone(s.availableProviders),
		Blocks:             maps.Clone(s.blocks),
	})
}
