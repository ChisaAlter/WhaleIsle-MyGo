package previewprocess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"whaleisle/internal/desktop/openui"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/paths"
)

const openUIStreamCoalesceDelay = 40 * time.Millisecond

// OpenUIWorkbenchSession is the transport contract driven by RunOpenUILoop.
// *Session satisfies this interface; tests may inject an in-memory stub.
type OpenUIWorkbenchSession interface {
	UpdateOpenUI(r openui.Render) error
	SetTheme(appearance string, variables map[string]string) error
	Events() <-chan json.RawMessage
	ReplyOpenUIAPI(response openui.APIResponse) error
	Done() <-chan struct{}
	Close() error
}

// OpenUIWorkbenchStatus is an immutable snapshot of a workbench block's
// user-visible status for UI rendering.
type OpenUIWorkbenchStatus struct {
	Err    string
	Action *openui.Event
	Open   bool
}

// OpenUIWorkbenchRequest carries the parameters needed to open one A2
// compatibility workbench window for a conversation block.
type OpenUIWorkbenchRequest struct {
	Context                   context.Context
	InstanceID, StoreKey      string
	Language, Program, Locale string
	Appearance                string
	Variables                 map[string]string
	Panel                     bool
	PanelStore                *openui.PanelState
	SourceID                  string
	SourceOrder               [3]float64
	Parent                    *mygo.Window
	Capture                   func() (submit func(context.Context, string) error, valid func() bool, err error)
	ExecuteNativeAction       func(ctx context.Context, b *OpenUIWorkbenchBlock, handle *Session, valid func() bool, event openui.Event) openui.APIResponse
	Invalidate                func()
}

// OpenUIWorkbenchBlock owns the lifecycle, synchronized state, and helper loop
// coordination for one compatibility workbench window.
type OpenUIWorkbenchBlock struct {
	mu                   sync.Mutex
	program              string
	appearance           string
	language, locale     string
	variables            map[string]string
	panel                bool
	panelStore           *openui.PanelState
	sourceID             string
	sourceOrder          [3]float64
	streaming            bool
	wake                 chan struct{}
	loading              bool
	err                  string
	action               *openui.Event
	handle               OpenUIWorkbenchSession
	cancel               context.CancelFunc
	submit               func(context.Context, string) error
	valid                func() bool
	executeNativeAction  func(ctx context.Context, b *OpenUIWorkbenchBlock, handle *Session, valid func() bool, event openui.Event) openui.APIResponse
	parent               *mygo.Window
	revision             uint64
	instanceID, storeKey string
}

// NewOpenUIWorkbenchBlock constructs a block pre-wired with an explicit session
// (used by deterministic loop tests).
func NewOpenUIWorkbenchBlock(program, appearance string, variables map[string]string, streaming bool, handle OpenUIWorkbenchSession, revision uint64) *OpenUIWorkbenchBlock {
	return &OpenUIWorkbenchBlock{
		program:    program,
		appearance: appearance,
		variables:  cloneOpenUIVariables(variables),
		streaming:  streaming,
		wake:       make(chan struct{}, 1),
		handle:     handle,
		revision:   revision,
	}
}

func (b *OpenUIWorkbenchBlock) failLocked(err error) bool {
	previous := b.err
	if err != nil {
		log.Printf("openui workbench: %v", err)
	}
	b.err = errcopy.Sentence(err)
	return b.err != previous
}

// Fail records why the workbench stopped and reports whether the user-facing
// copy line changed. Raw errors go to the log, never the painted text.
func (b *OpenUIWorkbenchBlock) Fail(err error) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failLocked(err)
}

// ErrorText returns the current user-facing error copy.
func (b *OpenUIWorkbenchBlock) ErrorText() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

// Status returns a lock-free snapshot of the block's UI-visible state.
func (b *OpenUIWorkbenchBlock) Status() OpenUIWorkbenchStatus {
	if b == nil {
		return OpenUIWorkbenchStatus{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var actionCopy *openui.Event
	if b.action != nil {
		ev := *b.action
		actionCopy = &ev
	}
	return OpenUIWorkbenchStatus{
		Err:    b.err,
		Action: actionCopy,
		Open:   b.loading || b.handle != nil,
	}
}

// Parent returns the native parent window associated with this workbench block.
func (b *OpenUIWorkbenchBlock) Parent() *mygo.Window {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.parent
}

// MatchActiveNativeAction reports whether handle and revision still match this
// block's active owned session.
func (b *OpenUIWorkbenchBlock) MatchActiveNativeAction(handle *Session, revision uint64) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.handle == handle && b.valid != nil && (revision == 0 || revision == b.revision)
}

// NotifyWake signals the active workbench loop to re-sync program/theme state.
func (b *OpenUIWorkbenchBlock) NotifyWake() {
	if b == nil {
		return
	}
	b.mu.Lock()
	ch := b.wake
	b.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// UpdateProgram updates the block's program, streaming state, and revision,
// then wakes the workbench loop.
func (b *OpenUIWorkbenchBlock) UpdateProgram(program string, streaming bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.program = program
	b.streaming = streaming
	b.revision++
	b.mu.Unlock()
	b.NotifyWake()
}

// UpdateAppearance updates the block's appearance theme and wakes the loop.
func (b *OpenUIWorkbenchBlock) UpdateAppearance(appearance string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.appearance = appearance
	b.mu.Unlock()
	b.NotifyWake()
}

// Finish marks the workbench as no longer loading or attached to a helper,
// optionally recording err as user-facing failure copy.
func (b *OpenUIWorkbenchBlock) Finish(err error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.loading = false
	b.handle = nil
	if err != nil {
		b.failLocked(err)
	}
	b.mu.Unlock()
}

// SendPendingAction consumes the pending unowned-viewer assistant gesture and
// submits it off the UI thread, replying to the viewer and calling invalidate.
func (b *OpenUIWorkbenchBlock) SendPendingAction(invalidate func()) {
	if b == nil {
		return
	}
	b.mu.Lock()
	current := b.action
	submit, valid, handle := b.submit, b.valid, b.handle
	b.action = nil
	b.mu.Unlock()
	if current == nil || submit == nil || valid == nil || !valid() {
		return
	}
	go func() {
		err := submit(context.Background(), current.ActionText())
		if current.RequestID != "" && handle != nil {
			_ = handle.ReplyOpenUIAPI(openui.ActionResponse(*current, err))
		}
		if err != nil {
			b.mu.Lock()
			b.failLocked(err)
			b.mu.Unlock()
		}
		if invalidate != nil {
			invalidate()
		}
	}()
}

// DismissPendingAction clears any pending unowned-viewer assistant gesture and
// notifies the viewer off the UI thread when a reply is expected.
func (b *OpenUIWorkbenchBlock) DismissPendingAction() {
	if b == nil {
		return
	}
	b.mu.Lock()
	current, handle := b.action, b.handle
	b.action = nil
	b.mu.Unlock()
	if current != nil && current.RequestID != "" && handle != nil {
		go func() {
			_ = handle.ReplyOpenUIAPI(openui.ActionResponse(*current, fmt.Errorf("The interaction was dismissed")))
		}()
	}
}

// OpenUIWorkbench manages the single live A2 compatibility workbench window.
type OpenUIWorkbench struct {
	mu           sync.Mutex
	block        *OpenUIWorkbenchBlock
	lifecycleCtx func() context.Context
}

// DefaultOpenUIWorkbench is the process-wide compatibility workbench slot.
var DefaultOpenUIWorkbench = &OpenUIWorkbench{}

// SetLifecycleContext binds the application lifecycle context provider so
// compatibility workbench helper sessions cancel automatically on app quit.
func (w *OpenUIWorkbench) SetLifecycleContext(fn func() context.Context) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.lifecycleCtx = fn
	w.mu.Unlock()
}

func (w *OpenUIWorkbench) parentContext(reqCtx context.Context) context.Context {
	if reqCtx != nil {
		return reqCtx
	}
	w.mu.Lock()
	fn := w.lifecycleCtx
	w.mu.Unlock()
	if fn != nil {
		if ctx := fn(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

// For returns the active workbench block for instanceID, or nil.
func (w *OpenUIWorkbench) For(instanceID string) *OpenUIWorkbenchBlock {
	w.mu.Lock()
	defer w.mu.Unlock()
	if b := w.block; b != nil && b.instanceID == instanceID {
		return b
	}
	return nil
}

// Open opens the compatibility workbench for req. It replaces any other live
// workbench window; a second click on the same live card keeps its window.
func (w *OpenUIWorkbench) Open(req OpenUIWorkbenchRequest) {
	w.mu.Lock()
	if b := w.block; b != nil {
		if b.instanceID == req.InstanceID {
			b.mu.Lock()
			alive := b.loading || b.handle != nil
			b.mu.Unlock()
			if alive {
				w.mu.Unlock()
				return
			}
		}
		b.mu.Lock()
		if b.cancel != nil {
			b.cancel()
		}
		b.mu.Unlock()
	}
	b := &OpenUIWorkbenchBlock{
		instanceID:          req.InstanceID,
		storeKey:            req.StoreKey,
		program:             req.Program,
		language:            req.Language,
		locale:              req.Locale,
		appearance:          req.Appearance,
		variables:           cloneOpenUIVariables(req.Variables),
		panel:               req.Panel,
		panelStore:          req.PanelStore,
		sourceID:            req.SourceID,
		sourceOrder:         req.SourceOrder,
		parent:              req.Parent,
		executeNativeAction: req.ExecuteNativeAction,
		revision:            1,
		wake:                make(chan struct{}, 1),
		loading:             true,
	}
	w.block = b
	w.mu.Unlock()

	if req.Capture == nil {
		b.Finish(errors.New("OpenUI block owner is no longer active"))
		if req.Invalidate != nil {
			req.Invalidate()
		}
		return
	}
	submit, valid, err := req.Capture()
	if err != nil {
		b.Finish(err)
		if req.Invalidate != nil {
			req.Invalidate()
		}
		return
	}
	parentCtx := w.parentContext(req.Context)
	if err := parentCtx.Err(); err != nil {
		b.Finish(err)
		if req.Invalidate != nil {
			req.Invalidate()
		}
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	b.mu.Lock()
	b.cancel, b.submit, b.valid = cancel, submit, valid
	b.mu.Unlock()
	go w.run(ctx, b, req.InstanceID, req.Appearance, req.Invalidate)
}

// Close cancels the active workbench of instanceID if open.
func (w *OpenUIWorkbench) Close(instanceID string) {
	if b := w.For(instanceID); b != nil {
		b.mu.Lock()
		if b.cancel != nil {
			b.cancel()
		}
		b.mu.Unlock()
	}
}

// CloseAll cancels any live compatibility workbench session and clears the slot.
func (w *OpenUIWorkbench) CloseAll() {
	if w == nil {
		return
	}
	w.mu.Lock()
	b := w.block
	w.block = nil
	w.mu.Unlock()
	if b != nil {
		b.mu.Lock()
		cancel := b.cancel
		handle := b.handle
		b.mu.Unlock()
		if cancel != nil {
			cancel()
		} else if handle != nil {
			_ = handle.Close()
		}
	}
}

// Reset cancels any live workbench and clears the slot (for tests).
func (w *OpenUIWorkbench) Reset() {
	w.CloseAll()
}

func (w *OpenUIWorkbench) run(ctx context.Context, b *OpenUIWorkbenchBlock, id, appearance string, invalidate func()) {
	notify := func() {
		if invalidate != nil {
			invalidate()
		}
	}
	defer notify()
	b.mu.Lock()
	stop := b.cancel
	b.mu.Unlock()
	if stop != nil {
		defer stop()
	}
	finish := func(err error) {
		b.Finish(err)
	}
	explicitViewer := os.Getenv("WHALEISLE_OPENUI_VIEWER")
	viewer, err := openui.LoadViewer(explicitViewer)
	if err != nil {
		finish(err)
		return
	}
	root := filepath.Join(paths.UserDataDir(), "openui-state-v1")
	b.mu.Lock()
	storageID := b.storeKey
	b.mu.Unlock()
	state, err := openui.ReadState(root, storageID)
	if err != nil {
		finish(err)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		finish(err)
		return
	}
	b.mu.Lock()
	valid := b.valid
	program := b.program
	streaming := b.streaming
	revision := b.revision
	language, locale, variables, panel := b.language, b.locale, cloneOpenUIVariables(b.variables), b.panel
	b.mu.Unlock()
	if valid == nil || !valid() {
		finish(fmt.Errorf("OpenUI owner changed"))
		return
	}
	hostActions := explicitViewer == "" && openui.IsOwnedViewer(viewer) && (runtime.GOOS == "windows" || runtime.GOOS == "darwin")
	handle, err := OpenExperimental(ctx, Options{Enabled: true, HelperPath: HelperPath(exe)}, Document{
		HTML:       viewer,
		Width:      900,
		Appearance: appearance,
		Inline:     false,
		OpenUI: &openui.Render{
			InstanceID:  id,
			Revision:    revision,
			Program:     program,
			Language:    language,
			Locale:      locale,
			Variables:   variables,
			Panel:       panel,
			Streaming:   streaming,
			State:       state,
			HostActions: hostActions,
		},
	})
	if err != nil {
		finish(err)
		return
	}
	defer handle.Close()
	b.mu.Lock()
	b.handle = handle
	b.loading = false
	b.mu.Unlock()
	notify()
	RunOpenUILoop(ctx, b, handle, id, viewer, root, storageID, program, appearance, cloneOpenUIVariables(variables), panel, streaming, valid, notify, finish)
}

// RunOpenUILoop synchronizes program/theme updates with the helper session and
// handles validated renderer events with 0 Hz idle behavior and 40 ms streaming
// coalescing.
func RunOpenUILoop(
	ctx context.Context,
	b *OpenUIWorkbenchBlock,
	handle OpenUIWorkbenchSession,
	id, viewer, root, storageID, program, appearance string,
	variables map[string]string,
	panel, streaming bool,
	valid func() bool,
	invalidate func(),
	finish func(error),
) {
	notify := func() {
		if invalidate != nil {
			invalidate()
		}
	}
	if b.wake == nil {
		b.mu.Lock()
		if b.wake == nil {
			b.wake = make(chan struct{}, 1)
		}
		b.mu.Unlock()
	}
	downloads := openui.NewDownloadAssembler()
	resources := openui.NewResourceAPI()
	b.mu.Lock()
	revision := b.revision
	lastVariables := cloneOpenUIVariables(b.variables)
	if len(lastVariables) == 0 {
		lastVariables = cloneOpenUIVariables(variables)
	}
	lastAppearance := appearance
	b.mu.Unlock()

	var (
		streamTimer    *time.Timer
		lastStreamPush time.Time
	)
	stopTimer := func(tp **time.Timer) {
		if *tp == nil {
			return
		}
		if !(*tp).Stop() {
			select {
			case <-(*tp).C:
			default:
			}
		}
		*tp = nil
	}
	defer stopTimer(&streamTimer)

	syncState := func() bool {
		if valid != nil && !valid() {
			finish(fmt.Errorf("OpenUI owner changed; renderer closed"))
			return false
		}
		b.mu.Lock()
		latest, live, currentAppearance, currentRevision := b.program, b.streaming, b.appearance, b.revision
		currentVariables, currentLanguage, currentLocale := cloneOpenUIVariables(b.variables), b.language, b.locale
		b.mu.Unlock()
		if latest != program || live != streaming || currentRevision != revision {
			if live && !lastStreamPush.IsZero() && time.Since(lastStreamPush) < openUIStreamCoalesceDelay {
				if streamTimer == nil {
					streamTimer = time.NewTimer(openUIStreamCoalesceDelay - time.Since(lastStreamPush))
				}
			} else {
				stopTimer(&streamTimer)
				if e := handle.UpdateOpenUI(openui.Render{
					InstanceID: id,
					Revision:   currentRevision,
					Program:    latest,
					Language:   currentLanguage,
					Locale:     currentLocale,
					Variables:  currentVariables,
					Panel:      panel,
					Streaming:  live,
					State:      json.RawMessage(`{}`),
				}); e != nil {
					finish(e)
					return false
				}
				downloads = openui.NewDownloadAssembler()
				program, streaming, revision = latest, live, currentRevision
				if live {
					lastStreamPush = time.Now()
				} else {
					lastStreamPush = time.Time{}
				}
			}
		}
		if currentAppearance != lastAppearance || !equalOpenUIVariables(currentVariables, lastVariables) {
			if e := handle.SetTheme(currentAppearance, openUIPreviewVariables(currentVariables)); e != nil {
				finish(e)
				return false
			}
			lastAppearance = currentAppearance
			lastVariables = cloneOpenUIVariables(currentVariables)
		}
		return true
	}

	if !syncState() {
		return
	}

	for {
		var streamC <-chan time.Time
		if streamTimer != nil {
			streamC = streamTimer.C
		}
		select {
		case <-ctx.Done():
			finish(nil)
			return
		case <-handle.Done():
			finish(nil)
			return
		case <-b.wake:
			if !syncState() {
				return
			}
		case <-streamC:
			streamTimer = nil
			if !syncState() {
				return
			}
		case raw, ok := <-handle.Events():
			if !ok {
				finish(nil)
				return
			}
			if valid != nil && !valid() {
				finish(fmt.Errorf("OpenUI owner changed"))
				return
			}
			event, e := openui.ValidateEvent(json.RawMessage(raw), id)
			if e != nil {
				finish(e)
				return
			}
			if event.Revision > 0 && event.Type != "state" {
				b.mu.Lock()
				currentRevision := b.revision
				b.mu.Unlock()
				if event.Revision != currentRevision {
					continue
				}
			}
			switch event.Type {
			case "download-part":
				if err := downloads.Add(event); err != nil {
					_ = handle.ReplyOpenUIAPI(openui.ActionResponse(event, err))
					downloads = openui.NewDownloadAssembler()
				}
			case "panel":
				b.mu.Lock()
				ps, source, order := b.panelStore, b.sourceID, b.sourceOrder
				b.mu.Unlock()
				if ps != nil {
					if e := ps.Publish(source, order, event.Operation); e != nil {
						b.mu.Lock()
						b.failLocked(e)
						b.mu.Unlock()
					}
				}
			case "title":
				// Child title does not replace the native owner or source identity.
			case "media":
				// The workbench window shows no private native media seat.
				_ = handle.ReplyOpenUIAPI(openui.ActionResponse(event, fmt.Errorf("OpenUI private media is unavailable for this surface")))
			case "clipboard", "open-url", "download":
				if event.Type == "download" {
					if e := downloads.Complete(&event); e != nil {
						_ = handle.ReplyOpenUIAPI(openui.ActionResponse(event, e))
						continue
					}
					downloads = openui.NewDownloadAssembler()
				}
				if ps, ok := any(handle).(*Session); ok {
					b.mu.Lock()
					execNative := b.executeNativeAction
					b.mu.Unlock()
					if execNative != nil {
						response := execNative(ctx, b, ps, valid, event)
						if (valid == nil || valid()) && ctx.Err() == nil {
							if replyErr := handle.ReplyOpenUIAPI(response); replyErr != nil {
								b.mu.Lock()
								b.failLocked(replyErr)
								b.mu.Unlock()
							}
						}
					}
				}
			case "api-request":
				go func(request openui.Event) {
					if (valid != nil && !valid()) || ctx.Err() != nil {
						return
					}
					response := resources.Handle(ctx, request)
					if (valid != nil && !valid()) || ctx.Err() != nil {
						return
					}
					if replyErr := handle.ReplyOpenUIAPI(response); replyErr != nil && ctx.Err() == nil {
						b.mu.Lock()
						b.failLocked(replyErr)
						b.mu.Unlock()
						notify()
					}
				}(event)
			case "state":
				if e = openui.SaveState(root, storageID, event.State); e != nil {
					b.mu.Lock()
					b.failLocked(e)
					b.mu.Unlock()
				}
			case "assistant":
				if openui.IsWhaleViewer(viewer) && event.RequestID != "" {
					b.mu.Lock()
					submit := b.submit
					sourceRevision := b.revision
					b.mu.Unlock()
					go func(action openui.Event) {
						b.mu.Lock()
						current := b.revision == sourceRevision
						b.mu.Unlock()
						var err error
						if submit == nil || !current || (valid != nil && !valid()) || ctx.Err() != nil {
							err = fmt.Errorf("Whale UI action owner changed")
						} else {
							err = submit(ctx, action.ActionText())
						}
						if (valid == nil || valid()) && ctx.Err() == nil {
							if e := handle.ReplyOpenUIAPI(openui.ActionResponse(action, err)); e != nil {
								b.mu.Lock()
								b.failLocked(e)
								b.mu.Unlock()
							}
						}
						notify()
					}(event)
				} else {
					ev := event
					b.mu.Lock()
					b.action = &ev
					b.mu.Unlock()
				}
			case "error":
				b.mu.Lock()
				b.failLocked(fmt.Errorf("%s", event.Message))
				b.mu.Unlock()
			case "resolved":
				b.mu.Lock()
				if openui.ResolvedCurrent(event, b.program, b.revision) {
					b.err = ""
				}
				b.mu.Unlock()
			}
			notify()
		}
	}
}

func cloneOpenUIVariables(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func equalOpenUIVariables(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func openUIPreviewVariables(v map[string]string) map[string]string {
	out := map[string]string{}
	for _, key := range []string{"--bg", "--background", "--surface", "--text", "--text-secondary", "--border", "--accent"} {
		if value := v[key]; value != "" {
			out[key] = value
		}
	}
	return out
}
