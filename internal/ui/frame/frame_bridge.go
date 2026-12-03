package frame

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chat"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/filelink"
	"whaleisle/internal/ui/i18n"
	interui "whaleisle/internal/ui/interaction"
	"whaleisle/internal/ui/projects"
	costui "whaleisle/internal/ui/sessioncost"
	termui "whaleisle/internal/ui/terminal"
	"whaleisle/internal/ui/theme"
)

type frameBridgeKey struct{}

type frameKey2 struct {
	tag, a string
}

type frameKey3 struct {
	tag, a, b string
}

type frameCollapseTracker struct {
	initialized   bool
	session       string
	phase         conversationLayoutPhase
	hero          bool
	state         composer.ComposerCollapseState
	prevScrollTop float32
	prevScrollH   float32
	lastViewportH float32
}

// frameBridge stores per-root render scratch slots and pre-bound callback
// closures so steady frames avoid copying Model/session.ViewState onto the heap.
type frameBridge struct {
	bound bool
	c     *ui.Context

	// Current-frame render slots (written on UI thread before synchronous Children).
	m                   Model
	snap                session.ViewState
	rawInteraction      interaction.ViewState
	interactionSnapshot interaction.ViewState
	inspectToolCall     func(string)
	colors              theme.Colors
	border              ui.Color
	muted               ui.Color

	hero              bool
	phase             conversationLayoutPhase
	emptyHero         bool
	takeover          bool
	composerCollapsed bool
	pendingSubmission bool
	colW              float32
	contentAxis       float32
	chatContentW      float32
	composerOuterW    float32
	heroTrackMoving   bool
	conversationArea  ui.Element
	transcript        ui.Element
	transcriptWidth   float32
	sideGrow          float32
	paneTab           string
	enter             *conversationEnterState
	enterCard         ui.Rect
	enterViewport     ui.Rect
	residentCard      *ui.Rect
	enterScroll       *conversationEnterScroll
	collapseTracker   *frameCollapseTracker
	nextPrompt        session.NextPromptSuggestion
	railModel         chat.Model
	interactionView   interaction.ViewState

	// Navigation callback state (live across frames on this root).
	navStore          *session.Store
	navSizes          *LayoutSizes
	navProjects       projects.Model
	navHostGen        uint64
	navSelectRoot     func(string)
	navCreateFn       func()
	navCreatePluginFn func(string)
	navToggleTools    func()
	navRightPaneOpen  bool
	navRightPaneTab   *string

	// Preview deliverable wrapper state.
	previewFn       func(string) error
	previewSizes    *LayoutSizes
	previewViewport float32
	previewReserve  float32

	// Pre-bound closures (allocated once per root).
	previewDeliverable func(string) error
	shellChildren      func()

	navSidebarWrap            func()
	navPaneWrap               func()
	mainWithNavBody           func()
	paintHeader               func()
	paintChat                 func()
	paintCenter               func()
	paintTerminal             func()
	conversationChildren      func()
	chatRegionObserveLayout   func(ui.Rect)
	chatRegionChildren        func()
	transcriptChildren        func()
	transcriptRowChildren     func()
	chatPaneChildren          func()
	turnRailSeatChildren      func()
	turnRailJump              func(float64)
	goalOverlayRowChildren    func()
	goalOverlayColChildren    func()
	composerSeatChildren      func()
	composerStackOffset       func(ui.Rect) ui.Point
	composerStackChildren     func()
	settlingMemoChildren      func()
	heroMemoChildren          func()
	interactionRegionChildren func()
	ordinaryInputChildren     func()
	enterStructure            func() string

	navSelectSession              func(string)
	navCreateSession              func()
	navObserver                   func(string)
	navCreatePlugin               func()
	navBatchConfirm               func(uint64)
	navRefresh                    func()
	navDropWorkspaceBefore        func(uint64, string, string)
	navMoveWorkspaceBefore        func(string, string)
	navMoveWorkspaceSessionBefore func(string, string, string)
	navBeginRename                func(string, string)
	navArchive                    func(string)
	navUnarchive                  func(string)
	navDelete                     func(string)
	navPin                        func(string)
	navUnpin                      func(string)
	navCopySessionID              func(string)
	navFork                       func(string)

	onAcceptNextPrompt     func() string
	onWorkspaceRef         func(filelink.Reference) error
	onCancelComposerEdit   func()
	onExpandCollapsed      func()
	onCardLayout           func(ui.Rect)
	onRetrySlashCommands   func()
	composerExtraActions   func(*ui.Context)
	onSend                 func(string)
	onStopComposer         func()
	onModelChange          func(string)
	onRetryModels          func()
	onModelEffortChange    func(string)
	onModelAndEffortChange func(string, string)
	onExitPlanMode         func()
	onRetryPermissions     func()
	onPermissionChange     func(string)
	onAgentPresetChange    func(string)
	onClearDraft           func()
	onNewSession           func()
	onExecuteSlash         func(context.Context, string)
	onPickCommand          func(uint64, string, string)
	onPromptModeChange     func(session.PromptMode)
	onMessageFeedback      func(string, string, string)
	onClearMessageFeedback func(string)
	onForkTurn             func(float64)
	onCancelChatEdit       func()
	onEditMessage          func(float64, string)
	onQuoteMessage         func(string)
	onLoadEarlier          func()
	onOpenChangesReview    func(session.TurnFileScope, session.TurnFileTarget)
	onCopyDetail           func(string)
	onCreateGoal           func(string)
	onEditGoal             func(string)
	onCompleteGoal         func()
	onClearGoal            func()
	onPauseGoal            func()
	onResumeGoal           func()
	onQueueRemove          func(string)
	onQueueSteer           func(string)
	onQueueEdit            func(string, string)
	onSaveQueueEdit        func(uint64)
	onQueueMove            func(string, int)
}

func frameBridgeFor(c *ui.Context) *frameBridge {
	b := ui.Local(c.Root(), frameBridgeKey{}, func() frameBridge { return frameBridge{} })
	if !b.bound {
		b.init(b)
	}
	b.c = c
	return b
}

func (b *frameBridge) init(self *frameBridge) {
	b.bound = true
	b.previewDeliverable = func(path string) error {
		if err := self.previewFn(path); err != nil {
			return err
		}
		// Compute against a copy: opening the drawer updates responsive state,
		// but this check must not mutate the live frame's layout preferences.
		sizes := self.previewSizes
		proposed := *sizes
		if sizes.Responsive != nil {
			responsive := *sizes.Responsive
			proposed.Responsive = &responsive
		}
		if self.previewViewport >= workspaceAutoFullscreenWidth && proposed.resolveColumnsWithReserve(self.previewViewport, self.previewReserve, true).Details == 0 {
			w := sizes.Workspace
			if w != nil && w.Fullscreen == "" && w.Root != nil && w.Root.find(w.Active) != nil {
				w.Fullscreen = w.Active
			}
		}
		return nil
	}
	b.shellChildren = func() {
		mainRowPtr(self.c, &self.m, self.snap, self.colors, self.border, self.muted)
	}
	b.navPaneWrap = func() {
		navigationViewPtr(self.c, &self.m, self.snap)
	}
	b.navSidebarWrap = func() {
		ui.Column(self.c.Key("frame-sidebar-pane")).Fill().MinWidth(0).MinHeight(0).Children(self.navPaneWrap)
	}
	b.mainWithNavBody = func() {
		mainRowBodyBridge(self)
	}
	b.paintHeader = func() {
		headerHeight := workspaceSharedCaptionPtr(self.c, &self.m, self.snap, self.colors, self.hero, self.rawInteraction)
		self.m.centerHeight = max(float32(0), self.m.centerHeight-headerHeight)
	}
	b.paintChat = func() {
		paintChatBridge(self)
	}
	b.paintTerminal = func() {
		m := &self.m
		termui.View(self.c, termui.Model{
			Panel: m.Terminal, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
			ShellsNote: m.TerminalShellsNote, OnRestart: m.OnRestartTerminal, OnClose: m.OnCloseTerminal,
			OnAddToChat: m.OnAddSelectionToChat, CanAddToChat: m.CanAddSelectionToChat,
			TargetBinding: m.FileBindingID, OnOpenTarget: m.OnOpenTerminalTarget, OnOpenShortcuts: m.OnOpenSettings,
		})
	}
	b.paintCenter = func() {
		centerTerminalColumnPtr(self.c, &self.m, self.paintChat, self.paintTerminal)
	}
	b.enterStructure = func() string {
		return conversationEnterStructure(self.m, self.snap, self.phase, self.takeover)
	}
	b.chatRegionObserveLayout = func(r ui.Rect) {
		self.enterViewport = r
		if r.H > 0 && self.collapseTracker != nil && r.H != self.collapseTracker.lastViewportH {
			self.collapseTracker.lastViewportH = r.H
			self.c.Invalidate()
		}
	}
	b.conversationChildren = func() {
		paintConversationAreaChildren(self)
	}
	b.chatRegionChildren = func() {
		paintChatRegionChildren(self)
	}
	b.transcriptChildren = func() {
		paintTranscriptChildren(self)
	}
	b.transcriptRowChildren = func() {
		paintTranscriptRowChildren(self)
	}
	b.chatPaneChildren = func() {
		paintChatPaneChildren(self)
	}
	b.turnRailSeatChildren = func() {
		self.railModel = chat.Model{
			Snapshot:         self.snap,
			ThemeID:          self.m.ThemeID,
			SystemDark:       self.m.SystemDark,
			List:             self.m.ChatList,
			Preferences:      self.m.ChatPreferences,
			ThinkingExpanded: self.m.ThinkingExpanded,
			OnLoadEarlier:    self.onLoadEarlier,
		}
		chat.TurnRailView(self.c, self.railModel, self.transcriptWidth, self.turnRailJump)
	}
	b.turnRailJump = func(seq float64) {
		chat.ScrollToMessageSeq(self.railModel, seq, ui.Start)
		if self.m.Store != nil {
			for _, turn := range self.snap.HistoryNavigation.Turns {
				if turn.Seq == seq && !turn.Loaded {
					self.m.Store.JumpToHistoryTurn(context.Background(), self.snap.SelectedID, self.snap.HistoryNavigation.Request, seq)
					break
				}
			}
		}
	}
	b.goalOverlayRowChildren = func() {
		ui.Box(self.c).Grow(1).MinWidth(0)
		ui.Column(self.c).Width(self.chatContentW).MaxWidthPercent(100).MinWidth(0).Children(self.goalOverlayColChildren)
		ui.Box(self.c).Grow(1).MinWidth(0)
	}
	b.goalOverlayColChildren = func() {
		m := &self.m
		chat.PlanBoardView(self.c, chat.PlanBoardModel{
			Board:             self.snap.PlanBoard,
			HideGoal:          true,
			LoadQueueImage:    m.Store.QueueImageLoader(self.snap.SelectedID, self.snap.PlanBoard.QueueActions.Scope),
			ThemeID:           m.ThemeID,
			SystemDark:        m.SystemDark,
			HideQueue:         true,
			Open:              m.PlanBoardOpen,
			GoalDraft:         m.GoalDraft,
			OnCreateGoal:      self.onCreateGoal,
			OnEditGoal:        self.onEditGoal,
			OnCompleteGoal:    self.onCompleteGoal,
			OnClearGoal:       self.onClearGoal,
			OnPauseGoal:       self.onPauseGoal,
			OnResumeGoal:      self.onResumeGoal,
			OnQueueRemove:     self.onQueueRemove,
			OnQueueSteer:      self.onQueueSteer,
			QueueEditor:       self.snap.QueueEditor,
			OnQueueEdit:       self.onQueueEdit,
			OnChangeQueueEdit: m.Store.ChangeQueueEdit,
			OnCancelQueueEdit: m.Store.CancelQueueEdit,
			OnSaveQueueEdit:   self.onSaveQueueEdit,
			OnQueueMove:       self.onQueueMove,
			QueueMoveFailed:   strings.HasPrefix(self.snap.LastAction, "queue: "),
		})
	}
	b.composerSeatChildren = func() {
		ui.Box(self.c).Grow(1).MinWidth(0)
		ui.Column(self.c).Key("conversation-composer-stack").Width(self.composerOuterW).MaxWidthPercent(100).MinWidth(0).
			OffsetAfterLayout(self.composerStackOffset).Children(self.composerStackChildren)
		ui.Box(self.c).Grow(1).MinWidth(0)
	}
	b.composerStackOffset = func(r ui.Rect) ui.Point {
		return ui.Point{Y: self.enter.measure(self.c.Now(), self.enterCard, r, self.enterViewport)}
	}
	b.composerStackChildren = func() {
		paintComposerStackChildren(self)
	}
	b.settlingMemoChildren = func() {
		conversationSettlingSkeleton(self.c, self.colors)
	}
	b.heroMemoChildren = func() {
		conversationHeroHeadline(self.c, self.m, self.colors)
	}
	b.interactionRegionChildren = func() {
		interui.View(self.c, interui.Model{
			Snapshot:           self.interactionView,
			ScopeAgentID:       self.snap.SelectedID,
			ThemeID:            self.m.ThemeID,
			SystemDark:         self.m.SystemDark,
			Store:              self.m.Interactions,
			OnAutoAllowChanged: self.m.OnAutoAllowChanged,
			OnOpenPlanResource: self.m.OnOpenPlanResource,
		}, *self.residentCard)
	}
	b.ordinaryInputChildren = func() {
		paintOrdinaryInputChildren(self)
	}

	b.navSelectSession = func(id string) {
		for _, item := range self.navStore.Published().Value.Items {
			if item.SessionID == id && routeRegisteredSessionOpenPtr(&Model{Store: self.navStore, Projects: self.navProjects}, item) {
				return
			}
		}
		if self.navSizes != nil && self.navSizes.Workspace != nil {
			self.navSizes.Workspace.closeMainChild()
		}
		self.navStore.MarkMainConversationViewed(id)
		self.navSelectRoot(id)
	}
	b.navCreateSession = func() {
		if self.navCreateFn != nil {
			self.navCreateFn()
			return
		}
		self.navStore.CreateSession(context.Background())
	}
	b.navObserver = func(id string) {
		openProjectObserver(Model{
			Store:         self.navStore,
			Sizes:         self.navSizes,
			Projects:      self.navProjects,
			RightPaneOpen: self.navRightPaneOpen,
			RightPaneTab:  self.navRightPaneTab,
			OnToggleTools: self.navToggleTools,
		}, id)
	}
	b.navCreatePlugin = func() {
		if self.navCreatePluginFn != nil {
			self.navCreatePluginFn("leftbar")
		}
	}
	b.navBatchConfirm = func(token uint64) { self.navStore.ConfirmSessionBatch(context.Background(), token) }
	b.navRefresh = func() { self.navStore.RefreshList(context.Background()) }
	b.navDropWorkspaceBefore = func(generation uint64, id, before string) {
		self.navStore.InsertWorkspaceBeforeForHost(context.Background(), generation, id, before)
	}
	b.navMoveWorkspaceBefore = func(id, before string) {
		self.navStore.InsertWorkspaceBefore(context.Background(), id, before)
	}
	b.navMoveWorkspaceSessionBefore = func(workspaceID, id, before string) {
		self.navStore.InsertSessionBeforeForHost(self.navHostGen, workspaceID, id, before)
	}
	b.navBeginRename = func(id, title string) {
		beginConversationRenamePtr(&Model{Store: self.navStore, Projects: self.navProjects}, id, title)
	}
	b.navArchive = func(sessionID string) {
		archiveConversationPtr(&Model{Store: self.navStore, Projects: self.navProjects}, sessionID, false)
	}
	b.navUnarchive = func(sessionID string) {
		archiveConversationPtr(&Model{Store: self.navStore, Projects: self.navProjects}, sessionID, true)
	}
	b.navDelete = func(sessionID string) {
		// Electron session delete: confirm before session/delete.
		title := sessionID
		for _, item := range self.navStore.Published().Value.Items {
			if item.SessionID == sessionID && item.Title != "" {
				title = item.Title
				break
			}
		}
		choice, err := mygo.Dialog.Message(mygo.MessageOptions{
			Type:          mygo.MessageWarning,
			Title:         i18n.T(i18n.KeySidebarDelete),
			Message:       fmt.Sprintf(i18n.T(i18n.KeySidebarDeleteConfirm), title),
			Buttons:       []string{i18n.T(i18n.KeySidebarDelete), i18n.T(i18n.KeySidebarRenameCancel)},
			DefaultButton: 1,
			CancelButton:  1,
		})
		if err != nil || choice.Button != 0 {
			return
		}
		self.navStore.DeleteSession(context.Background(), sessionID)
	}
	b.navPin = func(sessionID string) { self.navStore.PinSession(context.Background(), sessionID) }
	b.navUnpin = func(sessionID string) { self.navStore.UnpinSession(context.Background(), sessionID) }
	b.navCopySessionID = func(sessionID string) {
		if strings.TrimSpace(sessionID) != "" {
			mygo.Clipboard.WriteText(sessionID)
			self.navStore.SetLastAction(i18n.T(i18n.KeySidebarCopyID) + ": " + sessionID)
		}
	}
	b.navFork = func(sessionID string) {
		if item, ok := conversationActionItemPtr(&Model{Store: self.navStore}, sessionID); ok && !routeProjectConversationActionPtr(&Model{Store: self.navStore, Projects: self.navProjects}, item, "fork") {
			self.navStore.ForkSession(context.Background(), sessionID)
		}
	}

	b.onAcceptNextPrompt = func() string { return self.m.Store.AcceptNextPrompt(self.nextPrompt) }
	b.onWorkspaceRef = func(ref filelink.Reference) error { return insertWorkspaceReference(self.m, ref) }
	b.onCancelComposerEdit = func() {
		if self.m.ComposerState != nil {
			self.m.ComposerState.EndEdit()
		}
	}
	b.onExpandCollapsed = func() {
		if self.collapseTracker != nil && self.enterScroll != nil {
			self.collapseTracker.state = composer.PinComposerExpanded(self.enterScroll.scroll.Y)
		}
	}
	b.onCardLayout = func(r ui.Rect) {
		self.enterCard = r
		if r.W > 0 && r.H > 0 && self.residentCard != nil {
			changed := self.residentCard.W != r.W || self.residentCard.H != r.H
			*self.residentCard = r
			if changed && self.c != nil {
				self.c.Invalidate()
			}
		}
	}
	b.onRetrySlashCommands = func() { self.m.Store.RefreshSlashCommands(context.Background()) }
	b.composerExtraActions = func(c *ui.Context) { projects.ProjectStopButton(c, self.m.Projects, self.snap.SelectedID) }
	b.onSend = func(text string) {
		editSeq := float64(0)
		if self.m.EditMessageSeq != nil {
			editSeq = *self.m.EditMessageSeq
			*self.m.EditMessageSeq = 0
		}
		if editSeq > 0 {
			self.m.Store.SendPromptEdit(context.Background(), text, editSeq)
		} else {
			self.m.Store.SendPrompt(context.Background(), text)
		}
	}
	b.onStopComposer = func() { cancelCapturedResponseStore(self.m.Store, self.snap) }
	b.onModelChange = func(label string) {
		if choice, ok := self.snap.ModelChoices[label]; ok {
			self.m.Store.SelectModelSelectionForSessionID(context.Background(), self.snap.SelectedID, choice)
		}
	}
	b.onRetryModels = func() {
		self.m.Store.RefreshModelCatalog(context.Background())
		self.m.Store.RefreshProjections(context.Background())
	}
	b.onModelEffortChange = func(label string) {
		if choice, ok := self.snap.ModelEffortChoices[label]; ok {
			self.m.Store.SelectModelEffortSelectionForSessionID(context.Background(), self.snap.SelectedID, choice)
		}
	}
	b.onModelAndEffortChange = func(modelLabel, effortLabel string) {
		if byEffort, ok := self.snap.ModelCatalogEffortChoices[modelLabel]; ok {
			if choice, ok := byEffort[effortLabel]; ok {
				self.m.Store.SelectModelSelectionForSessionID(context.Background(), self.snap.SelectedID, choice)
			}
		}
	}
	b.onExitPlanMode = func() { self.m.Store.ExitPlanMode(context.Background(), self.snap.SelectedID) }
	b.onRetryPermissions = func() {
		self.m.Store.RefreshPermissionCatalog(context.Background())
		self.m.Store.RefreshProjections(context.Background())
	}
	b.onPermissionChange = func(label string) {
		self.m.Store.SelectPermissionValueForSession(context.Background(), self.snap.SelectedID, label)
	}
	b.onAgentPresetChange = func(label string) {
		self.m.Store.SelectAgentPresetIDForSession(context.Background(), self.snap.SelectedID, label)
	}
	b.onClearDraft = func() {
		if self.m.Draft != nil {
			*self.m.Draft = ""
		}
		if self.m.EditMessageSeq != nil {
			*self.m.EditMessageSeq = 0
		}
	}
	b.onNewSession = func() {
		if self.m.OnCreateSession != nil {
			self.m.OnCreateSession()
		} else {
			self.m.Store.CreateSession(context.Background())
		}
	}
	b.onExecuteSlash = func(ctx context.Context, line string) {
		_ = self.m.Store.ExecuteCommandLine(ctx, line)
	}
	b.onPickCommand = func(generation uint64, sessionID, line string) {
		current := self.m.Store.Published().Value
		if generation != current.ComposerHostGeneration || sessionID != current.SelectedID {
			return
		}
		if strings.TrimSpace(line) == "/export" && self.m.OnDownloadSessionLog != nil {
			for _, descriptor := range current.SlashCommands {
				if descriptor.Name == "export" && descriptor.Input == nil && descriptor.DefinitionId != nil && *descriptor.DefinitionId == "@deepseek-ai/dsh-session-log-export" {
					self.m.OnDownloadSessionLog(sessionID)
					return
				}
			}
		}
		self.m.Store.PickComposerCommand(generation, sessionID, line)
	}
	b.onPromptModeChange = func(mode session.PromptMode) {
		self.m.Store.SetPromptMode(mode)
	}
	b.onMessageFeedback = func(messageID, rating, note string) {
		self.m.Store.RateMessage(context.Background(), messageID, rating, note)
	}
	b.onClearMessageFeedback = func(messageID string) {
		self.m.Store.ClearMessageFeedback(context.Background(), messageID)
	}
	b.onForkTurn = func(seq float64) {
		self.m.Store.ForkTurn(context.Background(), self.snap.SelectedID, seq)
	}
	b.onCancelChatEdit = func() {
		if self.m.ComposerState != nil {
			snapLastEditSeq := self.m.ComposerState.EditSeq
			self.m.ComposerState.EndEdit()
			if !self.m.ComposerState.Sending {
				self.m.ComposerState.EditFocus = false
				self.m.ComposerState.EditReturnSeq = snapLastEditSeq
			}
		}
	}
	b.onEditMessage = func(seq float64, body string) {
		if self.m.ComposerState != nil && session.CanEditMessage(self.snap, seq) {
			self.m.ComposerState.BeginEdit(self.snap.SelectedID, seq, body)
		}
	}
	b.onQuoteMessage = func(body string) {
		chat.QuoteIntoDraft(self.m.Draft, body)
	}
	b.onLoadEarlier = func() {
		self.m.Store.LoadEarlierHistory(context.Background())
	}
	b.onOpenChangesReview = func(scope session.TurnFileScope, target session.TurnFileTarget) {
		OpenChangesReview(self.m, scope, target)
	}
	b.onCopyDetail = func(text string) {
		if strings.TrimSpace(text) != "" {
			mygo.Clipboard.WriteText(text)
		}
	}
	b.onCreateGoal = func(objective string) {
		self.m.Store.CreateGoal(context.Background(), objective)
	}
	b.onEditGoal = func(objective string) {
		self.m.Store.EditGoal(context.Background(), objective)
	}
	b.onCompleteGoal = func() {
		self.m.Store.CompleteGoal(context.Background())
	}
	b.onClearGoal = func() {
		self.m.Store.ClearGoal(context.Background())
	}
	b.onPauseGoal = func() {
		self.m.Store.PauseGoal(context.Background())
	}
	b.onResumeGoal = func() {
		self.m.Store.ResumeGoal(context.Background())
	}
	b.onQueueRemove = func(itemID string) {
		self.m.Store.UpdateQueue(context.Background(), self.snap.SelectedID, itemID, session.QueueActionRemove)
	}
	b.onQueueSteer = func(itemID string) {
		self.m.Store.UpdateQueue(context.Background(), self.snap.SelectedID, itemID, session.QueueActionSteer)
	}
	b.onQueueEdit = func(itemID, _ string) {
		self.m.Store.BeginQueueEditForSession(context.Background(), self.snap.SelectedID, itemID)
	}
	b.onSaveQueueEdit = func(token uint64) {
		self.m.Store.SaveQueueEdit(context.Background(), token)
	}
	b.onQueueMove = func(itemID string, toIndex int) {
		self.m.Store.MoveQueue(context.Background(), self.snap.SelectedID, itemID, toIndex)
	}
}

func mainRowBodyBridge(b *frameBridge) {
	b.rawInteraction = interaction.ViewState{}
	if b.m.Interactions != nil {
		b.rawInteraction = b.m.Interactions.SnapshotForAgent(b.snap.SelectedID)
	}
	b.hero = conversationPhase(b.snap, viewHasSessionInteractions(b.rawInteraction)) == conversationHero
	workspaceColumnsPtr(b.c, &b.m, b.paintCenter, b.paintHeader)
}

func paintChatBridge(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	rawInteraction := b.rawInteraction
	phase := conversationPhase(*snap, viewHasSessionInteractions(rawInteraction))
	b.phase = phase
	b.emptyHero = phase == conversationHero
	b.interactionSnapshot, b.takeover = composerInteraction(rawInteraction)
	// Electron chat chrome sits ~20 DIP lower than the rail brand (caption
	// overlay). Add top inset on the chat column only — not the rail.
	conversationArea := ui.Column(c.Key(frameKey2{tag: "conversation-files", a: snap.SelectedID})).Grow(1).MinWidth(0).MinHeight(0)
	b.conversationArea = conversationArea
	if skinLayout := theme.ResolvedSkinLayout(m.ThemeID, m.SystemDark); skinLayout.Active() {
		if !chrome.BackdropActive() || skinLayout.Skin == theme.SkinCodex {
			conversationArea.Background(theme.Color(skinLayout.ChatBackground))
		}
		conversationArea.Radius(0).Padding(0)
	}
	b.enter = conversationEnterLazy(c, conversationArea, conversationEnterOwner(*snap), b.emptyHero, snap.PromptAttempted, b.enterStructure)
	if b.takeover || phase == conversationSettling {
		b.enter.cancel()
	}
	b.enterCard = ui.Rect{}
	b.enterViewport = ui.Rect{}
	b.residentCard = ui.Local(conversationArea, frameKey3{tag: "interaction-resident-card", a: snap.PlanHistoryBinding, b: snap.SelectedID}, func() ui.Rect { return ui.Rect{} })
	b.enterScroll = ui.Local(conversationArea, "conversation-enter-scroll", func() conversationEnterScroll { return conversationEnterScroll{} })
	b.enterScroll.signal(b.enter, c.Now())
	collapseTracker := ui.Local(conversationArea, frameKey2{tag: "composer-collapse", a: snap.SelectedID}, func() frameCollapseTracker { return frameCollapseTracker{} })
	b.collapseTracker = collapseTracker
	b.pendingSubmission = (m.ComposerState != nil && m.ComposerState.Sending) || len(snap.PlanBoard.Pending) > 0
	viewportH := collapseTracker.lastViewportH
	scrollH := b.enterScroll.scroll.MaxY + viewportH
	followingTail := m.ChatList == nil || m.ChatList.AtEnd()
	editing := m.ComposerState != nil && m.ComposerState.EditSeq > 0
	collapseGuards := composer.ComposerCollapseGuards{
		ActivePhase:              phase == conversationActive && !b.emptyHero && !b.takeover,
		HasPendingInteraction:    viewHasPendingStop(rawInteraction),
		HasMultilineOrAttachment: strings.Contains(derefString(m.Draft), "\n") || (m.ComposerState != nil && len(m.ComposerState.Attachments) > 0),
		HasEditSession:           editing,
	}
	if !collapseTracker.initialized || collapseTracker.session != snap.SelectedID || collapseTracker.phase != phase || collapseTracker.hero != b.emptyHero {
		collapseTracker.initialized = true
		collapseTracker.session = snap.SelectedID
		collapseTracker.phase = phase
		collapseTracker.hero = b.emptyHero
		collapseTracker.state = composer.ComposerCollapseState{}
		collapseTracker.prevScrollTop = b.enterScroll.scroll.Y
		collapseTracker.prevScrollH = scrollH
	} else if viewportH > 0 && (b.enterScroll.scroll.Y != collapseTracker.prevScrollTop || scrollH != collapseTracker.prevScrollH) {
		collapseTracker.state = composer.ReduceComposerScroll(collapseTracker.state, composer.ComposerScrollSample{
			ScrollTop:        b.enterScroll.scroll.Y,
			ScrollHeight:     scrollH,
			ClientHeight:     viewportH,
			PrevScrollTop:    collapseTracker.prevScrollTop,
			PrevScrollHeight: collapseTracker.prevScrollH,
			FollowingTail:    followingTail,
		}, collapseGuards)
		collapseTracker.prevScrollTop = b.enterScroll.scroll.Y
		collapseTracker.prevScrollH = scrollH
	} else if !composer.CanCollapseComposer(collapseGuards) && collapseTracker.state.Mode == composer.ComposerCollapseCollapsed {
		collapseTracker.state = composer.ComposerCollapseState{}
	}
	b.composerCollapsed = composer.IsComposerCollapsed(collapseTracker.state, collapseGuards)
	conversationArea.Children(b.conversationChildren)
}

func paintConversationAreaChildren(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	if mainSubagentConversationBodyPtr(c, m) {
		b.enter.cancel()
		return
	}
	if conversationTabsShownPtr(m, *snap, b.rawInteraction) {
		conversationViewTabs(c, *m, b.colors, false)
	}
	conversationFileDropPtr(c, m, b.conversationArea, snap.SelectedID)
	m.Store.MarkMainConversationViewed(snap.SelectedID)

	colW := float32(0)
	if m.Sizes != nil {
		colW = m.Sizes.Center
	}
	if m.Sizes != nil && m.Sizes.drawerMode() {
		if width, _ := viewportDIP(c); width > 0 {
			colW = maxf(0, width-m.RightOverlayReserve)
		}
	}
	axisColumn := colW
	if m.Sizes != nil && m.Sizes.Right <= 0 && !m.Sizes.drawerMode() {
		if width, _ := viewportDIP(c); width > 0 {
			axisColumn = maxf(colW, width-m.Sizes.Sidebar-m.RightOverlayReserve)
		}
	}
	contentAxis := conversationContentWidth(axisColumn)
	if m.Sizes != nil {
		if b.emptyHero || m.Sizes.transcriptGesture.binding != m.FileBindingID {
			m.Sizes.transcriptGesture.side = ""
		}
		contentAxis = m.Sizes.conversationWidth(axisColumn)
	}
	if skinLayout := theme.ResolvedSkinLayout(m.ThemeID, m.SystemDark); skinLayout.Active() {
		contentAxis = skinLayout.ContentWidth
	} else if m.ConversationPreferences.ComposerResize && m.ComposerResize != nil && m.ComposerResize.Width >= 680 && (m.Sizes == nil || m.Sizes.TranscriptWidth <= 0) {
		contentAxis = m.ComposerResize.Width - 32
	}
	contentViewportW := maxf(0, colW-conversationScrollGutter)
	chatContentW := min(contentAxis, maxf(0, contentViewportW-64))
	composerOuterW := min(conversationComposerStackWidth(contentAxis), contentViewportW)
	if m.ConversationPreferences.ComposerResize && m.ComposerResize != nil && m.ComposerResize.Width > 0 {
		composerOuterW = min(m.ComposerResize.Width+32, contentViewportW)
	}
	b.colW = colW
	b.contentAxis = contentAxis
	b.chatContentW = chatContentW
	b.composerOuterW = composerOuterW

	if m.HostStatus != nil {
		m.HostStatus(c)
	}
	chat.StatusView(c, chat.Model{
		Snapshot: *snap, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
		ConnectionBanner: m.ConnectionBanner, OnReconnect: m.OnReconnect,
	})
	conversationHistoryStatus(c, *m, *snap, b.muted)
	chatRegion := ui.Column(c).Key("conversation-body").Label("Conversation body").Grow(1).MinHeight(0)
	heroTrack := ui.Local(chatRegion, "hero-track-state", func() heroTrackState { return heroTrackState{} })
	bottomOpen := m.Sizes != nil && m.Sizes.Bottom > 40
	now := c.Now()
	if !heroTrack.initialized {
		heroTrack.initialized = true
		heroTrack.lastColW = colW
		heroTrack.lastOuterW = composerOuterW
		heroTrack.lastBottom = bottomOpen
	} else if math.Abs(float64(heroTrack.lastColW-colW)) > 0.5 ||
		math.Abs(float64(heroTrack.lastOuterW-composerOuterW)) > 0.5 ||
		heroTrack.lastBottom != bottomOpen {
		heroTrack.lastColW = colW
		heroTrack.lastOuterW = composerOuterW
		heroTrack.lastBottom = bottomOpen
		if !c.Preferences().ReduceMotion {
			heroTrack.animUntil = now.Add(shellTrackTransition.Duration + 60*time.Millisecond)
		}
	}
	b.heroTrackMoving = !c.Preferences().ReduceMotion &&
		(now.Before(heroTrack.animUntil) || (colW > 0 && chatRegion.Bounds().W > 0 && math.Abs(float64(chatRegion.Bounds().W-colW)) > 1))
	chatRegion.ObserveLayout(b.chatRegionObserveLayout)
	bindChatStopRegion(chatRegion, m, *snap)
	chatRegion.Children(b.chatRegionChildren)
}

func paintChatRegionChildren(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	paneTab := "chat"
	if m.ChatPaneTab != nil && strings.TrimSpace(*m.ChatPaneTab) != "" {
		paneTab = strings.TrimSpace(*m.ChatPaneTab)
	}
	if m.DisableDeveloperTools && paneTab == "trajectory" {
		paneTab = "chat"
	}
	b.paneTab = paneTab
	if paneTab != "trajectory" && (b.phase == conversationHero || b.phase == conversationSettling || (snap.HistoryError != nil && len(snap.Messages) == 0)) {
		if b.phase == conversationHero || b.phase == conversationSettling {
			ui.Box(c).Key("conversation-hero-caption-bias").Height(workspaceCaptionHeight).Shrink(0)
		}
		ui.Box(c).Key("conversation-phase-space").Grow(1).MinHeight(0)
	} else {
		transcript := ui.Box(c).Grow(1).MinHeight(0).Clip()
		b.transcript = transcript
		m.Sizes.Workspace.setConversationBounds(transcript.Bounds())
		transcript.Children(b.transcriptChildren)
	}
	seat := ui.Row(c).Key("conversation-composer-seat").FillWidth().Shrink(0).Padding(0, conversationScrollGutter, 0, 0)
	seat.Children(b.composerSeatChildren)
	if b.emptyHero || b.phase == conversationSettling {
		ui.Box(c).Key("conversation-hero-bottom-space").Grow(1).MinHeight(0)
	}
}

func paintTranscriptChildren(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	transcriptWidth, sideGrow := b.chatContentW, float32(1)
	if b.paneTab == "trajectory" {
		transcriptWidth, sideGrow = b.colW, 0
	} else {
		transcriptWidth, sideGrow = maxf(0, b.colW-conversationScrollMargin), 0
	}
	b.transcriptWidth = transcriptWidth
	b.sideGrow = sideGrow
	ui.Row(c).Fill().Children(b.transcriptRowChildren)
	if b.paneTab != "trajectory" && len(snap.Messages) > 0 && m.ChatList != nil {
		ui.Box(c).Key("turn-rail-seat").Attach(ui.AnchorRight, ui.AnchorRight).Right(6).Children(b.turnRailSeatChildren)
	}
	if b.paneTab != "trajectory" && len(snap.Messages) > 0 && m.ChatList != nil && !m.ChatList.AtEnd() {
		chat.JumpToLatestButton(c, m.ChatList)
	}
	paintConversationWidthControlsPtr(c, m, b.transcript, b.contentAxis, b.paneTab != "trajectory", &b.enterScroll.scroll)
}

func paintTranscriptRowChildren(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	ui.Box(c).Grow(b.sideGrow).MinWidth(0)
	chatPane := ui.Column(c.Key("frame-chat-pane")).Width(b.transcriptWidth).FillHeight().MinWidth(0)
	if swapAlpha := b.enter.swapOpacity(c.Now(), c.Preferences().ReduceMotion); swapAlpha < 1 {
		chatPane = chatPane.Opacity(swapAlpha)
	}
	chatPane.Children(b.chatPaneChildren)
	ui.Box(c).Grow(b.sideGrow).MinWidth(0)
	if b.paneTab != "trajectory" && m.PlanBoardOpen == nil && m.TodoPanelCollapsed == nil && !m.UseComposerTextInput && (snap.PlanBoard.PlanMode || snap.PlanBoard.Goal != nil || len(snap.PlanBoard.Todos) > 0) {
		ui.Row(c).FillWidth().Padding(0, conversationScrollGutter, 0, 0).Children(b.goalOverlayRowChildren)
	}
}

func paintChatPaneChildren(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	if b.paneTab == "trajectory" {
		if m.Store != nil && !m.Store.TrajectoryEnabled() &&
			snap.TrajectoryMessages == nil && snap.TrajectoryRequests == nil && snap.TrajectoryRequestHeaders == nil {
			tv := m.Store.TrajectoryPublished()
			snap.TrajectoryMessages = tv.Messages
			snap.TrajectoryRequests = tv.Requests
			snap.TrajectoryRequestHeaders = tv.RequestHeaders
		}
		if snap.HistoryNavigation.Busy || snap.HistoryNavigation.Ready {
			m.Store.CancelHistoryTurnJump(snap.SelectedID, snap.HistoryNavigation.Request)
		}
		if m.ChatList != nil {
			m.ChatList.Key = nil
		}
		chat.TrajectoryView(c, chat.TrajectoryModel{
			PaneWidth:      b.transcriptWidth,
			Snapshot:       *snap,
			ThemeID:        m.ThemeID,
			SystemDark:     m.SystemDark,
			List:           m.ChatList,
			SearchQuery:    m.TrajSearch,
			SelectedID:     m.TrajSelectedID,
			ActualDuration: m.TrajActualDuration,
			OnOpenImage:    m.OnOpenImageLightbox,
			TurnsCollapsed: m.TrajTurnsCollapsed,
			CallsCollapsed: m.TrajCallsCollapsed,
			DetailTab:      m.TrajDetailTab,
			OnLoadEarlier:  b.onLoadEarlier,
			OnCopyDetail:   b.onCopyDetail,
		})
		return
	}
	var navigation *chat.InspectorNavigation
	inspectorActive := hasVisibleInspectorPane(*m)
	if inspectorActive {
		navigation = sessionInspectorChatNavigation(*m)
	}
	var editingSeq float64
	var editReturnSeq *float64
	if m.ComposerState != nil {
		editingSeq = m.ComposerState.EditSeq
		editReturnSeq = &m.ComposerState.EditReturnSeq
	}
	chat.View(c, chat.Model{
		OnPreviewDeliverablePresentation: m.OnPreviewDeliverablePresentation,
		OnInspectToolCall:                inspectActionFor(b.inspectToolCall, m.toolCallInspector()),
		TurnContributions:                m.ConversationTurnContributions,
		Inspector:                        navigation,
		GroupRoom:                        m.GroupRoom, GroupMembers: m.GroupMembers, OnReplyGroupThread: m.OnReplyGroupThread,
		DisableDeveloperTools: m.DisableDeveloperTools,
		Preferences:           m.ChatPreferences,
		ScheduleStore:         m.ScheduleStore, OnOpenScheduleTask: m.OnOpenScheduleTask,
		Snapshot:                     *snap,
		ContentWidth:                 b.contentAxis,
		ThemeID:                      m.ThemeID,
		SystemDark:                   m.SystemDark,
		List:                         m.ChatList,
		Scroll:                       &b.enterScroll.scroll,
		ThinkingExpanded:             m.ThinkingExpanded,
		SuppressStatus:               true,
		FullColumnViewport:           true,
		ConnectionBanner:             m.ConnectionBanner,
		OnReconnect:                  m.OnReconnect,
		FeedbackStore:                m.Store,
		HistoryStore:                 m.Store,
		OnMessageFeedback:            b.onMessageFeedback,
		OnClearMessageFeedback:       b.onClearMessageFeedback,
		FeedbackCommentMsgID:         m.FeedbackCommentMsgID,
		FeedbackCommentDraft:         m.FeedbackCommentDraft,
		OnForkTurn:                   b.onForkTurn,
		EditingSeq:                   editingSeq,
		EditReturnSeq:                editReturnSeq,
		OnCancelEdit:                 b.onCancelChatEdit,
		OnEditMessage:                b.onEditMessage,
		OnQuoteMessage:               b.onQuoteMessage,
		OnLoadEarlier:                b.onLoadEarlier,
		ImageLightboxPath:            m.ImageLightboxPath,
		OnOpenImageLightbox:          m.OnOpenImageLightbox,
		OnCloseImageLightbox:         m.OnCloseImageLightbox,
		OnOpenCitationURL:            m.OnOpenCitationURL,
		OnOpenChangesReview:          b.onOpenChangesReview,
		OnOpenPlanResource:           m.OnOpenPlanResource,
		OnOpenDeliverable:            m.OnOpenDeliverable,
		OnPreviewDeliverable:         m.OnPreviewDeliverable,
		OnOpenHistoryReference:       m.OnOpenHistoryReference,
		VisualReply:                  m.VisualReply,
		VisualReplyBitmap:            m.VisualReplyBitmap,
		OnPreviewVisualReply:         m.OnPreviewVisualReply,
		OnInteractVisualReply:        m.OnInteractVisualReply,
		OnInlineVisualReply:          m.OnInlineVisualReply,
		OpenUIParent:                 m.OpenUIParent,
		OpenUIWindow:                 m.OpenUIWindow,
		OpenUIMediaOcclusions:        openUIMediaOcclusions(*m),
		OnStopInteractiveVisualReply: m.OnStopInteractiveVisualReply,
		OnReadVisualReply:            m.OnReadVisualReply,
		OnSaveVisualReply:            m.OnSaveVisualReply,
		OnCloseVisualReply:           m.OnCloseVisualReply,
	})
	if inspectorActive {
		syncInspectorChatProjection(*m, navigation)
	}
}

func paintComposerStackChildren(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	if b.phase == conversationSettling {
		settlingCol := ui.Column(c.Key("frame-settling-memo")).FillWidth()
		if !b.heroTrackMoving {
			settlingCol.Memo(settlingSkeletonMemoVersion(*m, b.composerOuterW))
		}
		settlingCol.Children(b.settlingMemoChildren)
		return
	}
	if b.emptyHero {
		heroCol := ui.Column(c.Key("frame-hero-headline-memo")).FillWidth()
		if !b.heroTrackMoving {
			heroCol.Memo(heroHeadlineMemoVersion(*m, b.composerOuterW))
		}
		heroCol.Children(b.heroMemoChildren)
	}
	chat.GoalDockView(c, chat.PlanBoardModel{
		Board: snap.PlanBoard, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
		OnEditGoal:     b.onEditGoal,
		OnCompleteGoal: b.onCompleteGoal,
		OnClearGoal:    b.onClearGoal,
		OnPauseGoal:    b.onPauseGoal,
		OnResumeGoal:   b.onResumeGoal,
	}, m.Store)
	if m.Interactions != nil {
		b.interactionView = b.interactionSnapshot
		b.interactionView.QuestionHistory = nil
		b.interactionView.AutoAllow = false
		b.interactionView.Banner = ""
		region := ui.Box(c.Key("conversation-interaction")).FillWidth().MinWidth(0)
		region.Children(b.interactionRegionChildren)
	}
	ordinary := ui.Box(c).Key("conversation-composer-input").FillWidth()
	if b.takeover {
		ordinary.Absolute().Top(0).Left(0).Right(0).Invisible()
	}
	ordinary.Children(b.ordinaryInputChildren)
}

func paintOrdinaryInputChildren(b *frameBridge) {
	c := b.c
	m := &b.m
	snap := &b.snap
	if projects.ConversationComposer(c, m.Projects, snap.SelectedID, selectedConversationParent(*snap)) {
		return
	}
	if !b.emptyHero {
		chat.QueueDockView(c, chat.PlanBoardModel{
			Board:             snap.PlanBoard,
			PendingSubmission: b.pendingSubmission,
			LoadQueueImage:    m.Store.QueueImageLoader(snap.SelectedID, snap.PlanBoard.QueueActions.Scope),
			ThemeID:           m.ThemeID,
			SystemDark:        m.SystemDark,
			QueueEditor:       snap.QueueEditor,
			OnQueueRemove:     b.onQueueRemove,
			OnQueueSteer:      b.onQueueSteer,
			OnQueueEdit:       b.onQueueEdit,
			OnChangeQueueEdit: m.Store.ChangeQueueEdit,
			OnCancelQueueEdit: m.Store.CancelQueueEdit,
			OnSaveQueueEdit:   b.onSaveQueueEdit,
			OnQueueMove:       b.onQueueMove,
			QueueMoveFailed:   strings.HasPrefix(snap.LastAction, "queue: "),
		})
	}
	paintComposerBridge(b, b.emptyHero)
	if b.emptyHero {
		projects.HeroOption(c, m.Projects, *snap)
		ui.Box(c).Key("conversation-hero-stack-foot").Height(conversationHeroStackFoot).Shrink(0)
	} else {
		if !costui.OwnsPerformanceStats {
			chat.PerformanceUsageView(c, *snap, m.ChatPreferences.PerformanceUsage, b.muted)
		}
		costModel := m.SessionCost
		costModel.Snapshot = *snap
		if !composerTelemetryDock(c, *snap, costModel, b.muted) {
			costui.View(c, costModel, b.muted)
		}
	}
}

func paintComposerBridge(b *frameBridge, hero bool) {
	c := b.c
	m := &b.m
	snap := &b.snap
	slashCatalog := m.ComposerSlash
	filePaths := m.ComposerPaths
	if kind, _, _, _ := composer.ActiveSuggest(derefString(m.Draft)); kind == composer.SuggestMention {
		if len(filePaths) == 0 && m.OnIndexWorkspace != nil {
			filePaths = m.OnIndexWorkspace(strings.TrimSpace(m.WorkspaceRoot))
		}
	}
	permissionOptions, agentPresetOptions := m.Store.PresetPickerOptions(snap.SelectedID, !m.DisableDeveloperTools)
	presetSelection := m.Store.AgentPresetSelection()
	presetPick := m.AgentPresetPick
	if presetSelection.Label != "" {
		label := presetSelection.Label
		presetPick = &label
	}
	openModelSettings := m.OnOpenModelSettings
	if openModelSettings == nil {
		openModelSettings = m.OnOpenSettings
	}
	suppressComposerBlur := m.ModalOverlayActive ||
		(m.ImageLightboxPath != nil && strings.TrimSpace(*m.ImageLightboxPath) != "") ||
		snap.ArchiveConfirmation != nil ||
		(m.FeedbackCommentMsgID != nil && strings.TrimSpace(*m.FeedbackCommentMsgID) != "")
	m.Store.SetNextPromptEligible(!viewHasPendingStop(b.rawInteraction) && composer.NextPromptEligible(*snap, m.ComposerState, m.ConversationPreferences.NextPrompt, hero))
	b.nextPrompt = m.Store.NextPromptSnapshot()
	editing := m.ComposerState != nil && m.ComposerState.EditSeq > 0
	if !hero {
		chat.TodoPanelView(c, chat.TodoPanelModel{
			Todos:             snap.PlanBoard.Todos,
			ThemeID:           m.ThemeID,
			SystemDark:        m.SystemDark,
			Collapsed:         m.TodoPanelCollapsed,
			PendingSubmission: b.pendingSubmission,
		})
	}
	composer.View(c, composer.Model{
		Media:                           m.Media,
		GroupMembers:                    m.GroupMembers,
		NextPrompt:                      b.nextPrompt,
		OnAcceptNextPrompt:              b.onAcceptNextPrompt,
		ComposerBeam:                    m.ConversationPreferences.ComposerBeam && !renderpolicy.Minimal(),
		ComposerBeamStyle:               m.ConversationPreferences.ComposerBeamStyle,
		TypingFx:                        m.ConversationPreferences.TypingFx && !renderpolicy.Minimal(),
		TypingFxStyle:                   m.ConversationPreferences.TypingFxStyle,
		ResizeEnabled:                   m.ConversationPreferences.ComposerResize,
		Resize:                          m.ComposerResize,
		ResizeMaxWidth:                  maxf(0, m.Sizes.Center-conversationScrollGutter-32),
		OnResizeEnd:                     m.OnComposerResizeEnd,
		Snapshot:                        *snap,
		ThemeID:                         m.ThemeID,
		SystemDark:                      m.SystemDark,
		WorkspaceRoot:                   m.WorkspaceRoot,
		Inert:                           composer.RequiresWorkspace(*snap, hero),
		HostPlaceholder:                 m.HostPlaceholder,
		OnRequestWorkspace:              m.OnPickHeroWorkspace,
		Draft:                           m.Draft,
		State:                           m.ComposerState,
		OnSubmit:                        m.OnSubmitComposer,
		OnSubmitGesture:                 m.OnSubmitComposerGesture,
		OnOpenURL:                       m.OnOpenCitationURL,
		OnOpenReference:                 m.OnOpenDeliverable,
		OnAttachFiles:                   m.OnAttachComposerFiles,
		OnRetryAttachment:               m.OnRetryComposerFile,
		OnWorkspaceReference:            b.onWorkspaceRef,
		OnPasteImage:                    m.OnPasteComposerImage,
		Editing:                         editing,
		OnCancelEdit:                    b.onCancelComposerEdit,
		Hero:                            hero,
		Collapsed:                       !hero && b.composerCollapsed,
		SuppressBackdropBlur:            suppressComposerBlur,
		OnExpandCollapsed:               b.onExpandCollapsed,
		OnCardLayout:                    b.onCardLayout,
		ModelPick:                       m.ModelPick,
		PermissionOptions:               permissionOptions,
		AgentPresetOptions:              agentPresetOptions,
		PermissionPick:                  m.PermissionPick,
		AgentPresetPick:                 presetPick,
		AgentPresetSelection:            presetSelection,
		OnAgentPresetIntroduced:         m.Store.AcknowledgeAgentPresetIntroduction,
		SlashCatalog:                    slashCatalog,
		OnRetrySlashCommands:            b.onRetrySlashCommands,
		FilePaths:                       filePaths,
		OnSearchFileRefs:                m.OnSearchFileRefs,
		OnSearchReferences:              m.OnSearchReferences,
		OnQueryReferences:               m.OnQueryReferences,
		ExtraActions:                    b.composerExtraActions,
		SuggestList:                     m.ComposerSuggest,
		SkillsOpen:                      m.ComposerSkillsOpen,
		Skills:                          snap.SkillOptions,
		SkillsList:                      m.ComposerSkillsList,
		SkillsFilter:                    m.ComposerSkillsFilter,
		SkillHubHits:                    snap.SkillHubHits,
		OnSearchSkillHub:                m.OnSearchSkillHub,
		OnInstallSkillHub:               m.OnInstallSkillHub,
		OnDeleteSkill:                   m.OnDeleteSkill,
		SkillCreateName:                 m.SkillCreateName,
		OnCreateSkill:                   m.OnCreateSkill,
		OnToggleSkillModel:              m.OnToggleSkillModel,
		ChipEdit:                        m.ComposerChipEdit,
		UseTextInputClient:              m.UseComposerTextInput,
		TextInput:                       m.ComposerTextInput,
		OnSend:                          b.onSend,
		StopBlocked:                     viewHasPendingStop(b.rawInteraction),
		OnStop:                          b.onStopComposer,
		OnModelChange:                   b.onModelChange,
		OnRetryModels:                   b.onRetryModels,
		OnOpenModelSettings:             openModelSettings,
		OnModelEffortChange:             b.onModelEffortChange,
		OnModelAndEffortChange:          b.onModelAndEffortChange,
		OnExitPlanMode:                  b.onExitPlanMode,
		OnRetryPermissions:              b.onRetryPermissions,
		OnPermissionChange:              b.onPermissionChange,
		OnAgentPresetChange:             b.onAgentPresetChange,
		OnClearDraft:                    b.onClearDraft,
		OnNewSession:                    b.onNewSession,
		OnExecuteSlash:                  b.onExecuteSlash,
		OnPickCommand:                   b.onPickCommand,
		OnNativeCommandAction:           m.OnNativeCommandAction,
		OnLoadNativeCommandOptions:      m.Store.LoadNativeCommandOptions,
		OnSelectNativeCommandModel:      m.Store.SelectNativeCommandModel,
		OnSelectNativeCommandPermission: m.Store.SelectNativeCommandPermission,
		OnNativeCommandChanged:          m.OnNativeCommandChanged,
		OnToggleSkills:                  m.OnToggleComposerSkills,
		OnPickDirectory:                 m.OnPickComposerDirectory,
		OnPickImage:                     m.OnPickComposerImage,
		OnPickSpeech:                    m.OnPickComposerSpeech,
		Voice:                           m.ComposerVoice,
		OnStartVoice:                    m.OnStartComposerVoice,
		OnVoiceSettings:                 m.OnVoiceSettings,
		OnStopVoice:                     m.OnStopComposerVoice,
		OnCancelVoice:                   m.OnCancelComposerVoice,
		OnInsertVoice:                   m.OnInsertComposerVoice,
		OnCycleSpeech:                   m.OnCycleComposerSpeech,
		OnPickHeroWorkspace:             m.OnPickHeroWorkspace,
		WorkspacePickerAnchor:           m.WorkspacePickerAnchor,
		OnNoDirectory:                   m.OnNoDirectory,
		OnUseBusyEnterSetting:           m.Store.UseBusyEnterSetting,
		OnPromptModeChange:              b.onPromptModeChange,
	})
}
