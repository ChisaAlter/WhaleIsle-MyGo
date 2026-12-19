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
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/filelink"
	"whaleisle/internal/ui/i18n"
	interui "whaleisle/internal/ui/interaction"
	"whaleisle/internal/ui/projects"
	costui "whaleisle/internal/ui/sessioncost"
	"whaleisle/internal/ui/theme"
)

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

type conversationViewLayout struct {
	muted               ui.Color
	themeColors         theme.Colors
	rawInteraction      *interaction.ViewState
	interactionSnapshot interaction.ViewState
	inspectToolCall     func(string)
	phase               conversationLayoutPhase
	emptyHero           bool
	takeover            bool
	composerCollapsed   bool
	pendingSubmission   bool
	heroTrackMoving     bool
	colW                float32
	contentAxis         float32
	chatContentW        float32
	composerOuterW      float32
	paneTab             string
	enter               *conversationEnterState
	enterCard           ui.Rect
	enterViewport       ui.Rect
	residentCard        *ui.Rect
	enterScroll         *conversationEnterScroll
	collapseTracker     *frameCollapseTracker
}

type composerAdapter struct {
	store *session.Store

	selectedID            string
	stopHost              uint64
	stopGen               uint64
	stopTurn              float64
	draft                 *string
	composerState         *composer.DraftState
	workspaceRoot         string
	fileBindingID         string
	canAddSelectionToChat bool
	editMessageSeq        *float64
	onCreateSession       func()
	onDownloadSessionLog  func(string)
	projects              projects.Model
	presetPickLabel       string

	collapseTracker *frameCollapseTracker
	enterScroll     *conversationEnterScroll
	residentCard    *ui.Rect
	enterCard       *ui.Rect
	invalidate      func()

	composer composer.Model
	goalDock chat.PlanBoardModel
}

func (a *composerAdapter) bind(store *session.Store) {
	a.store = store
	a.composer = composer.Model{}
	a.goalDock = chat.PlanBoardModel{}
	if store == nil {
		return
	}
	a.goalDock.OnEditGoal = func(objective string) { store.EditGoal(context.Background(), objective) }
	a.goalDock.OnCompleteGoal = func() { store.CompleteGoal(context.Background()) }
	a.goalDock.OnClearGoal = func() { store.ClearGoal(context.Background()) }
	a.goalDock.OnPauseGoal = func() { store.PauseGoal(context.Background()) }
	a.goalDock.OnResumeGoal = func() { store.ResumeGoal(context.Background()) }

	a.composer.OnAcceptNextPrompt = func() string { return store.AcceptNextPrompt(a.composer.NextPrompt) }
	a.composer.OnWorkspaceReference = func(ref filelink.Reference) error {
		return insertWorkspaceReference(Model{
			Store:                 store,
			ComposerState:         a.composerState,
			CanAddSelectionToChat: a.canAddSelectionToChat,
			WorkspaceRoot:         a.workspaceRoot,
			FileBindingID:         a.fileBindingID,
		}, ref)
	}
	a.composer.OnCancelEdit = func() {
		if a.composerState != nil {
			a.composerState.EndEdit()
		}
	}
	a.composer.OnExpandCollapsed = func() {
		if a.collapseTracker != nil && a.enterScroll != nil {
			a.collapseTracker.state = composer.PinComposerExpanded(a.enterScroll.scroll.Y)
		}
	}
	a.composer.OnCardLayout = func(r ui.Rect) {
		if a.enterCard != nil {
			*a.enterCard = r
		}
		if r.W > 0 && r.H > 0 && a.residentCard != nil {
			changed := a.residentCard.W != r.W || a.residentCard.H != r.H
			*a.residentCard = r
			if changed && a.invalidate != nil {
				a.invalidate()
			}
		}
	}
	a.composer.OnAgentPresetIntroduced = store.AcknowledgeAgentPresetIntroduction
	a.composer.OnRetrySlashCommands = func() { store.RefreshSlashCommands(context.Background()) }
	a.composer.ExtraActions = func(c *ui.Context) { projects.ProjectStopButton(c, a.projects, a.selectedID) }
	a.composer.OnSend = func(text string) {
		editSeq := float64(0)
		if a.editMessageSeq != nil {
			editSeq = *a.editMessageSeq
			*a.editMessageSeq = 0
		}
		if editSeq > 0 {
			store.SendPromptEdit(context.Background(), text, editSeq)
		} else {
			store.SendPrompt(context.Background(), text)
		}
	}
	a.composer.OnStop = func() {
		cancelCapturedResponseKeys(store, a.selectedID, a.stopHost, a.stopGen, a.stopTurn)
	}
	a.composer.OnModelChange = func(label string) {
		if choice, ok := a.composer.Snapshot.ModelChoices[label]; ok {
			store.SelectModelSelectionForSessionID(context.Background(), a.selectedID, choice)
		}
	}
	a.composer.OnRetryModels = func() {
		store.RefreshModelCatalog(context.Background())
		store.RefreshProjections(context.Background())
	}
	a.composer.OnModelEffortChange = func(label string) {
		if choice, ok := a.composer.Snapshot.ModelEffortChoices[label]; ok {
			store.SelectModelEffortSelectionForSessionID(context.Background(), a.selectedID, choice)
		}
	}
	a.composer.OnModelAndEffortChange = func(modelLabel, effortLabel string) {
		if byEffort, ok := a.composer.Snapshot.ModelCatalogEffortChoices[modelLabel]; ok {
			if choice, ok := byEffort[effortLabel]; ok {
				store.SelectModelSelectionForSessionID(context.Background(), a.selectedID, choice)
			}
		}
	}
	a.composer.OnExitPlanMode = func() { store.ExitPlanMode(context.Background(), a.selectedID) }
	a.composer.OnRetryPermissions = func() {
		store.RefreshPermissionCatalog(context.Background())
		store.RefreshProjections(context.Background())
	}
	a.composer.OnPermissionChange = func(label string) {
		store.SelectPermissionValueForSession(context.Background(), a.selectedID, label)
	}
	a.composer.OnAgentPresetChange = func(label string) {
		store.SelectAgentPresetIDForSession(context.Background(), a.selectedID, label)
	}
	a.composer.OnClearDraft = func() {
		if a.draft != nil {
			*a.draft = ""
		}
		if a.editMessageSeq != nil {
			*a.editMessageSeq = 0
		}
	}
	a.composer.OnNewSession = func() {
		if a.onCreateSession != nil {
			a.onCreateSession()
		} else {
			store.CreateSession(context.Background())
		}
	}
	a.composer.OnExecuteSlash = func(ctx context.Context, line string) {
		_ = store.ExecuteCommandLine(ctx, line)
	}
	a.composer.OnPickCommand = func(generation uint64, sessionID, line string) {
		current := store.Published().Value
		if generation != current.ComposerHostGeneration || sessionID != current.SelectedID {
			return
		}
		if strings.TrimSpace(line) == "/export" && a.onDownloadSessionLog != nil {
			for _, descriptor := range current.SlashCommands {
				if descriptor.Name == "export" && descriptor.Input == nil && descriptor.DefinitionId != nil && *descriptor.DefinitionId == "@deepseek-ai/dsh-session-log-export" {
					a.onDownloadSessionLog(sessionID)
					return
				}
			}
		}
		store.PickComposerCommand(generation, sessionID, line)
	}
	a.composer.OnLoadNativeCommandOptions = store.LoadNativeCommandOptions
	a.composer.OnSelectNativeCommandModel = store.SelectNativeCommandModel
	a.composer.OnSelectNativeCommandPermission = store.SelectNativeCommandPermission
	a.composer.OnUseBusyEnterSetting = store.UseBusyEnterSetting
	a.composer.OnPromptModeChange = func(mode session.PromptMode) {
		store.SetPromptMode(mode)
	}
}

func frameComposerAdapter(c *ui.Context, store *session.Store) *composerAdapter {
	a := ui.Local(c.Root(), "frame-composer-adapter", func() composerAdapter { return composerAdapter{} })
	if a.store != store {
		a.bind(store)
	}
	return a
}

func updateComposerCollapse(
	conversationArea ui.Element,
	m *Model,
	snap *session.ViewState,
	rawInteraction *interaction.ViewState,
	phase conversationLayoutPhase,
	emptyHero, takeover bool,
	enterScroll *conversationEnterScroll,
) (*frameCollapseTracker, bool, bool) {
	scroll := enterScroll.scroll
	collapseTracker := ui.Local(conversationArea, frameKey2{tag: "composer-collapse", a: snap.SelectedID}, func() frameCollapseTracker { return frameCollapseTracker{} })
	pendingSubmission := (m.ComposerState != nil && m.ComposerState.Sending) || len(snap.PlanBoard.Pending) > 0
	viewportH := collapseTracker.lastViewportH
	scrollH := scroll.MaxY + viewportH
	followingTail := m.ChatList == nil || m.ChatList.AtEnd()
	editing := m.ComposerState != nil && m.ComposerState.EditSeq > 0
	collapseGuards := composer.ComposerCollapseGuards{
		ActivePhase:              phase == conversationActive && !emptyHero && !takeover,
		HasPendingInteraction:    viewHasPendingStop(*rawInteraction),
		HasMultilineOrAttachment: strings.Contains(derefString(m.Draft), "\n") || (m.ComposerState != nil && len(m.ComposerState.Attachments) > 0),
		HasEditSession:           editing,
	}
	if !collapseTracker.initialized || collapseTracker.session != snap.SelectedID || collapseTracker.phase != phase || collapseTracker.hero != emptyHero {
		collapseTracker.initialized = true
		collapseTracker.session = snap.SelectedID
		collapseTracker.phase = phase
		collapseTracker.hero = emptyHero
		collapseTracker.state = composer.ComposerCollapseState{}
		collapseTracker.prevScrollTop = scroll.Y
		collapseTracker.prevScrollH = scrollH
	} else if viewportH > 0 && (scroll.Y != collapseTracker.prevScrollTop || scrollH != collapseTracker.prevScrollH) {
		collapseTracker.state = composer.ReduceComposerScroll(collapseTracker.state, composer.ComposerScrollSample{
			ScrollTop:        scroll.Y,
			ScrollHeight:     scrollH,
			ClientHeight:     viewportH,
			PrevScrollTop:    collapseTracker.prevScrollTop,
			PrevScrollHeight: collapseTracker.prevScrollH,
			FollowingTail:    followingTail,
		}, collapseGuards)
		collapseTracker.prevScrollTop = scroll.Y
		collapseTracker.prevScrollH = scrollH
	} else if !composer.CanCollapseComposer(collapseGuards) && collapseTracker.state.Mode == composer.ComposerCollapseCollapsed {
		collapseTracker.state = composer.ComposerCollapseState{}
	}
	return collapseTracker, composer.IsComposerCollapsed(collapseTracker.state, collapseGuards), pendingSubmission
}

func paintConversationAreaPtr(
	c *ui.Context,
	m *Model,
	snap *session.ViewState,
	rawInteraction *interaction.ViewState,
	colors theme.Colors,
	muted ui.Color,
	inspectToolCall func(string),
) {
	phase := conversationPhase(*snap, viewHasSessionInteractions(*rawInteraction))
	emptyHero := phase == conversationHero
	interactionSnapshot, takeover := composerInteraction(*rawInteraction)
	// Electron chat chrome sits ~20 DIP lower than the rail brand (caption
	// overlay). Add top inset on the chat column only — not the rail.
	conversationArea := ui.Column(c.Key(frameKey2{tag: "conversation-files", a: snap.SelectedID})).Grow(1).MinWidth(0).MinHeight(0)
	if skinLayout := theme.ResolvedSkinLayout(m.ThemeID, m.SystemDark); skinLayout.Active() {
		if !chrome.BackdropActive() || skinLayout.Skin == theme.SkinCodex {
			conversationArea.Background(theme.Color(skinLayout.ChatBackground))
		}
		conversationArea.Radius(0).Padding(0)
	}
	enter := conversationEnterLazy(c, conversationArea, conversationEnterOwner(*snap), emptyHero, snap.PromptAttempted, func() string {
		return conversationEnterStructure(*m, *snap, phase, takeover)
	})
	if takeover || phase == conversationSettling {
		enter.cancel()
	}
	residentCard := ui.Local(conversationArea, frameKey3{tag: "interaction-resident-card", a: snap.PlanHistoryBinding, b: snap.SelectedID}, func() ui.Rect { return ui.Rect{} })
	enterScroll := ui.Local(conversationArea, "conversation-enter-scroll", func() conversationEnterScroll { return conversationEnterScroll{} })
	enterScroll.signal(enter, c.Now())
	v := ui.Local(conversationArea, "conversation-view-layout", func() conversationViewLayout { return conversationViewLayout{} })
	*v = conversationViewLayout{
		themeColors:         colors,
		muted:               muted,
		rawInteraction:      rawInteraction,
		interactionSnapshot: interactionSnapshot,
		inspectToolCall:     inspectToolCall,
		phase:               phase,
		emptyHero:           emptyHero,
		takeover:            takeover,
		enter:               enter,
		residentCard:        residentCard,
		enterScroll:         enterScroll,
	}
	v.collapseTracker, v.composerCollapsed, v.pendingSubmission = updateComposerCollapse(conversationArea, m, snap, rawInteraction, phase, emptyHero, takeover, enterScroll)
	m.Sizes.discardStaleChatSearchHandoff(snap)
	paneTab := "chat"
	if m.ChatPaneTab != nil && strings.TrimSpace(*m.ChatPaneTab) != "" {
		paneTab = strings.TrimSpace(*m.ChatPaneTab)
	}
	if m.DisableDeveloperTools && paneTab == "trajectory" {
		paneTab = "chat"
	}
	v.paneTab = paneTab
	chatFind := m.Sizes.ensureChatFind()
	if chatFind != nil && allowChatFindShortcut(m, v.paneTab, true) && conversationArea.Shortcut(ui.Cmd, ui.KeyF) {
		chatFind.TriggerOpen()
	}
	conversationArea.Children(func() {
		if mainSubagentConversationBodyPtr(c, m) {
			enter.cancel()
			return
		}
		if conversationTabsShownPtr(m, snap, rawInteraction) {
			conversationViewTabs(c, *m, colors, false)
		}
		projects.ConversationWorkspaceScope(c, m.Projects, snap.SelectedID, m.Sizes.Center)
		conversationFileDropPtr(c, m, conversationArea, snap.SelectedID)
		m.Store.MarkMainConversationViewed(snap.SelectedID)

		v.colW, v.contentAxis, v.chatContentW, v.composerOuterW = resolveConversationAxes(c, m, emptyHero)
		if m.HostStatus != nil {
			m.HostStatus(c)
		}
		chat.StatusView(c, chat.Model{
			Snapshot: *snap, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
			ConnectionBanner: m.ConnectionBanner, OnReconnect: m.OnReconnect,
			CheckpointBanner: m.CheckpointBanner, OnRetryCheckpoint: m.OnRetryCheckpoint,
		})
		conversationHistoryStatus(c, *m, *snap, muted)
		// ConversationRoot: same chatContent column for transcript + docked composer.
		chatRegion := ui.Column(c).Key("conversation-body").Label(archiveText("对话正文", "Conversation body")).Grow(1).MinHeight(0)
		heroTrack := ui.Local(chatRegion, "hero-track-state", func() heroTrackState { return heroTrackState{} })
		bottomOpen := m.Sizes != nil && m.Sizes.Bottom > 40
		now := c.Now()
		if !heroTrack.initialized {
			heroTrack.initialized = true
			heroTrack.lastColW = v.colW
			heroTrack.lastOuterW = v.composerOuterW
			heroTrack.lastBottom = bottomOpen
		} else if math.Abs(float64(heroTrack.lastColW-v.colW)) > 0.5 ||
			math.Abs(float64(heroTrack.lastOuterW-v.composerOuterW)) > 0.5 ||
			heroTrack.lastBottom != bottomOpen {
			heroTrack.lastColW = v.colW
			heroTrack.lastOuterW = v.composerOuterW
			heroTrack.lastBottom = bottomOpen
			if !c.Preferences().ReduceMotion {
				heroTrack.animUntil = now.Add(shellTrackTransition.Duration + 60*time.Millisecond)
			}
		}
		v.heroTrackMoving = !c.Preferences().ReduceMotion &&
			(now.Before(heroTrack.animUntil) || (v.colW > 0 && chatRegion.Bounds().W > 0 && math.Abs(float64(chatRegion.Bounds().W-v.colW)) > 1))
		chatRegion.ObserveLayout(func(r ui.Rect) {
			v.enterViewport = r
			if r.H > 0 && r.H != v.collapseTracker.lastViewportH {
				v.collapseTracker.lastViewportH = r.H
				c.Invalidate()
			}
		})
		bindChatStopRegion(chatRegion, m, *snap)
		chatRegion.Children(func() {
			paneTab := "chat"
			if m.ChatPaneTab != nil && strings.TrimSpace(*m.ChatPaneTab) != "" {
				paneTab = strings.TrimSpace(*m.ChatPaneTab)
			}
			if m.DisableDeveloperTools && paneTab == "trajectory" {
				paneTab = "chat"
			}
			v.paneTab = paneTab
			// The ledger owns its empty/loading states. Chat's hero or
			// history-error placeholder must not hide the selected view.
			if paneTab != "trajectory" && (phase == conversationHero || phase == conversationSettling || (snap.HistoryError != nil && snap.MessageCount() == 0)) {
				if phase == conversationHero || phase == conversationSettling {
					// EmptyHero centers inside scrollBody below the
					// shared titlebar band; here the caption overlays
					// the chat column, so a fixed 48-DIP lead drops the
					// centered stack the same 24 DIP.
					ui.Box(c).Key("conversation-hero-caption-bias").Height(workspaceCaptionHeight).Shrink(0)
				}
				ui.Box(c).Key("conversation-phase-space").Grow(1).MinHeight(0)
			} else {
				transcript := ui.Box(c).Grow(1).MinHeight(0).Clip()
				m.Sizes.Workspace.setConversationBounds(transcript.Bounds())
				transcript.Children(func() {
					paintConversationTranscript(c, m, snap, transcript, v)
				})
				if paneTab != "trajectory" && m.PlanBoardOpen == nil && m.TodoPanelCollapsed == nil && !m.UseComposerTextInput && (snap.PlanBoard.PlanMode || snap.PlanBoard.Goal != nil || len(snap.PlanBoard.Todos) > 0) {
					// Goal/todo/takeover cards share the transcript content axis.
					ui.Row(c).FillWidth().Padding(0, conversationScrollGutter, 0, 0).Children(func() {
						ui.Box(c).Grow(1).MinWidth(0)
						ui.Column(c).Width(v.chatContentW).MaxWidthPercent(100).MinWidth(0).Children(func() {
							chat.PlanBoardView(c, conversationPlanBoardModel(m, snap, false, true, true))
						})
						ui.Box(c).Grow(1).MinWidth(0)
					})
				}
			}
			paintConversationComposerSeat(c, m, snap, v)
			// Hero and skeleton share one centered stack: the space below
			// mirrors the growing space above so the column stays centered.
			if emptyHero || phase == conversationSettling {
				ui.Box(c).Key("conversation-hero-bottom-space").Grow(1).MinHeight(0)
			}
		})
	})
}

func paintConversationTranscript(c *ui.Context, m *Model, snap *session.ViewState, transcript ui.Element, v *conversationViewLayout) {
	transcriptWidth, sideGrow := v.chatContentW, float32(1)
	if v.paneTab == "trajectory" {
		// The original trajectory ledger fills ConversationRoot.
		transcriptWidth, sideGrow = v.colW, 0
	} else {
		// Native List fills scrollBody; its rows reserve the stable
		// five-DIP bar before centering W. The viewport clears two.
		transcriptWidth, sideGrow = maxf(0, v.colW-conversationScrollMargin), 0
	}
	ui.Row(c).Fill().Children(func() {
		ui.Box(c).Grow(sideGrow).MinWidth(0)
		chatPane := ui.Column(c.Key("frame-chat-pane")).Width(transcriptWidth).FillHeight().MinWidth(0)
		if swapAlpha := v.enter.swapOpacity(c.Now(), c.Preferences().ReduceMotion); swapAlpha < 1 {
			chatPane = chatPane.Opacity(swapAlpha)
		}
		chatPane.Children(func() {
			paintConversationChatPane(c, m, snap, transcriptWidth, v)
		})
		ui.Box(c).Grow(sideGrow).MinWidth(0)
	})
	if v.paneTab != "trajectory" && snap.MessageCount() > 0 && m.ChatList != nil {
		ui.Box(c).Key("turn-rail-seat").Attach(ui.AnchorRight, ui.AnchorRight).Right(6).Children(func() {
			railModel := chat.Model{Snapshot: *snap, ThemeID: m.ThemeID, SystemDark: m.SystemDark, List: m.ChatList, Preferences: m.ChatPreferences, ThinkingExpanded: m.ThinkingExpanded, OnLoadEarlier: func() { m.Store.LoadEarlierHistory(context.Background()) }}
			chat.TurnRailView(c, railModel, transcriptWidth, func(seq float64) {
				chat.ScrollToMessageSeq(railModel, seq, ui.Start)
				if m.Store != nil {
					for _, turn := range snap.HistoryNavigation.Turns {
						if turn.Seq == seq && !turn.Loaded {
							m.Store.JumpToHistoryTurn(context.Background(), snap.SelectedID, snap.HistoryNavigation.Request, seq)
							break
						}
					}
				}
			})
		})
	}
	if v.paneTab != "trajectory" && snap.MessageCount() > 0 && m.ChatList != nil && !m.ChatList.AtEnd() {
		chat.JumpToLatestButton(c, m.ChatList)
	}
	paintConversationWidthControlsPtr(c, m, transcript, v.contentAxis, v.paneTab != "trajectory", &v.enterScroll.scroll)
}

func paintConversationChatPane(c *ui.Context, m *Model, snap *session.ViewState, transcriptWidth float32, v *conversationViewLayout) {
	if v.paneTab == "trajectory" {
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
		// Electron ui-trajectory: toolbar + timeline + ledger (not PlanBoard).
		chat.TrajectoryView(c, chat.TrajectoryModel{
			PaneWidth:      transcriptWidth,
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
			LineWrap:       m.TrajectoryLineWrap,
			OnLoadEarlier: func() {
				m.Store.LoadEarlierHistory(context.Background())
			},
			OnCopyDetail: func(text string) {
				if strings.TrimSpace(text) != "" {
					mygo.Clipboard.WriteText(text)
				}
			},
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
	chatFind := m.Sizes.ensureChatFind()
	if chatFind != nil {
		if handoff := m.Sizes.consumeChatSearchHandoff(snap); handoff != nil {
			chatFind.QueueHandoff(snap.PlanHistoryBinding, snap.SelectedID, *handoff)
		}
	}
	chat.View(c, chat.Model{
		OnPreviewDeliverablePresentation: m.OnPreviewDeliverablePresentation,
		OnInspectToolCall:                inspectActionFor(v.inspectToolCall, m.toolCallInspector()),
		TurnContributions:                m.ConversationTurnContributions,
		Inspector:                        navigation,
		Find:                             chatFind,
		AllowFindShortcut:                func() bool { return allowChatFindShortcut(m, v.paneTab, false) },
		GroupRoom:                        m.GroupRoom, GroupMembers: m.GroupMembers, OnReplyGroupThread: m.OnReplyGroupThread,
		DisableDeveloperTools: m.DisableDeveloperTools,
		Preferences:           m.ChatPreferences,
		CotTranslationStore:   m.CotTranslationStore,
		ScheduleStore:         m.ScheduleStore, OnOpenScheduleTask: m.OnOpenScheduleTask,
		Snapshot:           *snap,
		ContentWidth:       v.contentAxis,
		ThemeID:            m.ThemeID,
		SystemDark:         m.SystemDark,
		List:               m.ChatList,
		Scroll:             &v.enterScroll.scroll,
		ThinkingExpanded:   m.ThinkingExpanded,
		SuppressStatus:     true,
		FullColumnViewport: true,
		ConnectionBanner:   m.ConnectionBanner,
		OnReconnect:        m.OnReconnect,
		CheckpointBanner:   m.CheckpointBanner,
		OnRetryCheckpoint:  m.OnRetryCheckpoint,
		FeedbackStore:      m.Store,
		HistoryStore:       m.Store,
		OnMessageFeedback: func(messageID, rating, note string) {
			m.Store.RateMessage(context.Background(), messageID, rating, note)
		},
		OnClearMessageFeedback: func(messageID string) {
			m.Store.ClearMessageFeedback(context.Background(), messageID)
		},
		FeedbackCommentMsgID: m.FeedbackCommentMsgID,
		FeedbackCommentDraft: m.FeedbackCommentDraft,
		OnForkTurn:           func(seq float64) { m.Store.ForkTurn(context.Background(), snap.SelectedID, seq) },
		EditingSeq:           editingSeq,
		EditReturnSeq:        editReturnSeq,
		OnCancelEdit: func() {
			if m.ComposerState != nil {
				snapLastEditSeq := m.ComposerState.EditSeq
				m.ComposerState.EndEdit()
				if !m.ComposerState.Sending {
					m.ComposerState.EditFocus = false
					m.ComposerState.EditReturnSeq = snapLastEditSeq
				}
			}
		},
		OnEditMessage: func(seq float64, body string) {
			if m.ComposerState != nil && session.CanEditMessage(*snap, seq) {
				m.ComposerState.BeginEdit(snap.SelectedID, seq, body)
			}
		},
		OnQuoteMessage: func(body string) {
			chat.QuoteIntoDraft(m.Draft, body)
		},
		OnLoadEarlier: func() {
			m.Store.LoadEarlierHistory(context.Background())
		},
		ImageLightboxPath:            m.ImageLightboxPath,
		OnOpenImageLightbox:          m.OnOpenImageLightbox,
		OnCloseImageLightbox:         m.OnCloseImageLightbox,
		OnOpenCitationURL:            m.OnOpenCitationURL,
		OnOpenChangesReview:          func(scope session.TurnFileScope, target session.TurnFileTarget) { OpenChangesReview(*m, scope, target) },
		OnOpenPlanResource:           m.OnOpenPlanResource,
		OnOpenDeliverable:            m.OnOpenDeliverable,
		OnPreviewDeliverable:         m.OnPreviewDeliverable,
		OnOpenHistoryReference:       m.OnOpenHistoryReference,
		VisualReply:                  m.VisualReply,
		VisualReplyBitmap:            m.VisualReplyBitmap,
		OnPreviewVisualReply:         m.OnPreviewVisualReply,
		OnInteractVisualReply:        m.OnInteractVisualReply,
		OpenUIParent:                 m.OpenUIParent,
		OpenUIWindow:                 m.OpenUIWindow,
		OpenUIMediaOcclusions:        openUIMediaOcclusions(*m),
		OnStopInteractiveVisualReply: m.OnStopInteractiveVisualReply,
		OnReadVisualReply:            m.OnReadVisualReply,
		OnSaveVisualReply:            m.OnSaveVisualReply,
		OnCloseVisualReply:           m.OnCloseVisualReply,
		OnSendCodeBlockToTerminal:    m.OnSendCodeBlockToTerminal,
		OnSaveCodeBlock:              m.OnSaveCodeBlock,
	})
	if inspectorActive {
		syncInspectorChatProjection(*m, navigation)
	}
}

func conversationPlanBoardModel(m *Model, snap *session.ViewState, pendingSubmission, hideGoal, hideQueue bool) chat.PlanBoardModel {
	selectedID := snap.SelectedID
	return chat.PlanBoardModel{
		Board:             snap.PlanBoard,
		PendingSubmission: pendingSubmission,
		HideGoal:          hideGoal,
		LoadQueueImage:    m.Store.QueueImageLoader(selectedID, snap.PlanBoard.QueueActions.Scope),
		ThemeID:           m.ThemeID,
		SystemDark:        m.SystemDark,
		HideQueue:         hideQueue,
		Open:              m.PlanBoardOpen,
		GoalDraft:         m.GoalDraft,
		OnCreateGoal: func(objective string) {
			m.Store.CreateGoal(context.Background(), objective)
		},
		OnEditGoal: func(objective string) {
			m.Store.EditGoal(context.Background(), objective)
		},
		OnCompleteGoal: func() {
			m.Store.CompleteGoal(context.Background())
		},
		OnClearGoal: func() {
			m.Store.ClearGoal(context.Background())
		},
		OnPauseGoal: func() {
			m.Store.PauseGoal(context.Background())
		},
		OnResumeGoal: func() {
			m.Store.ResumeGoal(context.Background())
		},
		OnQueueRemove: func(itemID string) {
			m.Store.UpdateQueue(context.Background(), selectedID, itemID, session.QueueActionRemove)
		},
		OnQueueSteer: func(itemID string) {
			m.Store.UpdateQueue(context.Background(), selectedID, itemID, session.QueueActionSteer)
		},
		QueueEditor: snap.QueueEditor,
		OnQueueEdit: func(itemID, _ string) {
			m.Store.BeginQueueEditForSession(context.Background(), selectedID, itemID)
		},
		OnChangeQueueEdit: m.Store.ChangeQueueEdit,
		OnCancelQueueEdit: m.Store.CancelQueueEdit,
		OnSaveQueueEdit:   func(token uint64) { m.Store.SaveQueueEdit(context.Background(), token) },
		OnQueueMove: func(itemID string, toIndex int) {
			m.Store.MoveQueue(context.Background(), selectedID, itemID, toIndex)
		},
		QueueMoveFailed: strings.HasPrefix(snap.LastAction, "queue: "),
	}
}

func paintConversationComposerSeat(c *ui.Context, m *Model, snap *session.ViewState, v *conversationViewLayout) {
	// Electron keeps the composer seat mounted on the trajectory tab
	// (data-conversation-composer-overlay); do not hide it.
	// ConversationRoot.composerSeat is flex:none: the transcript
	// yields height before the input and its below-card status rows.
	seat := ui.Row(c).Key("conversation-composer-seat").FillWidth().Shrink(0).Padding(0, conversationScrollGutter, 0, 0)
	seat.Children(func() {
		ui.Box(c).Grow(1).MinWidth(0)
		ui.Column(c).Key("conversation-composer-stack").Width(v.composerOuterW).MaxWidthPercent(100).MinWidth(0).
			OffsetAfterLayout(func(r ui.Rect) ui.Point {
				return ui.Point{Y: v.enter.measure(c.Now(), v.enterCard, r, v.enterViewport)}
			}).Children(func() {
			if v.phase == conversationSettling {
				// The unknown page settles on the Hero shell: same fish,
				// title slot and input-card geometry, no blank box and no
				// jump when the composer mounts.
				settlingCol := ui.Column(c.Key("frame-settling-memo")).FillWidth()
				if !v.heroTrackMoving {
					settlingCol.Memo(settlingSkeletonMemoVersion(*m, v.composerOuterW))
				}
				settlingCol.Children(func() {
					conversationSettlingSkeleton(c, v.themeColors)
				})
				return
			}
			if v.emptyHero {
				heroCol := ui.Column(c.Key("frame-hero-headline-memo")).FillWidth()
				if !v.heroTrackMoving {
					heroCol.Memo(heroHeadlineMemoVersion(*m, v.composerOuterW))
				}
				heroCol.Children(func() {
					conversationHeroHeadline(c, *m, v.themeColors)
				})
			}
			adapter := frameComposerAdapter(c, m.Store)
			adapter.goalDock.Board = snap.PlanBoard
			adapter.goalDock.ThemeID = m.ThemeID
			adapter.goalDock.SystemDark = m.SystemDark
			chat.GoalDockViewPtr(c, &adapter.goalDock, m.Store)
			if m.Interactions != nil {
				viewSnap := v.interactionSnapshot
				viewSnap.QuestionHistory = nil
				viewSnap.AutoAllow = false
				viewSnap.Banner = ""
				region := ui.Box(c.Key("conversation-interaction")).FillWidth().MinWidth(0)
				region.Children(func() {
					interui.View(c, interui.Model{
						Snapshot:           viewSnap,
						ScopeAgentID:       snap.SelectedID,
						ThemeID:            m.ThemeID,
						SystemDark:         m.SystemDark,
						Store:              m.Interactions,
						OnAutoAllowChanged: m.OnAutoAllowChanged,
						OnOpenPlanResource: m.OnOpenPlanResource,
					}, *v.residentCard)
				})
			}
			ordinary := ui.Box(c).Key("conversation-composer-input").FillWidth()
			if v.takeover {
				// Keep the resident draft identity without painting, focus,
				// or a second occupied footer while approval/questions own it.
				ordinary.Absolute().Top(0).Left(0).Right(0).Invisible()
			}
			ordinary.Children(func() {
				if projects.ConversationComposer(c, m.Projects, snap.SelectedID, selectedConversationParent(*snap)) {
					return
				}
				if !v.emptyHero {
					// Queued prompts sit directly above the composer; the
					// expanded plan board keeps goal/todo/plan sections only.
					chat.QueueDockView(c, conversationPlanBoardModel(m, snap, v.pendingSubmission, false, false))
				}
				paintConversationComposer(c, m, snap, v, adapter)
				if v.emptyHero {
					projects.HeroOption(c, m.Projects, *snap, m.OnPickHeroWorkspace)
					// Padding belongs to the centered composerHero item.
					ui.Box(c).Key("conversation-hero-stack-foot").Height(conversationHeroStackFoot).Shrink(0)
				} else {
					// sessioncost owns the whole compact statistics row;
					// painting the chat line as well duplicated it.
					if !costui.OwnsPerformanceStats {
						chat.PerformanceUsageView(c, *snap, m.ChatPreferences.PerformanceUsage, v.muted)
					}
					costModel := m.SessionCost
					costModel.Snapshot = *snap
					if !composerTelemetryDock(c, snap, costModel, v.muted) {
						costui.View(c, costModel, v.muted)
					}
				}
			})
		})
		ui.Box(c).Grow(1).MinWidth(0)
	})
}

func paintConversationComposer(c *ui.Context, m *Model, snap *session.ViewState, v *conversationViewLayout, adapter *composerAdapter) {
	// Prefer live commands/list from main; do not invent stub slash rows.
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
		adapter.presetPickLabel = presetSelection.Label
		presetPick = &adapter.presetPickLabel
	}
	openModelSettings := m.OnOpenModelSettings
	if openModelSettings == nil {
		openModelSettings = m.OnOpenSettings
	}
	suppressComposerBlur := m.ModalOverlayActive ||
		(m.ImageLightboxPath != nil && strings.TrimSpace(*m.ImageLightboxPath) != "") ||
		snap.ArchiveConfirmation != nil ||
		(m.FeedbackCommentMsgID != nil && strings.TrimSpace(*m.FeedbackCommentMsgID) != "")
	hasPendingStop := viewHasPendingStop(*v.rawInteraction)
	m.Store.SetNextPromptEligible(!hasPendingStop && composer.NextPromptEligible(*snap, m.ComposerState, m.ConversationPreferences.NextPrompt, v.emptyHero))
	nextPrompt := m.Store.NextPromptSnapshot()
	editing := m.ComposerState != nil && m.ComposerState.EditSeq > 0
	if !v.emptyHero {
		// Electron TodoPanel: todos-only dock above composer (not PlanBoard).
		chat.TodoPanelView(c, chat.TodoPanelModel{
			Todos:             snap.PlanBoard.Todos,
			ThemeID:           m.ThemeID,
			SystemDark:        m.SystemDark,
			Collapsed:         m.TodoPanelCollapsed,
			PendingSubmission: v.pendingSubmission,
		})
	}

	adapter.selectedID = snap.SelectedID
	adapter.stopHost = snap.ComposerHostGeneration
	adapter.stopGen = snap.StopGeneration
	adapter.stopTurn = snap.StopTurnSeq
	adapter.draft = m.Draft
	adapter.composerState = m.ComposerState
	adapter.workspaceRoot = m.WorkspaceRoot
	adapter.fileBindingID = m.FileBindingID
	adapter.canAddSelectionToChat = m.CanAddSelectionToChat
	adapter.editMessageSeq = m.EditMessageSeq
	adapter.onCreateSession = m.OnCreateSession
	adapter.onDownloadSessionLog = m.OnDownloadSessionLog
	adapter.projects = m.Projects
	adapter.collapseTracker = v.collapseTracker
	adapter.enterScroll = v.enterScroll
	adapter.residentCard = v.residentCard
	adapter.enterCard = &v.enterCard
	adapter.invalidate = c.Services().Invalidate

	cm := &adapter.composer
	cm.Media = m.Media
	cm.GroupMembers = m.GroupMembers
	cm.NextPrompt = nextPrompt
	// The composer beam and the typing echo are two of the effects minimal
	// mode pauses; the stored host preference runs again once it is off.
	cm.ComposerBeam = m.ConversationPreferences.ComposerBeam && !renderpolicy.Minimal()
	cm.ComposerBeamStyle = m.ConversationPreferences.ComposerBeamStyle
	cm.TypingFx = m.ConversationPreferences.TypingFx && !renderpolicy.Minimal()
	cm.TypingFxStyle = m.ConversationPreferences.TypingFxStyle
	cm.ResizeEnabled = m.ConversationPreferences.ComposerResize
	cm.Resize = m.ComposerResize
	cm.ResizeMaxWidth = maxf(0, m.Sizes.Center-conversationScrollGutter-32)
	cm.OnResizeEnd = m.OnComposerResizeEnd
	cm.Snapshot = *snap
	cm.ThemeID = m.ThemeID
	cm.SystemDark = m.SystemDark
	cm.WorkspaceRoot = m.WorkspaceRoot
	cm.Inert = composer.RequiresWorkspace(*snap, v.emptyHero)
	cm.HostPlaceholder = m.HostPlaceholder
	cm.OnRequestWorkspace = m.OnPickHeroWorkspace
	cm.Draft = m.Draft
	cm.State = m.ComposerState
	cm.OnSubmit = m.OnSubmitComposer
	cm.OnSubmitGesture = m.OnSubmitComposerGesture
	cm.OnOpenURL = m.OnOpenCitationURL
	cm.OnOpenReference = m.OnOpenDeliverable
	cm.OnAttachFiles = m.OnAttachComposerFiles
	cm.OnRetryAttachment = m.OnRetryComposerFile
	cm.OnPasteImage = m.OnPasteComposerImage
	cm.Editing = editing
	cm.Hero = v.emptyHero
	cm.Collapsed = !v.emptyHero && v.composerCollapsed
	cm.SuppressBackdropBlur = suppressComposerBlur
	cm.ModelPick = m.ModelPick
	cm.PermissionOptions = permissionOptions
	cm.AgentPresetOptions = agentPresetOptions
	cm.PermissionPick = m.PermissionPick
	cm.AgentPresetPick = presetPick
	cm.AgentPresetSelection = presetSelection
	cm.SlashCatalog = slashCatalog
	cm.FilePaths = filePaths
	cm.OnSearchFileRefs = m.OnSearchFileRefs
	cm.OnSearchReferences = m.OnSearchReferences
	cm.OnQueryReferences = m.OnQueryReferences
	cm.SuggestList = m.ComposerSuggest
	cm.SkillsOpen = m.ComposerSkillsOpen
	cm.Skills = snap.SkillOptions
	cm.SkillsList = m.ComposerSkillsList
	cm.SkillsFilter = m.ComposerSkillsFilter
	cm.SkillHubHits = snap.SkillHubHits
	cm.OnSearchSkillHub = m.OnSearchSkillHub
	cm.OnInstallSkillHub = m.OnInstallSkillHub
	cm.OnDeleteSkill = m.OnDeleteSkill
	cm.SkillCreateName = m.SkillCreateName
	cm.OnCreateSkill = m.OnCreateSkill
	cm.OnToggleSkillModel = m.OnToggleSkillModel
	cm.ChipEdit = m.ComposerChipEdit
	cm.UseTextInputClient = m.UseComposerTextInput
	cm.TextInput = m.ComposerTextInput
	cm.StopBlocked = hasPendingStop
	cm.OnOpenModelSettings = openModelSettings
	cm.OnNativeCommandAction = m.OnNativeCommandAction
	cm.OnNativeCommandChanged = m.OnNativeCommandChanged
	cm.OnToggleSkills = m.OnToggleComposerSkills
	cm.OnPickDirectory = m.OnPickComposerDirectory
	cm.OnPickImage = m.OnPickComposerImage
	cm.OnPickSpeech = m.OnPickComposerSpeech
	cm.Voice = m.ComposerVoice
	cm.OnStartVoice = m.OnStartComposerVoice
	cm.OnVoiceSettings = m.OnVoiceSettings
	cm.OnStopVoice = m.OnStopComposerVoice
	cm.OnCancelVoice = m.OnCancelComposerVoice
	cm.OnInsertVoice = m.OnInsertComposerVoice
	cm.OnCycleSpeech = m.OnCycleComposerSpeech
	cm.OnPickHeroWorkspace = m.OnPickHeroWorkspace
	cm.WorkspacePickerAnchor = m.WorkspacePickerAnchor
	cm.OnNoDirectory = m.OnNoDirectory

	composer.ViewPtr(c, cm)
}

var (
	telemetrySpeedSVG = ui.MustParseSVG([]byte(`<svg width="16" height="16" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg" stroke-width="1"><path d="M3.4041 13.096C2.49514 12.187 1.87614 11.0288 1.62537 9.76798C1.37459 8.50716 1.50331 7.20028 1.99525 6.01261C2.48719 4.82494 3.32025 3.80981 4.3891 3.09557C5.45795 2.38134 6.71458 2.00008 8.0001 2C9.28563 2.00008 10.5423 2.38134 11.6111 3.09557C12.68 3.80981 13.513 4.82494 14.005 6.01261C14.4969 7.20028 14.6256 8.50716 14.3748 9.76798C14.1241 11.0288 13.5051 12.187 12.5961 13.096" stroke="currentColor"/><path d="M8 8.49994L11.6114 4.88855" stroke="currentColor"/><path d="M8 9.75C8.69036 9.75 9.25 9.19036 9.25 8.5C9.25 7.80964 8.69036 7.25 8 7.25C7.30964 7.25 6.75 7.80964 6.75 8.5C6.75 9.19036 7.30964 9.75 8 9.75Z" fill="currentColor"/></svg>`))
	telemetryCacheSVG = ui.MustParseSVG([]byte(`<svg width="16" height="16" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg" stroke-width="1"><path d="M13.1967 5.1869C13.7232 4.77378 14.0003 4.30517 14.0001 3.82819C14.0003 3.3512 13.7232 2.88259 13.1967 2.46947C12.6702 2.05635 11.9128 1.71328 11.0006 1.47475C10.0885 1.23621 9.05371 1.11062 8.00039 1.1106C6.94707 1.11057 5.9123 1.23612 5.00009 1.47461C4.08742 1.71301 3.32948 2.05604 2.80249 2.46919C2.2755 2.88235 1.99805 3.35106 1.99805 3.82819C1.99805 4.30531 2.2755 4.77402 2.80249 5.18718C3.32948 5.60033 4.08742 5.94336 5.00009 6.18176C5.9123 6.42025 6.94707 6.5458 8.00039 6.54578C9.05371 6.54575 10.0885 6.42016 11.0006 6.18163C11.9128 5.94309 12.6702 5.60002 13.1967 5.1869Z" stroke="currentColor"/><path d="M2 3.80371V11.7848" stroke="currentColor"/><path d="M14 3.80371V11.7848" stroke="currentColor"/><path d="M2 7.81396C2 8.60524 2.63214 9.36411 3.75736 9.92363C4.88258 10.4832 6.4087 10.7975 8 10.7975C9.5913 10.7975 11.1174 10.4832 12.2426 9.92363C13.3679 9.36411 14 8.60524 14 7.81396" stroke="currentColor"/><path d="M2 11.7847C2 12.6081 2.63214 13.3977 3.75736 13.98C4.88258 14.5622 6.4087 14.8893 8 14.8893C9.5913 14.8893 11.1174 14.5622 12.2426 13.98C13.3679 13.3977 14 12.6081 14 11.7847" stroke="currentColor"/></svg>`))
)

func composerTelemetryDock(c *ui.Context, snap *session.ViewState, m costui.Model, muted ui.Color) bool {
	if snap.SelectedID == "" || m.State == nil {
		return false
	}
	for _, ns := range m.Preferences.Namespaces {
		if ns.NS == "ui-conversation" {
			raw := strings.ReplaceAll(string(ns.Value), " ", "")
			if strings.Contains(raw, `"sessionCost":true`) || strings.Contains(raw, `"statsLine":false`) {
				return false
			}
			break
		}
	}
	memo := ui.Local(c.Root(), "dock-performance-history-derived", func() session.HistoryDerivedMemo { return session.HistoryDerivedMemo{} })
	perfTokens, perfMS, _ := memo.RecordedPerformance(*snap)
	var prompt, hit float64
	for _, source := range snap.CostSources {
		if source.ID != snap.SelectedID || source.Usage == nil {
			continue
		}
		for _, route := range source.Usage.Models {
			if route.Peak != nil {
				prompt += route.Peak.Miss + route.Peak.Hit
				hit += route.Peak.Hit
			}
			if route.OffPeak != nil {
				prompt += route.OffPeak.Miss + route.OffPeak.Hit
				hit += route.OffPeak.Hit
			}
		}
	}
	if prompt <= 0 {
		for _, source := range snap.CostSources {
			if source.Usage == nil {
				continue
			}
			for _, route := range source.Usage.Models {
				if route.Peak != nil {
					prompt += route.Peak.Miss + route.Peak.Hit
					hit += route.Peak.Hit
				}
				if route.OffPeak != nil {
					prompt += route.OffPeak.Miss + route.OffPeak.Hit
					hit += route.OffPeak.Hit
				}
			}
		}
	}
	hasSpeed := perfMS > 0 && perfTokens > 0
	hasCache := prompt > 0
	if !hasSpeed && !hasCache {
		return false
	}
	// InputBar .dock keeps its 24px stat row 4px under the card and 4px above
	// the window edge; the region's own 4 DIP bottom pad ends the strip.
	ui.Column(c).Key("composer-dock").Label(archiveText("输入栏停靠区", "Composer dock")).FillWidth().MinHeight(28).Padding(design.Sp(1), design.Sp(2), 0, design.Sp(2)).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Key("composer-dock-stats").FillWidth().Justify(ui.Center).AlignItems(ui.Center).Gap(design.Sp(3)).Children(func() {
			if hasSpeed {
				ui.Row(c).AlignItems(ui.Center).Gap(design.Sp(1.5)).Padding(design.BorderWidth, design.Sp(2)).Children(func() {
					ui.Icon(c, telemetrySpeedSVG).Size(14, 14).TextColor(muted)
					ui.Text(c, fmt.Sprintf("%.0f %s", perfTokens*1000/perfMS, i18n.T(i18n.KeyComposerDockSpeedUnit))).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(muted)
				})
			}
			if hasCache {
				pct := 100 * hit / prompt
				pctText := fmt.Sprintf("%.0f%%", math.Round(pct))
				if pct < 100 && math.Round(pct) >= 100 {
					pctText = fmt.Sprintf("%.1f%%", pct)
				}
				ui.Row(c).AlignItems(ui.Center).Gap(design.Sp(1.5)).Padding(design.BorderWidth, design.Sp(2)).Children(func() {
					ui.Icon(c, telemetryCacheSVG).Size(14, 14).TextColor(muted)
					ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyComposerDockCacheHit), pctText)).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(muted)
				})
			}
		})
	})
	return true
}
