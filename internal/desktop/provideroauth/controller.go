package provideroauth

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type attempt struct {
	id             uint64
	generation     uint64
	ctx            context.Context
	cancel         context.CancelFunc
	state          AttemptState
	opened         map[string]bool
	session        Session
	sessionSeq     uint64
	cancelNotified bool
}

type signOutState struct {
	busy    bool
	failure *Failure
}

// Controller owns OAuth-capable provider projection, at most one active attempt
// per credential key, browser sessions for those attempts, and terminal write-back.
type Controller struct {
	mu           sync.Mutex
	refreshMu    sync.Mutex
	host         Host
	browser      Browser
	hostCtx      context.Context
	hostCancel   context.CancelFunc
	generation   uint64
	attemptSeq   uint64
	specs        map[string]ProviderSpec
	flows        map[Key]Flow
	records      map[Key]Record
	recordKnown  map[Key]bool
	attempts     map[Key]*attempt
	signOut      map[Key]*signOutState
	connected    bool
	ready        bool
	unavailable  bool
	recordsAvail bool
	err          string
	recordErr    string
	onChange     func()
	onAuthorized func(Key)
}

// NewController returns a controller using browser for authorization URLs.
// The zero value is also valid; attach a browser with SetBrowser before use.
func NewController(browser Browser) *Controller {
	c := &Controller{}
	c.SetBrowser(browser)
	return c
}

func (c *Controller) ensureLocked() {
	if c.specs == nil {
		c.specs = map[string]ProviderSpec{}
	}
	if c.flows == nil {
		c.flows = map[Key]Flow{}
	}
	if c.records == nil {
		c.records = map[Key]Record{}
	}
	if c.recordKnown == nil {
		c.recordKnown = map[Key]bool{}
	}
	if c.attempts == nil {
		c.attempts = map[Key]*attempt{}
	}
	if c.signOut == nil {
		c.signOut = map[Key]*signOutState{}
	}
}

// SetOnChange installs the invalidation callback used after asynchronous Host
// and browser events. It is invoked without the controller lock held.
func (c *Controller) SetOnChange(onChange func()) {
	c.mu.Lock()
	c.onChange = onChange
	c.mu.Unlock()
}

func (c *Controller) changed() {
	c.mu.Lock()
	onChange := c.onChange
	c.mu.Unlock()
	if onChange != nil {
		onChange()
	}
}

// SetOnAuthorized installs the write-back observer for a Host-authorized
// settlement. It runs after the controller records the settlement, without
// the controller lock held.
func (c *Controller) SetOnAuthorized(onAuthorized func(Key)) {
	c.mu.Lock()
	c.onAuthorized = onAuthorized
	c.mu.Unlock()
}

// SetBrowser replaces the browser seam. It does not interrupt an already opened
// system-browser page; its session still belongs to its attempt.
func (c *Controller) SetBrowser(browser Browser) {
	c.mu.Lock()
	c.browser = browser
	c.mu.Unlock()
}

// Attach binds one Host generation. Detaching or replacing it cancels every
// in-flight attempt and drops all settlement, record, and failure state from
// the previous generation.
func (c *Controller) Attach(host Host) {
	c.mu.Lock()
	c.ensureLocked()
	if c.hostCancel != nil {
		c.hostCancel()
	}
	for _, a := range c.attempts {
		a.cancel()
	}
	c.generation++
	c.host = host
	c.hostCtx, c.hostCancel = context.WithCancel(context.Background())
	c.flows = map[Key]Flow{}
	c.records = map[Key]Record{}
	c.recordKnown = map[Key]bool{}
	c.attempts = map[Key]*attempt{}
	c.signOut = map[Key]*signOutState{}
	c.connected = host != nil
	c.ready = false
	c.unavailable = false
	c.recordsAvail = false
	c.err = ""
	c.recordErr = ""
	c.mu.Unlock()
	c.changed()
}

// SetProviders replaces the configurable-provider capability facts. It reports
// whether the effective set changed, so the owner can refresh Host records once.
func (c *Controller) SetProviders(specs []ProviderSpec) bool {
	next := make(map[string]ProviderSpec, len(specs))
	for _, spec := range specs {
		id := strings.TrimSpace(spec.ID)
		if id == "" {
			continue
		}
		spec.ID = id
		spec.Label = strings.TrimSpace(spec.Label)
		next[id] = spec
	}
	c.mu.Lock()
	c.ensureLocked()
	changed := len(next) != len(c.specs)
	if !changed {
		for id, spec := range next {
			if c.specs[id] != spec {
				changed = true
				break
			}
		}
	}
	if changed {
		c.specs = next
	}
	c.mu.Unlock()
	if changed {
		c.changed()
	}
	return changed
}

func oauthMethod(flow Flow) (Method, bool) {
	for _, method := range flow.Methods {
		if method.ID == "oauth" {
			return method, true
		}
	}
	return Method{}, false
}

func flowCopy(flow Flow) Flow {
	flow.Methods = append([]Method(nil), flow.Methods...)
	return flow
}

func providerSnapshotLocked(c *Controller, spec ProviderSpec, flow Flow, hasFlow bool) ProviderSnapshot {
	key := CredentialKey(spec.ID)
	if hasFlow {
		key = flow.Key
	}
	method, hasMethod := oauthMethod(flow)
	if !hasMethod && spec.NativeOAuth && len(flow.Methods) > 0 {
		method, hasMethod = flow.Methods[0], true
	}
	if !hasMethod {
		method = Method{ID: "oauth", Label: spec.Label}
	}
	label := flow.Label
	if label == "" {
		label = spec.Label
	}
	if label == "" {
		label = spec.ID
	}
	offered := spec.NativeOAuth || hasMethod && hasFlow
	record := c.records[key]
	attemptState := idleAttempt()
	inFlight := hasFlow && flow.InFlight
	if a := c.attempts[key]; a != nil {
		attemptState = a.state
		inFlight = inFlight || a.state.Active()
	} else if c.unavailable && offered {
		attemptState = unavailableAttempt()
	} else if inFlight {
		attemptState = startingAttempt(nil)
	}
	sign := c.signOut[key]
	out := ProviderSnapshot{
		Provider:         spec.ID,
		Key:              key,
		Label:            label,
		Method:           method,
		Offered:          offered,
		HostFlow:         hasFlow,
		NativeOAuth:      spec.NativeOAuth,
		InFlight:         inFlight,
		Record:           record,
		RecordKnown:      c.recordKnown[key],
		RecordsAvailable: c.recordsAvail,
		Attempt:          attemptState,
	}
	if sign != nil {
		out.SignOutBusy = sign.busy
		out.SignOutFailure = cloneFailurePtr(sign.failure)
	}
	return out
}

// Snapshot returns an immutable projection. UI code reads this value and sends
// intents back; it never shares mutable controller state.
func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()
	out := Snapshot{
		Connected:        c.connected,
		Ready:            c.ready,
		Unavailable:      c.unavailable,
		Err:              c.err,
		RecordErr:        c.recordErr,
		RecordsAvailable: c.recordsAvail,
		Providers:        map[string]ProviderSnapshot{},
	}
	ids := make([]string, 0, len(c.specs)+len(c.flows))
	seen := map[string]bool{}
	for id := range c.specs {
		ids = append(ids, id)
		seen[id] = true
	}
	for key := range c.flows {
		if id, ok := ProviderFromKey(key); ok && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		spec, hasSpec := c.specs[id]
		if !hasSpec {
			spec = ProviderSpec{ID: id, Label: id}
		}
		key := CredentialKey(id)
		flow, hasFlow := c.flows[key]
		row := providerSnapshotLocked(c, spec, flowCopy(flow), hasFlow)
		if row.Offered {
			out.Providers[id] = row
		}
	}
	return out
}

// Refresh probes authorization flows and credential records once. It is safe to
// call from a worker; stale completions are discarded after Host replacement.
func (c *Controller) Refresh(ctx context.Context) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	c.mu.Lock()
	c.ensureLocked()
	host := c.host
	generation := c.generation
	specs := make([]ProviderSpec, 0, len(c.specs))
	for _, spec := range c.specs {
		specs = append(specs, spec)
	}
	c.mu.Unlock()
	if host == nil {
		return
	}
	flows, listErr := host.List(ctx)
	anyNative := false
	for _, spec := range specs {
		anyNative = anyNative || spec.NativeOAuth
	}
	// The settings-controller answers [] when ctx.authorization itself is absent;
	// for a provider that advertises native OAuth, an empty flow list is therefore
	// the same product fact as an unmounted authorization service.
	unavailable := errors.Is(listErr, ErrAuthorizationUnavailable) || listErr == nil && len(flows) == 0 && anyNative
	flowMap := map[Key]Flow{}
	keys := map[Key]bool{}
	if listErr == nil {
		for _, flow := range flows {
			flow = flowCopy(flow)
			flowMap[flow.Key] = flow
			keys[flow.Key] = true
		}
	}
	for _, spec := range specs {
		if spec.NativeOAuth {
			keys[CredentialKey(spec.ID)] = true
		}
	}
	keyList := make([]Key, 0, len(keys))
	for key := range keys {
		keyList = append(keyList, key)
	}
	sort.Slice(keyList, func(i, j int) bool { return keyList[i] < keyList[j] })
	var records map[Key]Record
	recordsAvailable := false
	recordErr := ""
	if listErr == nil && len(keyList) > 0 {
		var err error
		records, err = host.DescribeRecords(ctx, keyList)
		switch {
		case err == nil:
			recordsAvailable = true
		case errors.Is(err, ErrAuthorizationUnavailable):
			recordsAvailable = false
		default:
			recordErr = err.Error()
		}
	}
	c.mu.Lock()
	if c.generation != generation || c.host != host {
		c.mu.Unlock()
		return
	}
	c.ready = listErr == nil || unavailable
	c.connected = true
	c.unavailable = unavailable
	c.err = ""
	if listErr != nil && !unavailable {
		c.err = listErr.Error()
	}
	if listErr == nil {
		c.flows = flowMap
	} else if unavailable {
		c.flows = map[Key]Flow{}
	}
	c.recordsAvail = recordsAvailable
	c.recordErr = recordErr
	if recordsAvailable {
		c.records = map[Key]Record{}
		c.recordKnown = map[Key]bool{}
		for _, key := range keyList {
			record, ok := records[key]
			c.records[key] = record
			c.recordKnown[key] = ok
		}
	}
	if !c.unavailable {
		for key, a := range c.attempts {
			if a.state.Phase() == PhaseUnavailable {
				delete(c.attempts, key)
			}
		}
	}
	c.mu.Unlock()
	c.changed()
}

func (c *Controller) currentAttemptLocked(generation, attemptID uint64, key Key, a *attempt) bool {
	return c.generation == generation && c.attempts[key] == a && a.id == attemptID
}

func activePhase(phase Phase) bool {
	return phase == PhaseStarting || phase == PhaseAwaitingBrowser || phase == PhaseAwaitingPrompt
}

// Start begins one interactive authorization for provider. A terminal attempt
// can be replaced; a second click while the same key is active is a no-op.
func (c *Controller) Start(provider string) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return
	}
	key := CredentialKey(provider)
	c.mu.Lock()
	c.ensureLocked()
	host, browser, hostCtx, generation := c.host, c.browser, c.hostCtx, c.generation
	if host == nil || hostCtx == nil || c.unavailable {
		c.mu.Unlock()
		return
	}
	spec := c.specs[provider]
	flow, hasFlow := c.flows[key]
	method, hasMethod := oauthMethod(flow)
	if !hasMethod && spec.NativeOAuth && len(flow.Methods) > 0 {
		method, hasMethod = flow.Methods[0], true
	}
	offered := spec.NativeOAuth || hasFlow && hasMethod
	if !offered {
		c.mu.Unlock()
		return
	}
	if existing := c.attempts[key]; existing != nil && existing.state.Active() {
		c.mu.Unlock()
		return
	}
	if method.ID == "" {
		method.ID = "oauth"
	}
	c.attemptSeq++
	ctx, cancel := context.WithCancel(hostCtx)
	a := &attempt{
		id:         c.attemptSeq,
		generation: generation,
		ctx:        ctx,
		cancel:     cancel,
		state:      startingAttempt(nil),
		opened:     map[string]bool{},
	}
	c.attempts[key] = a
	methodID := method.ID
	c.mu.Unlock()
	c.changed()
	go c.runAttempt(host, browser, generation, a, key, methodID)
}

func (c *Controller) runAttempt(host Host, browser Browser, generation uint64, a *attempt, key Key, method string) {
	err := host.Start(a.ctx, key, method, func(event Event) {
		c.handleEvent(host, browser, generation, a, key, event)
	})
	c.finishAttempt(generation, a, key, err)
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
}

func (c *Controller) handleEvent(host Host, browser Browser, generation uint64, a *attempt, key Key, event Event) {
	switch event.Kind {
	case EventNotice:
		if event.Notice == nil {
			c.failActive(generation, a, key, Failure{Kind: ErrorInvalidWire, Message: "authorization notice missing payload"})
			return
		}
		c.handleNotice(host, browser, generation, a, key, *event.Notice)
	case EventPrompt:
		if event.Prompt == nil || event.Prompt.ID == "" {
			c.failActive(generation, a, key, Failure{Kind: ErrorInvalidWire, Message: "authorization prompt missing payload"})
			return
		}
		c.mu.Lock()
		if !c.currentAttemptLocked(generation, a.id, key, a) || !a.state.Active() {
			c.mu.Unlock()
			return
		}
		notice, hasNotice := a.state.Notice()
		var noticePtr *Notice
		if hasNotice {
			noticePtr = &notice
		}
		problem, hasProblem := a.state.Problem()
		var problemPtr *Failure
		if hasProblem {
			problemPtr = &problem
		}
		a.state = awaitingPromptAttempt(*event.Prompt, noticePtr, problemPtr)
		c.mu.Unlock()
		c.changed()
	case EventPromptWithdrawn:
		c.mu.Lock()
		if !c.currentAttemptLocked(generation, a.id, key, a) || !a.state.Active() {
			c.mu.Unlock()
			return
		}
		prompt, hasPrompt := a.state.Prompt()
		if hasPrompt && event.PromptID != "" && prompt.ID != event.PromptID {
			c.mu.Unlock()
			return
		}
		notice, hasNotice := a.state.Notice()
		var noticePtr *Notice
		if hasNotice {
			noticePtr = &notice
		}
		problem, hasProblem := a.state.Problem()
		var problemPtr *Failure
		if hasProblem {
			problemPtr = &problem
		}
		if a.session != nil {
			a.state = awaitingBrowserAttempt(noticePtr, problemPtr)
		} else {
			a.state = withAttemptProblem(startingAttempt(noticePtr), problemPtr)
		}
		c.mu.Unlock()
		c.changed()
	case EventDone:
		c.handleDone(generation, a, key, event.Status)
	case EventError:
		c.mu.Lock()
		active := c.currentAttemptLocked(generation, a.id, key, a) && a.state.Active()
		c.mu.Unlock()
		if !active {
			return
		}
		c.failActive(generation, a, key, Failure{Kind: ErrorHost, Code: event.Code, Message: event.Message})
	}
}

func (c *Controller) handleNotice(host Host, browser Browser, generation uint64, a *attempt, key Key, notice Notice) {
	notice = cloneNotice(notice)
	openURL := ""
	c.mu.Lock()
	if !c.currentAttemptLocked(generation, a.id, key, a) || !a.state.Active() {
		c.mu.Unlock()
		return
	}
	problem, hasProblem := a.state.Problem()
	var problemPtr *Failure
	if hasProblem {
		problemPtr = &problem
	}
	if notice.URL != nil {
		raw := strings.TrimSpace(*notice.URL)
		notice.URL = &raw
		if !validHTTPURL(raw) {
			failure := Failure{Kind: ErrorBrowserOpen, Message: "Host supplied a non-http(s) authorization URL"}
			problemPtr = &failure
		} else if !a.opened[raw] {
			a.opened[raw] = true
			openURL = raw
		}
	}
	if a.session != nil || openURL != "" {
		a.state = awaitingBrowserAttempt(&notice, problemPtr)
	} else {
		a.state = withAttemptProblem(startingAttempt(&notice), problemPtr)
	}
	c.mu.Unlock()
	c.changed()
	if openURL != "" {
		c.openAuthorizationURL(host, browser, generation, a, key, openURL)
	}
}

func (c *Controller) openAuthorizationURL(host Host, browser Browser, generation uint64, a *attempt, key Key, raw string) {
	var session Session
	var err error
	if browser == nil {
		err = browserOpenError(raw, errors.New("no system browser is attached"))
	} else {
		session, err = browser.Open(raw)
		if err != nil {
			err = browserOpenError(raw, err)
		}
	}
	c.mu.Lock()
	if !c.currentAttemptLocked(generation, a.id, key, a) || !a.state.Active() {
		c.mu.Unlock()
		return
	}
	notice, hasNotice := a.state.Notice()
	var noticePtr *Notice
	if hasNotice {
		noticePtr = &notice
	}
	prompt, hasPrompt := a.state.Prompt()
	if err != nil {
		failure := failureOf(err)
		if hasPrompt {
			a.state = awaitingPromptAttempt(prompt, noticePtr, &failure)
		} else {
			a.state = awaitingBrowserAttempt(noticePtr, &failure)
		}
		c.mu.Unlock()
		c.changed()
		return
	}
	a.session = session
	a.sessionSeq++
	sessionSeq := a.sessionSeq
	if hasPrompt {
		a.state = awaitingPromptAttempt(prompt, noticePtr, nil)
	} else {
		a.state = awaitingBrowserAttempt(noticePtr, nil)
	}
	c.mu.Unlock()
	c.changed()
	if session != nil {
		go c.watchBrowserSession(host, generation, a, key, session, sessionSeq)
	}
}

func (c *Controller) watchBrowserSession(host Host, generation uint64, a *attempt, key Key, session Session, sessionSeq uint64) {
	done := session.Done()
	if done == nil {
		return
	}
	select {
	case <-done:
		if c.cancelBecauseBrowserClosed(generation, a, key, sessionSeq) {
			c.cancelOnHost(host, key)
		}
	case <-a.ctx.Done():
	}
}

func (c *Controller) cancelBecauseBrowserClosed(generation uint64, a *attempt, key Key, sessionSeq uint64) bool {
	c.mu.Lock()
	if !c.currentAttemptLocked(generation, a.id, key, a) || !a.state.Active() || a.sessionSeq != sessionSeq {
		c.mu.Unlock()
		return false
	}
	if a.cancelNotified {
		a.state = cancelledAttempt()
		a.cancel()
		c.mu.Unlock()
		c.changed()
		return false
	}
	a.cancelNotified = true
	a.state = cancelledAttempt()
	a.cancel()
	c.mu.Unlock()
	c.changed()
	return true
}

func (c *Controller) cancelOnHost(host Host, key Key) {
	if host == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = host.Cancel(ctx, key)
	}()
}

func (c *Controller) handleDone(generation uint64, a *attempt, key Key, status string) {
	c.mu.Lock()
	if !c.currentAttemptLocked(generation, a.id, key, a) {
		c.mu.Unlock()
		return
	}
	authorized := false
	switch status {
	case StatusAuthorized:
		record := c.records[key]
		record.Configured = true
		c.records[key] = record
		c.recordKnown[key] = true
		a.cancel()
		delete(c.attempts, key)
		authorized = true
	case StatusCancelled:
		if a.state.Active() {
			a.state = cancelledAttempt()
		}
		a.cancel()
	default:
		a.state = failedAttempt(Failure{Kind: ErrorInvalidWire, Message: "authorization settlement had an unknown status"})
		a.cancel()
	}
	onAuthorized := c.onAuthorized
	c.mu.Unlock()
	c.changed()
	if authorized && onAuthorized != nil {
		onAuthorized(key)
	}
}

func (c *Controller) failActive(generation uint64, a *attempt, key Key, failure Failure) {
	c.mu.Lock()
	if !c.currentAttemptLocked(generation, a.id, key, a) || !a.state.Active() {
		c.mu.Unlock()
		return
	}
	a.state = failedAttempt(failure)
	a.cancel()
	c.mu.Unlock()
	c.changed()
}

func (c *Controller) finishAttempt(generation uint64, a *attempt, key Key, err error) {
	c.mu.Lock()
	if !c.currentAttemptLocked(generation, a.id, key, a) || !a.state.Active() {
		c.mu.Unlock()
		return
	}
	switch {
	case err == nil:
		a.state = failedAttempt(Failure{Kind: ErrorInvalidWire, Message: "authorization stream ended before the Host reported a settlement"})
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) && a.ctx.Err() != nil:
		a.state = cancelledAttempt()
	case errors.Is(err, ErrAuthorizationUnavailable):
		a.state = unavailableAttempt()
		c.unavailable = true
	default:
		a.state = failedAttempt(failureOf(err))
	}
	a.cancel()
	c.mu.Unlock()
	c.changed()
}

// Cancel stops the active attempt for provider, cancelling its stream context
// and asking the Host to cancel the key. A late authorized settlement may still
// write back success; other late events are stale and ignored.
func (c *Controller) Cancel(provider string) {
	key := CredentialKey(provider)
	c.mu.Lock()
	a := c.attempts[key]
	if a == nil || !a.state.Active() {
		flow, hasFlow := c.flows[key]
		host := c.host
		c.mu.Unlock()
		if hasFlow && flow.InFlight {
			c.cancelOnHost(host, key)
		}
		return
	}
	host := c.host
	if !a.cancelNotified {
		a.cancelNotified = true
	} else {
		host = nil
	}
	a.state = cancelledAttempt()
	a.cancel()
	c.mu.Unlock()
	c.changed()
	c.cancelOnHost(host, key)
}

// OpenBrowser reopens the current Host-provided authorization URL through the
// same system-browser seam. It never invents or reconstructs a URL locally.
func (c *Controller) OpenBrowser(provider string) {
	key := CredentialKey(provider)
	c.mu.Lock()
	c.ensureLocked()
	a := c.attempts[key]
	if a == nil || !a.state.Active() {
		c.mu.Unlock()
		return
	}
	notice, hasNotice := a.state.Notice()
	if !hasNotice || notice.URL == nil || !validHTTPURL(*notice.URL) {
		c.mu.Unlock()
		return
	}
	host, browser, generation, raw := c.host, c.browser, c.generation, strings.TrimSpace(*notice.URL)
	c.mu.Unlock()
	c.openAuthorizationURL(host, browser, generation, a, key, raw)
}

// Respond submits or declines the currently displayed prompt. A rejection is a
// non-terminal problem: the Host flow may withdraw the prompt or continue.
func (c *Controller) Respond(provider, promptID string, answer *string) {
	key := CredentialKey(provider)
	c.mu.Lock()
	a := c.attempts[key]
	if a == nil || !a.state.Active() || c.host == nil {
		c.mu.Unlock()
		return
	}
	prompt, ok := a.state.Prompt()
	if !ok || prompt.ID != promptID {
		c.mu.Unlock()
		return
	}
	host, generation := c.host, c.generation
	var submitted *string
	if answer != nil {
		value := *answer
		submitted = &value
	}
	c.mu.Unlock()
	go func() {
		err := host.RespondPrompt(a.ctx, promptID, submitted)
		changed := false
		c.mu.Lock()
		if c.currentAttemptLocked(generation, a.id, key, a) && a.state.Active() {
			if err != nil {
				failure := failureOf(err)
				a.state = withAttemptProblem(a.state, &failure)
				changed = true
			} else if prompt, ok := a.state.Prompt(); ok && prompt.ID == promptID {
				notice, hasNotice := a.state.Notice()
				var noticePtr *Notice
				if hasNotice {
					noticePtr = &notice
				}
				problem, hasProblem := a.state.Problem()
				var problemPtr *Failure
				if hasProblem {
					problemPtr = &problem
				}
				if a.session != nil {
					a.state = awaitingBrowserAttempt(noticePtr, problemPtr)
				} else {
					a.state = withAttemptProblem(startingAttempt(noticePtr), problemPtr)
				}
				changed = true
			}
		}
		c.mu.Unlock()
		if changed {
			c.changed()
		}
	}()
}

// SignOut deletes the Host credential record. The local connected state is
// cleared only after the Host accepts deletion; an unavailable delete capability
// is reported without pretending the record changed.
func (c *Controller) SignOut(provider string) {
	key := CredentialKey(provider)
	c.mu.Lock()
	c.ensureLocked()
	host, generation, hostCtx := c.host, c.generation, c.hostCtx
	record, known := c.records[key], c.recordKnown[key]
	state := c.signOut[key]
	if state == nil {
		state = &signOutState{}
		c.signOut[key] = state
	}
	if host == nil || !known || !record.Configured || !record.Writable || state.busy {
		c.mu.Unlock()
		return
	}
	state.busy = true
	state.failure = nil
	c.mu.Unlock()
	c.changed()
	go func() {
		err := host.DeleteRecord(hostCtx, key)
		c.mu.Lock()
		if c.generation != generation || c.host != host || c.signOut[key] != state {
			c.mu.Unlock()
			return
		}
		state.busy = false
		if err != nil {
			failure := failureOf(err)
			state.failure = &failure
		} else {
			record := c.records[key]
			record.Configured = false
			c.records[key] = record
			c.recordKnown[key] = true
			state.failure = nil
		}
		c.mu.Unlock()
		c.changed()
	}()
}
