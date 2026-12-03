package ui

import (
	"math"
	"slices"
	"sync"
	"time"
	"weak"

	"github.com/egoist/mygo/internal/platform"
	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/internal/text"
	"github.com/egoist/mygo/transfer"
)

// host is where a runtime's frames go: a window's surface, or memory for
// headless rendering and tests.
type host interface {
	size() (w, h, scale float32)
	// pixels reports whether size returns device pixels rather than DIPs, as a
	// window's surface does. The view lays out in DIPs and paint multiplies them
	// by scale, so a pixel size is divided by scale first.
	pixels() bool
	// refreshRate returns how many times a second the display refreshes,
	// 0 when unknown.
	refreshRate() float32
	// occluded reports whether nothing of the window shows, as when other
	// windows cover it.
	occluded() bool
	// workArea reports the orientation of the work area of the screen
	// showing the window (Context.DisplayLandscape).
	workArea() (landscape, known bool)
	present(s *scene.Scene)
	requestFrame()
	setCursor(Cursor)
	setTextInput(t platform.TextInputState)
	updateAccessibility(tree *platform.AccessTree)
	readClipboard() string
	writeClipboard(string)
	startDrag()
	startDataDrag(transfer.Data, any, transfer.DragOptions, float32, float32) error
	cancelDataDrag()
	setDropFormats([]transfer.Format)
	titleBarDoubleClicked()
	isDark() bool
	preferences() platform.Preferences
	titleBar() TitleBar
	// vibrancy reports whether the window shows a material where the
	// frames are transparent.
	vibrancy() bool
	// invalidate asks for a frame from any goroutine.
	invalidate()
	// post runs fn on the main thread soon; it is safe from any goroutine.
	post(fn func())
	openURL(url string, done func(error))
	// popupMenu shows a context menu at (x, y) after the event being
	// handled; chosen receives the ID of the item chosen.
	popupMenu(m *platform.Menu, x, y float32, chosen func(id int))
}

// engine runs the user interface of one window: it builds frames with
// the view function, lays them out, paints them and routes input to the
// elements of the last frame. Main thread only, except where noted.
type engine struct {
	decorations     decorationState
	owner           weak.Pointer[engine]
	epoch           uint64
	parts           []any
	public          *Context
	arena           *elementOwner
	handleChecks    bool
	inputObservers  []func(InputEvent)
	lastInputAt     time.Time
	keyCaptures     []func(InputEvent) bool
	afterInputs     []inputAction
	inputs          []*node
	inputAt         int
	afterInputAt    int
	applyingInputs  bool
	notices         []*state
	typedInputs     []*state
	focusFields     map[any]*focusField
	refs            []*refState
	actions         []action
	textInputClosed bool
	view            func(*context)
	host            host
	c               context
	text            *text.System
	scene           scene.Scene
	painter         Painter
	glyphRun        glyphRun
	// measured are the last spans laid out outside elements (richParams).
	measured     [8]measuredSpans
	nextMeasured int
	paths        paths
	svgs         svgs
	flex         flexScratch
	grid         gridScratch
	// under is the painter's stack of opaque backgrounds, kept from one
	// frame to the next.
	under []Rect

	states map[uint64]*state
	// touched are the states the pass building touched (lookState), and
	// earlier those touched before it, by an earlier pass of the frame or
	// between frames; live are those the last frame built. dormant are the
	// states of pages Routers keep out of sight, which prune looks at again
	// only when the pages kept change (keptSig), dormantNew those it adds,
	// and keptMemo whether a page is kept, as prune finds out.
	touched, earlier, live []*state
	dormant, dormantNew    []*state
	dormantScratch         []*state
	dormantLen             int
	keptSig                uint64
	keptMemo               map[uint64]bool
	// memos are the memo regions, by the ID of their elements (memo.go);
	// memoBuilt, memoKept and memoLaid count the regions built, kept and
	// kept laid out, binds the Handles bound, and commitMemo is the region
	// around the elements being committed.
	memos                         map[uint64]*memoRegion
	memoBuilt, memoKept, memoLaid int
	memoCommitted, memoDescribed  int
	bindLog                       []memoBind
	commitMemo                    uint64
	// free are states pruned, which new elements take: rows coming into
	// a list's view take those of rows that went out of it.
	free       []*state
	frame      uint64
	buildCount uint64
	// pass is the pass of the view building the frame: the last one
	// builds the elements that stay.
	pass int

	// What the last frame laid out, for input until the next one: the
	// focus order, with the scope of each element, and the dialog on top.
	hits               []hit
	focusOrder         []uint64
	focusScopes        []focusScope
	modal              uint64
	dialogCloseRequest uint64
	// modalLayer is the element at the top of the overlay holding the
	// dialog on top, which assistive technology sees with what is above.
	modalLayer  uint64
	commitScope focusScope
	// The focus groups of the frame, the group of each element of the
	// focus order in one, and the element of each that had the focus
	// last.
	// clickLater are the elements the view clicked, as a toolbar's
	// overflow menu does, whose clicks the next pass sees.
	clickLater []uint64
	groups     map[uint64]groupInfo
	memberOf   map[uint64]uint64
	groupLast  map[uint64]uint64
	// openers are the elements that had the focus as overlays opened, by
	// overlay; downs the elements the pointer went down on since the last
	// pass (0 for none), for PressedOutside.
	openers   map[uint64]uint64
	downs     []uint64
	regs      []shortcutReg
	nextRegs  []shortcutReg
	delivered []shortcutReg
	physical  physicalShortcutState

	// trans are the transitions of the elements given one, by ID
	// (transition.go), exitTrans are those built in the current frame with an
	// Exit motion (so snapshotExits skips iterating trans when none exist),
	// and laidW and laidH the size the last frame was laid out at.
	trans        map[uint64]*transition
	exitTrans    []*transition
	laidW, laidH float32
	// insp is the inspector (inspector.go); dupKeys are the duplicate keys
	// reported, and warnings what the inspector lists.
	insp     inspector
	dupKeys  map[uint64]bool
	warnings []string
	// strict makes mistakes found while building panic, as duplicate keys
	// do in a Tester.
	strict bool
	// clock is the time of frames for tests, time.Now when nil.
	clock func() time.Time

	pointerX, pointerY float32
	pointerIn          bool
	hover              []uint64
	// chain is a buffer for the elements under the pointer.
	chain       []uint64
	pressed     *state
	pressButton int
	focused     uint64
	// texts are selectable paragraphs in build order; selection spans those
	// of one Selectable container (textselection.go).
	texts         []*state
	selection     textSelection
	focusVisible  bool
	windowFocused bool
	keys          []keyEvent
	menu          menuState
	// toasts are the toasts the window holds, oldest first, and
	// toastList those showing, as ToastViewportBase gives them; their time
	// stops while toastsPaused. A viewport of them was built in the pass
	// toastPass of the frame toastFrame.
	toasts       []toast
	nextToast    uint64
	toastList    []Toast
	toastsPaused bool
	toastFrame   uint64
	toastPass    int
	// mods are the modifiers of the last pointer event.
	mods Modifiers

	consumed bool
	// animating is set as a frame builds when something moves, for another
	// frame built anew; repainting as it paints when only drawings move
	// (Painter.AnimationFrame), for a frame painting its elements again,
	// and repaintAt to when drawings change next (Painter.After). redraw
	// tells that the next frame may paint again, as no event came and
	// nothing else asked for one since; painted is the size and scale of
	// the window, and gen the text system's Generation, as the last frame
	// was built. repaintTimer asks for a frame at repaintDue, unless one
	// came or was asked for since. held tells that what moves waits for
	// the window to show.
	animating    bool
	repainting   bool
	repaintAt    time.Time
	redraw       bool
	fastScroll   bool
	wheelStepped bool
	paintSeq     uint64
	held         bool
	heldWake     time.Time
	painted      [3]float32
	gen          uint64
	repaintTimer *time.Timer
	repaintDue   time.Time
	// late is set when lists built elements while laying out.
	late bool
	// Smooth wheel scroll state for discrete mouse wheel ticks (!precise) on
	// real window surfaces (or tests with smoothWheelInTest).
	wheelID           uint64
	wheelRemainX      float64
	wheelRemainY      float64
	wheelLast         time.Time
	smoothWheelInTest bool
	// Pending fast-path scroll deltas/targets (Precise wheel, ReduceMotion
	// wheel, and scrollbar thumb drag) applied inside scrollFrame.
	fastScrollID       uint64
	fastScrollDX       float64
	fastScrollDY       float64
	fastScrollAbs      bool
	fastScrollToX      float64
	fastScrollToY      float64
	scrollHoverPending bool
	scrollTrackID      uint64
	scrollSettleTimer  *time.Timer
	scrollSettleDue    time.Time
	// revealIDs are the elements to scroll into view once the frame is
	// laid out.
	revealIDs []uint64
	wakeMu    sync.Mutex
	wakeAt    time.Time
	timer     *time.Timer
	cursor    Cursor
	// ime is the text input state the host has, and base the rune of the
	// focused editor its text starts at.
	ime struct {
		state platform.TextInputState
		base  int
	}
	// drag is the value being dragged within the window.
	drag        *valueDrag
	incoming    *platform.DataDragEvent
	dataOver    uint64
	closed      bool
	dropFormats []transfer.Format
	dropScratch []transfer.Format
	// kept are the pages of the history that Routers keep, and commitPage
	// the page around the elements being committed.
	kept       map[uint64]bool
	commitPage uint64
	// announcements are the texts for assistive technology to read out
	// (Context.Announce).
	announcements []string
	// stats measures frames for MYGO_FRAME_STATS, nil when it is unset.
	stats *frameStats
	// dropOver is the element files are dragged over; access is true once
	// assistive technology asked for the content.
	dropOver uint64
	access   bool
	// accTrees hold the last frame's and current frame's accessibility trees
	// (alternated by accSlot) to reuse backing slices cleanly, accLast points
	// to the tree the host got last (numbered accSeq), and accChanged tracks
	// the node indexes that changed since (updateAccess).
	accTrees   [2]platform.AccessTree
	accDeltas  [2]platform.AccessDelta
	accChanged [2][]int
	accLast    *platform.AccessTree
	accSlot    uint8
	accSeq     uint64
	accPainted [3]float32
	blinkStart time.Time
	inFrame    bool
	dark       bool
	darkKnown  bool
	// prefs are the desktop's preferences, read once until they change.
	prefs      Preferences
	prefsKnown bool
	// theme is the default theme, which follows the appearance and the
	// preferences, made once until they change (themeOK); each pass
	// starts from a copy, passTheme, which the view may change.
	theme      Theme
	themeOK    bool
	passTheme  Theme
	collect    bool
	labels     []labelNode
	tips       tooltips
	scrollDrag scrollDrag
	lastPress  struct {
		at     time.Time
		x, y   float32
		id     uint64
		clicks int
	}
}

// scrollDrag is the scroll bar thumb being dragged: where the pointer
// and the offset started, and the size of the content then, which the
// thumb keeps until it is let go, as the rows of a List measured
// meanwhile change it.
type scrollDrag struct {
	st                 *state
	start              float32
	from               float64
	contentW, contentH float64
	horizontal         bool
}

// labelNode is an element showing or labeled with text, for tests and
// assistive technology.
type labelNode struct {
	id   uint64
	text string
	r    Rect
}

type hit struct {
	st    *state
	r     Rect
	flags uint32
}

type shortcutReg struct {
	pageOnly bool // never claims input from editors, custom input widgets or overlays
	id       uint64
	mods     Modifiers
	key      Key
	// overlay marks the registration of an overlay (overlayShortcut),
	// made serial-th in its pass: the overlay made last is on top.
	overlay bool
	serial  int32
}

type keyEvent struct {
	mods Modifiers
	key  Key
}

func newRuntime(view func(*context), h host) *engine {
	rt := &engine{view: view, host: h, text: textSystem(), states: map[uint64]*state{}, windowFocused: true}
	rt.c.rt = rt
	rt.owner = weak.Make(rt)
	rt.arena = &elementOwner{rt: rt}
	rt.public = &Context{rt: rt, services: Services{owner: rt.owner}}
	rt.handleChecks = developmentHandles
	if frameStatsOn || frameTrace != nil {
		// A trace measures every frame but logs none of them: MYGO_FRAME_STATS
		// still decides which frames reach the log.
		threshold := frameStatsThreshold
		if !frameStatsOn {
			threshold = math.MaxInt64
		}
		rt.stats = newFrameStats(threshold)
	}
	return rt
}

func (rt *engine) defaultTheme() *Theme {
	if !rt.darkKnown {
		rt.dark, rt.darkKnown = rt.host.isDark(), true
		rt.themeOK = false
	}
	if !rt.prefsKnown {
		rt.themeOK = false
	}
	if !rt.themeOK {
		t := LightTheme()
		if rt.dark {
			t = DarkTheme()
		}
		t.follow(rt.preferences())
		rt.theme, rt.themeOK = *t, true
	}
	rt.passTheme = rt.theme
	return &rt.passTheme
}

// themeChanged follows a change of the system appearance, or of the
// desktop's preferences.
func (rt *engine) themeChanged() {
	traceCause(rt, causeTheme)
	rt.redraw, rt.fastScroll, rt.repaintDue = false, false, time.Time{}
	rt.darkKnown, rt.prefsKnown = false, false
	rt.host.requestFrame()
}

// runFrame builds, lays out, paints and presents a frame.
func (rt *engine) runFrame() {
	if rt.inFrame || rt.closed {
		return
	}
	rt.inFrame = true
	defer func() { rt.inFrame = false }()

	rt.frame++
	rt.buildCount++
	if rt.scrollHoverPending {
		rt.scrollHoverPending = false
		if rt.pressed == nil {
			old := rt.hover
			var chain []uint64
			if rt.pointerIn {
				chain = rt.appendHitChain(rt.chain[:0], rt.pointerX, rt.pointerY)
			}
			if !slices.Equal(old, chain) {
				rt.hover = chain
				rt.memoHover(old, chain)
				rt.chain = old[:0]
			} else if chain != nil {
				rt.chain = chain[:0]
			}
		}
	}
	rt.scrollTrackID = 0
	rt.stopScrollSettle()
	rt.stats.begin(rt)
	now := rt.now()
	w, h, scale := rt.host.size()
	if scale <= 0 {
		scale = 1
	}
	// A surface reports the window in device pixels, while a headless host
	// reports DIPs; the view lays out in DIPs and paint multiplies them back up
	// by scale. Laying out the pixel size would give the scene scale times the
	// room the window has, clipping its right and bottom edges on a scaled
	// display.
	rt.painted = [3]float32{w, h, scale}
	if rt.host.pixels() {
		w, h = w/scale, h/scale
	}
	// The content takes the room the inspector leaves.
	appW := rt.insp.contentWidth(w)
	rt.insp.lap(-1)
	rt.c.titleBar = rt.host.titleBar()
	rt.c.vibrancy = rt.host.vibrancy()
	rt.text.BeginFrame()
	rt.gen = rt.text.Generation()
	rt.animating, rt.repainting, rt.repaintAt = false, false, time.Time{}
	rt.routeKeys()
	if rt.drag != nil {
		// The source's element is this frame's, if it builds one.
		rt.drag.elem = nil
		rt.dragScroll()
	}
	rt.scrollTextSelection()
	if rt.wheelStepped {
		rt.wheelStepped = false
	} else {
		rt.stepWheelScroll(now, false)
	}
	rt.flushPendingFastScroll()

	// An event handled while building (a click, an edit) may change what
	// was built before it: build again, so the frame shows the outcome.
	for pass := 0; pass < 3; pass++ {
		rt.pass = pass
		rt.consumed = false
		rt.nextRegs = rt.nextRegs[:0]
		rt.physical.next = rt.physical.next[:0]
		rt.physical.nextTerminals = nil
		clear(rt.kept)
		rt.c.reset(now, appW, h)
		rt.view(&rt.c)
		if rt.closed {
			// The view closed the window, as a close button does: the
			// window is gone at once on Windows, and the frame with it.
			return
		}
		rt.buildToasts(&rt.c)
		rt.buildMenuOverlay(&rt.c)
		if ov := rt.c.overlay; ov != nil {
			rt.c.root.add(ov)
		} else if rt.overlayExitPending() {
			// An overlay element is still leaving as an exit copy; the
			// layer stays for it though nothing builds an overlay now.
			rt.c.root.add(rt.c.overlayRoot())
		}
		if rt.insp.open {
			rt.buildInspector(&rt.c, appW, w, h)
		}
		rt.applyInputs()
		rt.finishInputs()
		// Commit derived values while callbacks still hold this pass's
		// bindings. Delivered callbacks do not repeat in the next pass.
		rt.runNoticeActions()
		rt.applyFocusRequests()
		rt.runActions()
		rt.prepareSelectable(rt.c.root)
		rt.resolveMenu()
		rt.endPass()
		if rt.closed {
			return // an action closed it
		}
		if !rt.consumed {
			break
		}
	}
	if rt.stats != nil {
		rt.stats.passes = rt.pass + 1
	}
	rt.stats.lap(phaseBuild)
	rt.insp.lap(0)
	root := rt.c.root
	layoutTree(root, appW, h)
	rt.commit(root, w, h)
	hoverLayoutFrame := false
	if rt.pointerIn && rt.pressed == nil && rt.scrollDrag.st == nil && rt.menu.overlay == nil {
		chain := rt.appendHitChain(rt.chain[:0], rt.pointerX, rt.pointerY)
		if !slices.Equal(chain, rt.hover) {
			old := rt.hover
			wasShown := rt.tips.shown
			tipHoveredGone := rt.tips.hover != 0 && !slices.Contains(chain, rt.tips.hover)
			rt.hover = chain
			rt.memoHover(old, chain)
			rt.updateCursor()
			rt.chain = old[:0]
			if hoverLeftNeedsFrame(rt, old, rt.hover) || wasShown != 0 || tipHoveredGone {
				hoverLayoutFrame = true
			}
		} else {
			rt.chain = chain[:0]
		}
	}
	if requested := rt.dialogCloseRequest; requested != 0 {
		if owner := rt.states[requested]; owner == nil || owner.dialogBaseFrame != rt.frame {
			rt.dialogCloseRequest = 0
		}
	}
	rt.commitFocusBindings()
	clear(rt.texts)
	rt.texts = rt.texts[:0]
	rt.collectSelectable(root, false)
	rt.syncTextSelection()
	rt.stats.lap(phaseLayout)
	rt.insp.lap(1)
	if rt.insp.open {
		rt.insp.snapshot(rt, root)
	}
	rt.paint(root, w, h, scale)
	for try := 0; try < 2 && rt.text.Full(); try++ {
		// The glyph atlas filled up and left some out: make room, keeping
		// what the frame draws, and paint it again.
		rt.text.MakeRoom()
		rt.paint(root, w, h, scale)
	}
	rt.stats.lap(phasePaint)
	rt.insp.lap(2)
	rt.host.present(&rt.scene)
	rt.stats.lap(phasePresent)
	rt.prune()
	rt.syncDropFormats()
	rt.prunePictures()
	rt.text.EndFrame()
	rt.regs, rt.nextRegs = rt.nextRegs, rt.regs
	rt.acceptPhysicalShortcuts()
	rt.updateTextInput()
	rt.updateCursor()
	if rt.access || hasAccessTreeHook() {
		rt.updateAccess(false)
	}
	if h, ok := rt.host.(*headless); ok {
		// For tests, whether assistive technology reads the window or not.
		h.announced = append(h.announced, rt.announcements...)
	}
	rt.announcements = rt.announcements[:0]
	rt.next()
	if hoverLayoutFrame && !rt.host.occluded() {
		rt.redraw = false
		rt.fastScroll = false
		rt.host.requestFrame()
	}
	rt.armTimer()
	rt.showMenu()
	rt.snapshotExits()
	rt.c.finish()
	rt.stats.end(rt)
}

// now returns the time, which tests set (clock).
func (rt *engine) now() time.Time {
	if rt.clock != nil {
		return rt.clock()
	}
	return time.Now()
}

// next asks for the frame that what moves needs: one built anew while the
// view animates, one painting the elements again while only drawings move,
// as soon as the display can show it or when they change next. While
// nothing of the window shows, what moves waits until some of it does
// (SurfaceShown) rather than draw frames nobody sees, as browsers pause
// the animation frames of windows out of sight.
func (rt *engine) next() {
	rt.redraw, rt.fastScroll, rt.repaintDue, rt.held = false, false, time.Time{}, false
	scrollPending := rt.hasPendingFastScroll()
	moving := rt.animating || scrollPending || rt.repainting || !rt.repaintAt.IsZero()
	switch {
	case moving && rt.host.occluded():
		rt.held = true
	case rt.animating:
		traceCause(rt, causeAnimation)
		rt.host.requestFrame()
	case scrollPending:
		traceCause(rt, causeRepaint)
		rt.fastScroll = true
		rt.host.requestFrame()
	case rt.repainting:
		traceCause(rt, causeRepaint)
		rt.redraw = true
		rt.host.requestFrame()
	case !rt.repaintAt.IsZero():
		rt.redraw, rt.repaintDue = true, rt.repaintAt
		d := max(rt.repaintAt.Sub(rt.now()), time.Millisecond)
		if rt.repaintTimer == nil {
			rt.repaintTimer = time.AfterFunc(d, func() { rt.host.post(rt.repaintNow) })
		} else {
			rt.repaintTimer.Reset(d)
		}
		if rt.scrollHoverPending || rt.scrollTrackID != 0 {
			rt.armScrollSettle()
		} else {
			rt.stopScrollSettle()
		}
		return
	}
	if rt.repaintTimer != nil {
		rt.repaintTimer.Stop()
	}
	if !scrollPending && !rt.animating && rt.scrollDrag.st == nil && (rt.scrollHoverPending || rt.scrollTrackID != 0) && !rt.host.occluded() {
		rt.armScrollSettle()
	} else {
		rt.stopScrollSettle()
	}
}

// repaintNow asks for the frame that Painter.After asked for, unless
// another frame came, or was asked for, since. An event since that asked
// for none, as the pointer moving over elements that do not look at it,
// leaves it due: it builds the view anew, in case the event changed what
// the view shows.
func (rt *engine) repaintNow() {
	if !rt.repaintDue.IsZero() && !rt.now().Before(rt.repaintDue.Add(-time.Millisecond)) {
		rt.repaintDue = time.Time{}
		if rt.host.occluded() {
			rt.held = true
			return
		}
		traceCause(rt, causePaintAfter)
		rt.host.requestFrame()
	}
}

// surfaceFrame draws the frame the surface asked for: the last frame's
// elements painted again when only drawings or smooth wheel scroll offsets
// moved since, else a frame built anew.
func (rt *engine) surfaceFrame() {
	w, h, scale := rt.host.size()
	sameSurface := !rt.inFrame && rt.c.root != nil &&
		rt.painted == [3]float32{w, h, scale} && rt.text.Generation() == rt.gen
	if sameSurface && rt.fastScroll {
		if scale <= 0 {
			scale = 1
		}
		lw, lh := w, h
		if rt.host.pixels() {
			lw, lh = w/scale, h/scale
		}
		if rt.scrollFrame(lw, lh, scale) {
			return
		}
	}
	if sameSurface && rt.redraw {
		if scale <= 0 {
			scale = 1
		}
		if rt.host.pixels() {
			w, h = w/scale, h/scale
		}
		rt.repaintFrame(w, h, scale)
		return
	}
	rt.runFrame()
}

func canFastScrollContainer(rt *engine, s *state) bool {
	if rt.c.root == nil || rt.insp.open || s == nil || s.node == nil || s.node.st != s || s.node.id != s.id {
		return false
	}
	if s.editor != nil {
		return false
	}
	if f := s.node.list; f != nil {
		if f.s == nil || f.s.Header != nil || f.s.read || len(f.rows) == 0 {
			return false
		}
	}
	return true
}

func (rt *engine) clearFastScroll() {
	rt.fastScrollID = 0
	rt.fastScrollDX, rt.fastScrollDY = 0, 0
	rt.fastScrollAbs = false
	rt.fastScrollToX, rt.fastScrollToY = 0, 0
}

func (rt *engine) hasPendingFastScroll() bool {
	return (rt.wheelID != 0 && (rt.wheelRemainX != 0 || rt.wheelRemainY != 0)) ||
		(rt.fastScrollID != 0 && (rt.fastScrollDX != 0 || rt.fastScrollDY != 0 || rt.fastScrollAbs))
}

func (rt *engine) stopScrollSettle() {
	rt.scrollSettleDue = time.Time{}
	if rt.scrollSettleTimer != nil {
		rt.scrollSettleTimer.Stop()
	}
}

func (rt *engine) armScrollSettle() {
	if !rt.scrollSettleDue.IsZero() {
		return
	}
	const settleDelay = 100 * time.Millisecond
	rt.scrollSettleDue = rt.now().Add(settleDelay)
	if !rt.isHeadless() && !rt.host.occluded() {
		if rt.scrollSettleTimer == nil {
			rt.scrollSettleTimer = time.AfterFunc(settleDelay, func() { rt.host.post(rt.settleScroll) })
		} else {
			rt.scrollSettleTimer.Reset(settleDelay)
		}
	}
}

func (rt *engine) settleScroll() {
	if rt.closed || rt.host.occluded() || rt.hasPendingFastScroll() || rt.scrollDrag.st != nil {
		return
	}
	rt.scrollSettleDue = time.Time{}
	if rt.scrollHoverPending {
		rt.scrollHoverPending = false
		if rt.pressed == nil {
			var chain []uint64
			if rt.pointerIn {
				chain = rt.hitChain(rt.pointerX, rt.pointerY)
			}
			rt.setHover(chain)
		}
	}
	if rt.scrollTrackID != 0 {
		id := rt.scrollTrackID
		rt.scrollTrackID = 0
		if s := rt.states[id]; s != nil {
			rt.memoDirty(s.memo)
			rt.memoDirty(s.id)
			rt.requestFrame()
		}
	}
}

func (rt *engine) flushPendingFastScroll() {
	if rt.fastScrollID == 0 {
		return
	}
	s := rt.states[rt.fastScrollID]
	absScroll := rt.fastScrollAbs
	toX, toY := rt.fastScrollToX, rt.fastScrollToY
	dx, dy := rt.fastScrollDX, rt.fastScrollDY
	rt.clearFastScroll()
	if s == nil {
		return
	}
	moved := false
	if absScroll {
		if toX != s.scrollX || toY != s.scrollY {
			s.scrollTo(toX, toY)
			moved = true
		}
	} else {
		mx, my := scrollByFloat(s, dx, dy)
		moved = mx || my
	}
	if moved {
		rt.memoDirty(s.memo)
		rt.memoDirty(s.id)
	}
}

// requestFastScrollFrame schedules a smooth wheel, precision scroll, or
// scrollbar-drag frame without forcing a full view rebuild when the existing
// tree can be shifted in place.
func (rt *engine) requestFastScrollFrame() {
	if rt.inFrame {
		return
	}
	rt.stopScrollSettle()
	if rt.c.root != nil && !rt.insp.open && !rt.animating {
		traceCause(rt, causeRepaint)
		rt.fastScroll = true
		rt.host.requestFrame()
		return
	}
	rt.requestFrame()
}

// scrollFrame advances scroll offsets on the existing layout tree without
// rebuilding the view or re-running layoutTree, returning false to fall back to
// a full runFrame when virtual rows or editor layout require a rebuild.
func (rt *engine) scrollFrame(w, h, scale float32) bool {
	if rt.insp.open || !rt.hasPendingFastScroll() {
		return false
	}
	isWheel := false
	var s *state
	if rt.fastScrollID != 0 {
		s = rt.states[rt.fastScrollID]
	} else if rt.wheelID != 0 {
		s = rt.states[rt.wheelID]
		isWheel = true
	}
	if !canFastScrollContainer(rt, s) {
		return false
	}
	e := s.node

	now := rt.now()
	oldX, oldY := s.scrollX, s.scrollY
	if isWheel {
		rt.stepWheelScroll(now, true)
	} else {
		absScroll := rt.fastScrollAbs
		toX, toY := rt.fastScrollToX, rt.fastScrollToY
		reqDX, reqDY := rt.fastScrollDX, rt.fastScrollDY
		rt.clearFastScroll()
		if absScroll {
			if s.flags&flagScrollX != 0 {
				toX = max(0, min(toX, s.contentW-float64(s.w)))
			} else {
				toX = s.scrollX
			}
			if s.flags&flagScrollY != 0 {
				toY = max(0, min(toY, s.contentH-float64(s.h)))
			} else {
				toY = s.scrollY
			}
			s.scrollTo(toX, toY)
		} else {
			scrollByFloat(s, reqDX, reqDY)
		}
	}
	dx := float32(s.scrollX - oldX)
	dy := float32(s.scrollY - oldY)
	if f := e.list; f != nil && !listCoversViewport(e, dy) {
		// Virtual list scrolled past its already-built overscan rows; fall
		// back to runFrame without re-stepping the wheel or fast-scroll delta.
		if isWheel {
			rt.wheelStepped = true
		}
		rt.memoDirty(s.memo)
		rt.memoDirty(s.id)
		return false
	}
	if e.track != nil {
		s.track = e.track
		e.track.X, e.track.Y = float32(s.scrollX), float32(s.scrollY)
		mx, my := e.maxScroll()
		e.track.MaxX, e.track.MaxY = float32(mx), float32(my)
	}

	rt.inFrame = true
	defer func() { rt.inFrame = false }()
	rt.stats.begin(rt)
	start := time.Now()
	rt.c.now = now
	rt.text.BeginFrame()
	rt.repainting, rt.repaintAt = false, time.Time{}

	if dx != 0 || dy != 0 {
		for ch := e.first; ch != nil; ch = ch.next {
			if ch.flags&flagAbsolute == 0 || ch.leaving == 1 {
				shiftSubtree(ch, -dx, -dy)
			}
		}
	}
	root := rt.c.root
	rt.commit(root, w, h)
	var cursorChain []uint64
	var scratchChain []uint64
	if rt.pointerIn && rt.pressed == nil && rt.scrollDrag.st == nil {
		chain := rt.appendHitChain(rt.chain[:0], rt.pointerX, rt.pointerY)
		if !slices.Equal(chain, rt.hover) {
			if hoverNeedsFrame(rt, rt.hover, chain) {
				// Defer hover-driven memo rebuilds until scrolling settles so
				// scrolling across .Hovered() controls stays on scrollFrame.
				rt.scrollHoverPending = true
				cursorChain = chain
				scratchChain = chain
			} else {
				old := rt.hover
				rt.hover = chain
				rt.memoHover(old, chain)
				rt.chain = old[:0]
				cursorChain = rt.hover
			}
		} else {
			rt.chain = chain[:0]
			cursorChain = rt.hover
		}
	} else {
		cursorChain = rt.hover
	}
	rt.paint(root, w, h, scale)
	for try := 0; try < 2 && rt.text.Full(); try++ {
		rt.text.MakeRoom()
		rt.paint(root, w, h, scale)
	}
	rt.stats.lap(phasePaint)
	rt.insp.repainted(time.Since(start))
	rt.host.present(&rt.scene)
	rt.stats.lap(phasePresent)
	rt.text.EndFrame()
	rt.updateCursorFor(cursorChain)
	if scratchChain != nil {
		rt.chain = scratchChain[:0]
	}
	if rt.access || hasAccessTreeHook() {
		rt.updateAccess(false)
	}
	if e.track != nil && (dx != 0 || dy != 0) {
		wheelDone := isWheel && (rt.wheelID == 0 || (rt.wheelRemainX == 0 && rt.wheelRemainY == 0))
		edgeCrossed := (oldX == 0) != (s.scrollX == 0) || (oldY == 0) != (s.scrollY == 0)
		if wheelDone || edgeCrossed || (rt.isHeadless() && !rt.smoothWheelInTest) {
			rt.scrollTrackID = 0
			rt.memoDirty(s.memo)
			rt.memoDirty(s.id)
			rt.animating = true
		} else {
			rt.scrollTrackID = s.id
		}
	}
	rt.next()
	rt.stats.end(rt)
	return true
}

// listCoversViewport reports whether the rows already built for virtual list e
// still cover the viewport after shifting content by -dy.
func listCoversViewport(e *node, dy float32) bool {
	f := e.list
	if f == nil || len(f.rows) == 0 {
		return false
	}
	first := f.rows[0]
	last := f.rows[len(f.rows)-1]
	topEdge := e.y + e.border[0]
	botEdge := e.y + e.h - e.border[2]
	if dy > 0 && last.i < f.n-1 && last.e.y+last.e.h-dy < botEdge {
		return false
	}
	if dy < 0 && first.i > 0 && first.e.y-dy > topEdge {
		return false
	}
	return true
}

// shiftSubtree translates e and all descendants by (dx, dy) in window DIPs.
func shiftSubtree(e *node, dx, dy float32) {
	e.x += dx
	e.y += dy
	if e.memoOn {
		if r := e.c.rt.memos[e.id]; r != nil && r.placed {
			r.shiftPlacedCoords(dx, dy)
		}
	}
	if e.hasVisRect {
		e.visRect.X += dx
		e.visRect.Y += dy
	}
	for i := range e.frags {
		e.frags[i].X += dx
		e.frags[i].Y += dy
	}
	for ch := e.first; ch != nil; ch = ch.next {
		shiftSubtree(ch, dx, dy)
	}
}

// repaintFrame paints the elements of the last frame again, at the time of
// this one, for drawings that move with it (Painter.AnimationFrame) while
// nothing else changed: the view is neither built nor laid out, so what
// moves costs only its painting. Its timers stay as the last frame built
// armed them.
func (rt *engine) repaintFrame(w, h, scale float32) {
	rt.inFrame = true
	defer func() { rt.inFrame = false }()
	rt.stats.begin(rt)
	start := time.Now()
	rt.c.now = rt.now()
	rt.text.BeginFrame()
	rt.repainting, rt.repaintAt = false, time.Time{}
	root := rt.c.root
	rt.paint(root, w, h, scale)
	for try := 0; try < 2 && rt.text.Full(); try++ {
		rt.text.MakeRoom()
		rt.paint(root, w, h, scale)
	}
	rt.stats.lap(phasePaint)
	rt.insp.repainted(time.Since(start))
	rt.host.present(&rt.scene)
	rt.stats.lap(phasePresent)
	rt.text.EndFrame()
	rt.next()
	rt.stats.end(rt)
}

// endPass forgets the input the pass handled.
func (rt *engine) endPass() {
	rt.forgetInput()
	// Clicks the view gave its elements, which the next pass sees.
	for _, id := range rt.clickLater {
		if s := rt.states[id]; s != nil {
			s.clicks++
			s.clickMods = 0
		}
	}
	rt.clickLater = rt.clickLater[:0]
	if !rt.menu.chosenHold {
		rt.menu.chosen = 0
	}
	rt.delivered = rt.delivered[:0]
	rt.downs = rt.downs[:0]
	// The next pass may not ask again, as when the view cleared what asked.
	for _, e := range rt.c.reveal {
		if !slices.Contains(rt.revealIDs, e.id) {
			rt.revealIDs = append(rt.revealIDs, e.id)
		}
	}
}

// forgetInput forgets the input of the elements the pass built, which
// they handled.
func (rt *engine) forgetInput() {
	for _, s := range rt.touched {
		if s.seen != rt.frame || s.pass != rt.pass {
			continue
		}
		s.clicks, s.rightClicks, s.doubleClicks = 0, 0, 0
		s.pressPending = false
		s.dragX, s.dragY = 0, 0
		s.dropped = nil
		s.droppedValue, s.hasDropped = nil, false
		s.dataDropped = nil
	}
}

// beginTouched starts the list of states a pass touches; those touched
// before, by an earlier pass or between frames, wait for prune.
func (rt *engine) beginTouched() {
	rt.earlier = append(rt.earlier, rt.touched...)
	clear(rt.touched)
	rt.touched = rt.touched[:0]
}

// prune forgets the elements the frame did not build, but those of the
// pages Routers keep. It looks only at the states that may have gone: those
// the last frame built, those an earlier pass of this frame touched, and,
// when the pages Routers keep changed, those kept for them, rather than at
// every state of the window.
func (rt *engine) prune() {
	rt.pruneMemos()
	rt.cancelOrphanedValueDrag()
	if d := rt.drag; d != nil && d.native {
		if s := rt.states[d.src]; s == nil || s.seen != rt.frame || s.pass != rt.pass {
			rt.host.cancelDataDrag()
		}
	}
	sig := keptSignature(rt.kept)
	// Now and then all the same, for the pages of pages, which a frame may
	// move without changing the pages kept.
	rescan := sig != rt.keptSig || len(rt.dormant) > 2*rt.dormantLen+256 || rt.frame%64 == 0
	rt.keptSig = sig
	clear(rt.keptMemo)
	unpressed := false
	for _, s := range rt.live {
		unpressed = rt.pruneState(s) || unpressed
	}
	for _, s := range rt.earlier {
		unpressed = rt.pruneState(s) || unpressed
	}
	if rescan {
		old := rt.dormant
		rt.dormant = rt.dormantScratch[:0]
		for _, s := range old {
			s.dormant = false
		}
		for _, s := range old {
			unpressed = rt.pruneState(s) || unpressed
		}
		for _, s := range rt.dormantNew {
			if rt.states[s.id] == s && !s.dormant {
				s.dormant = true
				rt.dormant = append(rt.dormant, s)
			}
		}
		clear(old)
		rt.dormantScratch = old[:0]
		rt.dormantLen = len(rt.dormant)
	} else {
		for _, s := range rt.dormantNew {
			if !s.dormant {
				s.dormant = true
				rt.dormant = append(rt.dormant, s)
			}
		}
	}
	clear(rt.dormantNew)
	rt.dormantNew = rt.dormantNew[:0]
	clear(rt.earlier)
	rt.earlier = rt.earlier[:0]
	// What the frame built is what the next one looks at.
	clear(rt.live)
	rt.live, rt.touched = rt.touched, rt.live[:0]
	if unpressed {
		// The element pressed went away, as a button showing over a row
		// the pointer left: what the pointer is over now hovers, rather
		// than what it was over as the press began.
		var chain []uint64
		if rt.pointerIn {
			chain = rt.hitChain(rt.pointerX, rt.pointerY)
		}
		rt.setHover(chain)
	}
	rt.restoreFocus()
	// The focus does not stay in a page kept out of sight.
	if s := rt.states[rt.focused]; s != nil && (s.seen != rt.frame || s.pass != rt.pass) {
		rt.focused = 0
	}
}

// pruneState forgets s unless the frame built it or a Router keeps its
// page, and reports whether it was the element pressed.
func (rt *engine) pruneState(s *state) (unpressed bool) {
	if rt.states[s.id] != s || s.seen == rt.frame && s.pass == rt.pass || s.pruned == rt.frame {
		// Forgotten already, or built, or looked at.
		return false
	}
	s.pruned = rt.frame
	if rt.pressed == s {
		rt.pressed, unpressed = nil, true
	}
	if rt.keptAlive(s) {
		rt.dormantNew = append(rt.dormantNew, s)
		return unpressed
	}
	if s.textAdapter != nil {
		s.textAdapter.release()
	}
	delete(rt.states, s.id)
	if rt.scrollDrag.st == s {
		rt.scrollDrag.st = nil
	}
	// Recycle the state itself, without keeping the editor, local
	// resources or callbacks of the element that went.
	*s = state{}
	if len(rt.free) < maxFree {
		rt.free = append(rt.free, s)
	}
	return unpressed
}

// keptSignature sums the pages Routers keep, so prune can tell they
// changed without comparing the sets.
func keptSignature(kept map[uint64]bool) uint64 {
	sig := uint64(len(kept))
	for id, ok := range kept {
		if ok {
			sig += mix(id, 0x6b657074)
		}
	}
	return sig
}

// maxFree is how many pruned states the engine keeps for new elements.
const maxFree = 256

// keptAlive reports whether a state the frame did not build is in a page
// that a Router keeps: one of its history, or inside one. The answer for
// each page is kept until the next prune, so the states of one page take
// one walk up their pages.
func (rt *engine) keptAlive(s *state) bool {
	if len(rt.kept) == 0 {
		return false
	}
	if rt.kept[s.id] {
		return true
	}
	return s.page != 0 && rt.pageKept(s.page, 0)
}

func (rt *engine) pageKept(page uint64, depth int) bool {
	if kept, ok := rt.keptMemo[page]; ok {
		return kept
	}
	kept := false
	if s := rt.states[page]; s != nil && depth < 64 {
		kept = rt.kept[s.id] || s.page != 0 && rt.pageKept(s.page, depth+1)
	}
	if rt.keptMemo == nil {
		rt.keptMemo = map[uint64]bool{}
	}
	rt.keptMemo[page] = kept
	return kept
}

// overlayExitPending tells whether an element of the overlay layer has gone
// but is still leaving as an exit copy: the layer stays in the frame for it
// even when no overlay is built, as a copy needs its parent in the tree.
func (rt *engine) overlayExitPending() bool {
	if rt.preferences().ReduceMotion {
		return false
	}
	for _, r := range rt.trans {
		if r.t.Exit != nil && r.parent == overlayID {
			return true
		}
	}
	return false
}

// requestFrame asks the host for a frame built anew, unless one is being
// built. It comes in place of one Painter.After has due.
func (rt *engine) requestFrame() {
	if rt.inFrame {
		return
	}
	traceCause(rt, causeRequest)
	rt.redraw, rt.fastScroll, rt.repaintDue = false, false, time.Time{}
	rt.host.requestFrame()
}

// changed asks the host for a frame built anew after the app changed what
// the view shows, from outside the view (surface.Conn.Changed).
func (rt *engine) changed() {
	traceCause(rt, causeChanged)
	rt.redraw, rt.fastScroll, rt.repaintDue = false, false, time.Time{}
	rt.host.requestFrame()
}

// scheduleAt asks for a frame at t (After).
func (rt *engine) scheduleAt(t time.Time) {
	rt.wakeMu.Lock()
	if rt.wakeAt.IsZero() || t.Before(rt.wakeAt) {
		rt.wakeAt = t
	}
	rt.wakeMu.Unlock()
}

// armTimer starts a timer for the earliest frame After asked for. While
// nothing of the window shows (occluded), timers pause and resume once the
// surface shows again (SurfaceShown), keeping occluded windows at 0 Hz.
func (rt *engine) armTimer() {
	rt.wakeMu.Lock()
	at := rt.wakeAt
	rt.wakeAt = time.Time{}
	rt.wakeMu.Unlock()
	if at.IsZero() {
		rt.heldWake = time.Time{}
		if rt.timer != nil {
			rt.timer.Stop()
		}
		return
	}
	if rt.host.occluded() {
		rt.heldWake = at
		if rt.timer != nil {
			rt.timer.Stop()
		}
		return
	}
	rt.heldWake = time.Time{}
	d := max(at.Sub(rt.now()), time.Millisecond)
	if rt.timer != nil {
		rt.timer.Reset(d)
	} else {
		rt.timer = time.AfterFunc(d, func() { traceCause(rt, causeAfter); rt.host.invalidate() })
	}
}

// resumeHeld resumes animations and timers that paused while the window was
// occluded.
func (rt *engine) resumeHeld() {
	if rt.host.occluded() {
		return
	}
	held := rt.held
	rt.held = false
	wake := rt.heldWake
	rt.heldWake = time.Time{}
	if held {
		rt.requestFrame()
		return
	}
	if !wake.IsZero() {
		if !wake.After(rt.now()) {
			rt.requestFrame()
			return
		}
		rt.scheduleAt(wake)
		rt.armTimer()
	}
}

func (rt *engine) close() {
	rt.closed = true
	forgetFrameCauses(rt)
	clear(rt.inputObservers)
	rt.inputObservers = nil
	clear(rt.keyCaptures)
	rt.keyCaptures = nil
	rt.decorations.clearPointer()
	clear(rt.focusFields)
	rt.focusFields = nil
	for _, r := range rt.refs {
		r.closed = true
		r.requested = false
	}
	clear(rt.refs)
	rt.refs = nil
	clear(rt.parts)
	rt.parts = nil
	clear(rt.typedInputs)
	rt.typedInputs = nil
	clear(rt.notices)
	rt.notices = nil
	clear(rt.afterInputs)
	rt.afterInputs = nil
	clear(rt.inputs)
	rt.inputs = nil
	rt.arena.rt = nil
	rt.public.rt = nil
	clear(rt.actions)
	rt.actions = nil
	rt.textInputClosed = true
	if rt.drag != nil && rt.drag.native {
		rt.host.cancelDataDrag()
	}
	rt.drag, rt.incoming = nil, nil
	for _, s := range rt.states {
		if s.textAdapter != nil {
			s.textAdapter.release()
		}
	}
	if rt.timer != nil {
		rt.timer.Stop()
	}
	rt.heldWake = time.Time{}
	if rt.repaintTimer != nil {
		rt.repaintTimer.Stop()
	}
	if rt.scrollSettleTimer != nil {
		rt.scrollSettleTimer.Stop()
	}
}

// commit records the laid out frame in the elements' states: their
// boxes, the hit list in paint order, the focus order.
func (rt *engine) commit(root *node, w, h float32) {
	rt.hits = rt.hits[:0]
	rt.focusOrder, rt.focusScopes = rt.focusOrder[:0], rt.focusScopes[:0]
	rt.modal, rt.modalLayer, rt.commitScope, rt.commitPage = 0, 0, focusScope{}, 0
	if rt.groups == nil {
		rt.groups = map[uint64]groupInfo{}
	}
	clear(rt.groups)
	rt.labels = rt.labels[:0]
	// The window, which the inspector shares with the root.
	full := Rect{0, 0, w, h}
	rt.commitElement(root, full, false)
	rt.restoreFocus()
	rt.arrangeFocus()
	rt.noteGroups()
}

func (rt *engine) commitElement(e *node, clip Rect, hidden bool) {
	if hidden {
		rt.commitHidden(e)
		return
	}
	inline := e.isInline()
	if e.kind == kindText && e.first != nil && !inline {
		placeInline(e, e, 0)
	}
	saved, savedPage, savedMemo := rt.enterScope(e), rt.commitPage, rt.commitMemo
	defer func() { rt.commitScope, rt.commitPage, rt.commitMemo = saved, savedPage, savedMemo }()
	s := rt.recordState(e)
	if (e.flags&flagEditable != 0 || s.textClient != nil && s.flags&flagDisabled == 0 || e.flags&flagSelectable != 0 && s.editor != nil) && s.cursor == 0 {
		s.cursor = CursorText + 1
	}
	if s.cursor == 0 && s.flags&flagDisabled == 0 && (e.flags&flagClickable != 0 && !e.noPointerCursor || e.role == RoleButton || e.role == RoleSwitch || e.role == RoleCheckBox || e.role == RoleRadio || e.role == RoleTab || e.role == RoleMenuItem || e.role == RoleMenuButton || e.role == RolePopUpButton || e.role == RoleDisclosure || e.role == RoleLink || e.role == RoleSlider) {
		s.cursor = CursorPointer + 1
	}
	v := intersect(Rect{e.x, e.y, e.w, e.h}, clip)
	s.vx, s.vy, s.vw, s.vh = v.X, v.Y, v.W, v.H
	s.cx, s.cy = e.x+e.contentX(), e.y+e.contentY()
	s.cw, s.ch = max(e.w-e.padX(), 0), max(e.h-e.padY(), 0)
	if e.flags&(flagScrollX|flagScrollY) != 0 {
		s.contentW, s.contentH = e.contentW, e.contentH
		s.barInset = e.barInset
		s.barVisible = e.barVisible
	}
	// What is invisible keeps its box but takes neither the pointer nor
	// the focus, and has no text to find; so does what is inert, which
	// shows.
	invisible := e.flags&(flagInvisible|flagInert) != 0 || hidden
	if invisible {
		s.vw, s.vh = 0, 0
		if rt.focused == e.id {
			rt.focused = 0
		}
	}
	switch {
	case e.flags&flagPassThrough != 0 || invisible:
	case inline:
		// Inline elements take the pointer over their words.
		for _, r := range e.frags {
			rt.hits = append(rt.hits, hit{s, intersect(r, clip), e.flags})
		}
	default:
		rt.hits = append(rt.hits, hit{s, v, e.flags})
	}
	label := e.label
	if f := e.nameFrom; label == "" && f != nil {
		label = f.nameOf() // an input, named by its field
	}
	if (label != "" || e.kind == kindText) && !invisible {
		if label == "" {
			label = e.text
		}
		switch {
		case !inline:
			rt.labels = append(rt.labels, labelNode{e.id, label, v})
		case len(e.frags) > 0 && (e.label != "" || e.flags&interactive != 0):
			// Their paragraph shows the text of the others.
			rt.labels = append(rt.labels, labelNode{e.id, label, intersect(e.frags[0], clip)})
		}
	}
	if e.flags&flagFocusable != 0 && !e.IsDisabled() && !invisible {
		rt.focusOrder = append(rt.focusOrder, e.id)
		rt.focusScopes = append(rt.focusScopes, rt.commitScope)
		// Tab goes to the radio button or tab chosen; not to a toggle
		// that is on.
		if g := rt.commitScope.group; g != 0 && e.checked == 2 && (e.role == RoleRadio || e.role == RoleTab) {
			if info := rt.groups[g]; info.checked == 0 {
				info.checked = e.id
				rt.groups[g] = info
			}
		}
	}
	if e.flags&(flagClipX|flagClipY|flagScrollX|flagScrollY) != 0 {
		r, _ := e.clipRect()
		clip = intersect(clip, r)
	}
	var marks commitMarks
	if e.memoOn && !invisible {
		if rt.commitKept(e, clip) {
			return // a region kept, where it was
		}
		marks = rt.commitMarks()
		rt.commitMemo = e.id
		defer rt.noteCommit(e, clip, &marks)
	}
	// Children in flow first, absolute ones above them: the paint order.
	for ch := e.first; ch != nil; ch = ch.next {
		if ch.flags&flagAbsolute == 0 {
			rt.commitElement(ch, clip, invisible)
		}
	}
	for ch := e.first; ch != nil; ch = ch.next {
		if ch.flags&flagAbsolute != 0 {
			rt.commitElement(ch, clip, invisible)
		}
	}
}

func intersect(a, b Rect) Rect {
	x0, y0 := max(a.X, b.X), max(a.Y, b.Y)
	x1, y1 := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return Rect{x0, y0, 0, 0}
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// updateCursor shows the cursor of the element under the pointer.
func (rt *engine) updateCursor() {
	rt.updateCursorFor(rt.hover)
}

func (rt *engine) updateCursorFor(hover []uint64) {
	c := CursorDefault
	if rt.pressed != nil && rt.pressed.cursor != 0 {
		c = rt.pressed.cursor - 1
	} else {
		for _, id := range hover {
			if s := rt.states[id]; s != nil && s.cursor != 0 {
				c = s.cursor - 1
				break
			}
		}
	}
	// Disabled elements take no hover. Walk only the topmost hit's parents,
	// as hitChain does, without allocating a chain every frame/cursor update.
	if c == CursorDefault && rt.pointerIn {
		for i := len(rt.hits) - 1; i >= 0; i-- {
			h := &rt.hits[i]
			if !h.r.Contains(rt.pointerX, rt.pointerY) {
				continue
			}
			for s := h.st; s != nil; s = rt.states[s.parent] {
				if s.flags&flagDisabled != 0 && s.flags&flagClickable != 0 {
					// As the reference's CSS: a disabled switch, check box,
					// radio or tab keeps the default arrow, while buttons and
					// the other controls show not-allowed.
					switch s.role {
					case RoleSwitch, RoleCheckBox, RoleRadio, RoleTab:
					default:
						c = CursorNotAllowed
					}
					break
				}
				if s.parent == 0 {
					break
				}
			}
			break
		}
	}
	if c != rt.cursor {
		rt.cursor = c
		rt.host.setCursor(c)
	}
}

// recordState records in the element's state what the last frame laid out
// and built of it, for input until the next frame.
func (rt *engine) recordState(e *node) *state {
	s := e.st
	s.page = rt.commitPage
	s.memo = rt.commitMemo
	if e.flags&flagPage != 0 {
		rt.commitPage = e.id
	}
	s.x, s.y, s.w, s.h = e.x, e.y, e.w, e.h
	if e.parent != nil {
		s.parent = e.parent.id
	} else {
		s.parent = 0
	}
	s.flags = e.flags
	s.anchor = 0
	if e.popover != nil {
		s.anchor = e.popover.id
	}
	if e.parent != nil && e.parent.st.flags&flagDisabled != 0 {
		// Disabled with the element around it, which may have been
		// disabled after building it, as a Fieldset.
		s.flags |= flagDisabled
	}
	s.cursor, s.tip = e.cursor, e.tip
	s.role = e.role
	s.regionEscape = e.regionEscape
	s.input, s.caret, s.takesText = e.inputFn, e.caret, e.takesText
	if s.textClient != e.textClient {
		if s.textAdapter != nil {
			s.textAdapter.release()
		}
		s.textClient, s.textAdapter = e.textClient, nil
	}
	if s.textClient != nil && s.textAdapter == nil {
		s.textAdapter = &textInputAdapter{rt: rt, id: s.id}
	}
	return s
}

// commitHidden records an element inside an invisible or inert one, and
// those inside it. Their states keep up with the frame, and the dialogs and
// pages they are in, but they take neither the pointer nor the focus and
// have no text to find: the hit list, the focus order and the labels skip
// them. Inside an invisible element, their boxes were not laid out.
func (rt *engine) commitHidden(e *node) {
	saved, savedPage, savedMemo := rt.enterScope(e), rt.commitPage, rt.commitMemo
	s := rt.recordState(e)
	if e.memoOn {
		rt.commitMemo = e.id
	}
	s.vx, s.vy, s.vw, s.vh = e.x, e.y, 0, 0
	s.cx, s.cy = e.x+e.contentX(), e.y+e.contentY()
	s.cw, s.ch = max(e.w-e.padX(), 0), max(e.h-e.padY(), 0)
	if e.flags&(flagScrollX|flagScrollY) != 0 {
		s.contentW, s.contentH = e.contentW, e.contentH
		s.barInset = e.barInset
		s.barVisible = e.barVisible
	}
	if rt.focused == e.id {
		rt.focused = 0
	}
	for ch := e.first; ch != nil; ch = ch.next {
		if ch.flags&flagAbsolute == 0 {
			rt.commitHidden(ch)
		}
	}
	for ch := e.first; ch != nil; ch = ch.next {
		if ch.flags&flagAbsolute != 0 {
			rt.commitHidden(ch)
		}
	}
	rt.commitScope, rt.commitPage, rt.commitMemo = saved, savedPage, savedMemo
}
