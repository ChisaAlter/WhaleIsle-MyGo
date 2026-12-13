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
	rawInteraction      interaction.ViewState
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

func updateComposerCollapse(
	conversationArea ui.Element,
	m *Model,
	snap session.ViewState,
	rawInteraction interaction.ViewState,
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
		HasPendingInteraction:    viewHasPendingStop(rawInteraction),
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
	snap session.ViewState,
	rawInteraction interaction.ViewState,
	colors theme.Colors,
	muted ui.Color,
	inspectToolCall func(string),
) {
	phase := conversationPhase(snap, viewHasSessionInteractions(rawInteraction))
	emptyHero := phase == conversationHero
	interactionSnapshot, takeover := composerInteraction(rawInteraction)
	// Electron chat chrome sits ~20 DIP lower than the rail brand (caption
	// overlay). Add top inset on the chat column only — not the rail.
	conversationArea := ui.Column(c.Key(frameKey2{tag: "conversation-files", a: snap.SelectedID})).Grow(1).MinWidth(0).MinHeight(0)
	if skinLayout := theme.ResolvedSkinLayout(m.ThemeID, m.SystemDark); skinLayout.Active() {
		if !chrome.BackdropActive() || skinLayout.Skin == theme.SkinCodex {
			conversationArea.Background(theme.Color(skinLayout.ChatBackground))
		}
		conversationArea.Radius(0).Padding(0)
	}
	enter := conversationEnterLazy(c, conversationArea, conversationEnterOwner(snap), emptyHero, snap.PromptAttempted, func() string {
		return conversationEnterStructure(*m, snap, phase, takeover)
	})
	if takeover || phase == conversationSettling {
		enter.cancel()
	}
	residentCard := ui.Local(conversationArea, frameKey3{tag: "interaction-resident-card", a: snap.PlanHistoryBinding, b: snap.SelectedID}, func() ui.Rect { return ui.Rect{} })
	enterScroll := ui.Local(conversationArea, "conversation-enter-scroll", func() conversationEnterScroll { return conversationEnterScroll{} })
	enterScroll.signal(enter, c.Now())
	v := &conversationViewLayout{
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
			Snapshot: snap, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
			ConnectionBanner: m.ConnectionBanner, OnReconnect: m.OnReconnect,
			CheckpointBanner: m.CheckpointBanner, OnRetryCheckpoint: m.OnRetryCheckpoint,
		})
		conversationHistoryStatus(c, *m, snap, muted)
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
		bindChatStopRegion(chatRegion, m, snap)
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

func paintConversationTranscript(c *ui.Context, m *Model, snap session.ViewState, transcript ui.Element, v *conversationViewLayout) {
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
			railModel := chat.Model{Snapshot: snap, ThemeID: m.ThemeID, SystemDark: m.SystemDark, List: m.ChatList, Preferences: m.ChatPreferences, ThinkingExpanded: m.ThinkingExpanded, OnLoadEarlier: func() { m.Store.LoadEarlierHistory(context.Background()) }}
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

func paintConversationChatPane(c *ui.Context, m *Model, snap session.ViewState, transcriptWidth float32, v *conversationViewLayout) {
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
			Snapshot:       snap,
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
		Snapshot:           snap,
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
			if m.ComposerState != nil && session.CanEditMessage(snap, seq) {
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
	})
	if inspectorActive {
		syncInspectorChatProjection(*m, navigation)
	}
}

func conversationPlanBoardModel(m *Model, snap session.ViewState, pendingSubmission, hideGoal, hideQueue bool) chat.PlanBoardModel {
	return chat.PlanBoardModel{
		Board:             snap.PlanBoard,
		PendingSubmission: pendingSubmission,
		HideGoal:          hideGoal,
		LoadQueueImage:    m.Store.QueueImageLoader(snap.SelectedID, snap.PlanBoard.QueueActions.Scope),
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
			m.Store.UpdateQueue(context.Background(), snap.SelectedID, itemID, session.QueueActionRemove)
		},
		OnQueueSteer: func(itemID string) {
			m.Store.UpdateQueue(context.Background(), snap.SelectedID, itemID, session.QueueActionSteer)
		},
		QueueEditor: snap.QueueEditor,
		OnQueueEdit: func(itemID, _ string) {
			m.Store.BeginQueueEditForSession(context.Background(), snap.SelectedID, itemID)
		},
		OnChangeQueueEdit: m.Store.ChangeQueueEdit,
		OnCancelQueueEdit: m.Store.CancelQueueEdit,
		OnSaveQueueEdit:   func(token uint64) { m.Store.SaveQueueEdit(context.Background(), token) },
		OnQueueMove: func(itemID string, toIndex int) {
			m.Store.MoveQueue(context.Background(), snap.SelectedID, itemID, toIndex)
		},
		QueueMoveFailed: strings.HasPrefix(snap.LastAction, "queue: "),
	}
}

func paintConversationComposerSeat(c *ui.Context, m *Model, snap session.ViewState, v *conversationViewLayout) {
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
			chat.GoalDockView(c, chat.PlanBoardModel{
				Board: snap.PlanBoard, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
				OnEditGoal:     func(objective string) { m.Store.EditGoal(context.Background(), objective) },
				OnCompleteGoal: func() { m.Store.CompleteGoal(context.Background()) },
				OnClearGoal:    func() { m.Store.ClearGoal(context.Background()) },
				OnPauseGoal:    func() { m.Store.PauseGoal(context.Background()) },
				OnResumeGoal:   func() { m.Store.ResumeGoal(context.Background()) },
			}, m.Store)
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
				if projects.ConversationComposer(c, m.Projects, snap.SelectedID, selectedConversationParent(snap)) {
					return
				}
				if !v.emptyHero {
					// Queued prompts sit directly above the composer; the
					// expanded plan board keeps goal/todo/plan sections only.
					chat.QueueDockView(c, conversationPlanBoardModel(m, snap, v.pendingSubmission, false, false))
				}
				paintConversationComposer(c, m, snap, v)
				if v.emptyHero {
					projects.HeroOption(c, m.Projects, snap, m.OnPickHeroWorkspace)
					// Padding belongs to the centered composerHero item.
					ui.Box(c).Key("conversation-hero-stack-foot").Height(conversationHeroStackFoot).Shrink(0)
				} else {
					// sessioncost owns the whole compact statistics row;
					// painting the chat line as well duplicated it.
					if !costui.OwnsPerformanceStats {
						chat.PerformanceUsageView(c, snap, m.ChatPreferences.PerformanceUsage, v.muted)
					}
					costModel := m.SessionCost
					costModel.Snapshot = snap
					if !composerTelemetryDock(c, snap, costModel, v.muted) {
						costui.View(c, costModel, v.muted)
					}
				}
			})
		})
		ui.Box(c).Grow(1).MinWidth(0)
	})
}

func paintConversationComposer(c *ui.Context, m *Model, snap session.ViewState, v *conversationViewLayout) {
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
	m.Store.SetNextPromptEligible(!viewHasPendingStop(v.rawInteraction) && composer.NextPromptEligible(snap, m.ComposerState, m.ConversationPreferences.NextPrompt, v.emptyHero))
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
	stopStore, stopSel, stopHost, stopGen, stopTurn := m.Store, snap.SelectedID, snap.ComposerHostGeneration, snap.StopGeneration, snap.StopTurnSeq
	composer.View(c, composer.Model{
		Media:              m.Media,
		GroupMembers:       m.GroupMembers,
		NextPrompt:         nextPrompt,
		OnAcceptNextPrompt: func() string { return m.Store.AcceptNextPrompt(nextPrompt) },
		// The composer beam and the typing echo are two of the effects minimal
		// mode pauses; the stored host preference runs again once it is off.
		ComposerBeam:         m.ConversationPreferences.ComposerBeam && !renderpolicy.Minimal(),
		ComposerBeamStyle:    m.ConversationPreferences.ComposerBeamStyle,
		TypingFx:             m.ConversationPreferences.TypingFx && !renderpolicy.Minimal(),
		TypingFxStyle:        m.ConversationPreferences.TypingFxStyle,
		ResizeEnabled:        m.ConversationPreferences.ComposerResize,
		Resize:               m.ComposerResize,
		ResizeMaxWidth:       maxf(0, m.Sizes.Center-conversationScrollGutter-32),
		OnResizeEnd:          m.OnComposerResizeEnd,
		Snapshot:             snap,
		ThemeID:              m.ThemeID,
		SystemDark:           m.SystemDark,
		WorkspaceRoot:        m.WorkspaceRoot,
		Inert:                composer.RequiresWorkspace(snap, v.emptyHero),
		HostPlaceholder:      m.HostPlaceholder,
		OnRequestWorkspace:   m.OnPickHeroWorkspace,
		Draft:                m.Draft,
		State:                m.ComposerState,
		OnSubmit:             m.OnSubmitComposer,
		OnSubmitGesture:      m.OnSubmitComposerGesture,
		OnOpenURL:            m.OnOpenCitationURL,
		OnOpenReference:      m.OnOpenDeliverable,
		OnAttachFiles:        m.OnAttachComposerFiles,
		OnRetryAttachment:    m.OnRetryComposerFile,
		OnWorkspaceReference: func(ref filelink.Reference) error { return insertWorkspaceReference(*m, ref) },
		OnPasteImage:         m.OnPasteComposerImage,
		Editing:              editing,
		OnCancelEdit: func() {
			if m.ComposerState != nil {
				m.ComposerState.EndEdit()
			}
		},
		Hero:                 v.emptyHero,
		Collapsed:            !v.emptyHero && v.composerCollapsed,
		SuppressBackdropBlur: suppressComposerBlur,
		OnExpandCollapsed:    func() { v.collapseTracker.state = composer.PinComposerExpanded(v.enterScroll.scroll.Y) },
		OnCardLayout: func(r ui.Rect) {
			v.enterCard = r
			if r.W > 0 && r.H > 0 {
				changed := v.residentCard.W != r.W || v.residentCard.H != r.H
				*v.residentCard = r
				if changed {
					c.Invalidate()
				}
			}
		},
		ModelPick:               m.ModelPick,
		PermissionOptions:       permissionOptions,
		AgentPresetOptions:      agentPresetOptions,
		PermissionPick:          m.PermissionPick,
		AgentPresetPick:         presetPick,
		AgentPresetSelection:    presetSelection,
		OnAgentPresetIntroduced: m.Store.AcknowledgeAgentPresetIntroduction,
		SlashCatalog:            slashCatalog,
		OnRetrySlashCommands:    func() { m.Store.RefreshSlashCommands(context.Background()) },
		FilePaths:               filePaths,
		OnSearchFileRefs:        m.OnSearchFileRefs,
		OnSearchReferences:      m.OnSearchReferences,
		OnQueryReferences:       m.OnQueryReferences,
		ExtraActions:            func(c *ui.Context) { projects.ProjectStopButton(c, m.Projects, snap.SelectedID) },
		SuggestList:             m.ComposerSuggest,
		SkillsOpen:              m.ComposerSkillsOpen,
		Skills:                  snap.SkillOptions,
		SkillsList:              m.ComposerSkillsList,
		SkillsFilter:            m.ComposerSkillsFilter,
		SkillHubHits:            snap.SkillHubHits,
		OnSearchSkillHub:        m.OnSearchSkillHub,
		OnInstallSkillHub:       m.OnInstallSkillHub,
		OnDeleteSkill:           m.OnDeleteSkill,
		SkillCreateName:         m.SkillCreateName,
		OnCreateSkill:           m.OnCreateSkill,
		OnToggleSkillModel:      m.OnToggleSkillModel,
		ChipEdit:                m.ComposerChipEdit,
		UseTextInputClient:      m.UseComposerTextInput,
		TextInput:               m.ComposerTextInput,
		OnSend: func(text string) {
			editSeq := float64(0)
			if m.EditMessageSeq != nil {
				editSeq = *m.EditMessageSeq
				*m.EditMessageSeq = 0
			}
			if editSeq > 0 {
				m.Store.SendPromptEdit(context.Background(), text, editSeq)
			} else {
				m.Store.SendPrompt(context.Background(), text)
			}
		},
		StopBlocked: viewHasPendingStop(v.rawInteraction),
		OnStop:      func() { cancelCapturedResponseKeys(stopStore, stopSel, stopHost, stopGen, stopTurn) },
		OnModelChange: func(label string) {
			if choice, ok := snap.ModelChoices[label]; ok {
				m.Store.SelectModelSelectionForSessionID(context.Background(), snap.SelectedID, choice)
			}
		},
		OnRetryModels: func() {
			m.Store.RefreshModelCatalog(context.Background())
			m.Store.RefreshProjections(context.Background())
		},
		OnOpenModelSettings: openModelSettings,
		OnModelEffortChange: func(label string) {
			if choice, ok := snap.ModelEffortChoices[label]; ok {
				m.Store.SelectModelEffortSelectionForSessionID(context.Background(), snap.SelectedID, choice)
			}
		},
		OnModelAndEffortChange: func(modelLabel, effortLabel string) {
			if byEffort, ok := snap.ModelCatalogEffortChoices[modelLabel]; ok {
				if choice, ok := byEffort[effortLabel]; ok {
					m.Store.SelectModelSelectionForSessionID(context.Background(), snap.SelectedID, choice)
				}
			}
		},
		OnExitPlanMode: func() { m.Store.ExitPlanMode(context.Background(), snap.SelectedID) },
		OnRetryPermissions: func() {
			m.Store.RefreshPermissionCatalog(context.Background())
			m.Store.RefreshProjections(context.Background())
		},
		OnPermissionChange: func(label string) {
			m.Store.SelectPermissionValueForSession(context.Background(), snap.SelectedID, label)
		},
		OnAgentPresetChange: func(label string) {
			m.Store.SelectAgentPresetIDForSession(context.Background(), snap.SelectedID, label)
		},
		OnClearDraft: func() {
			if m.Draft != nil {
				*m.Draft = ""
			}
			if m.EditMessageSeq != nil {
				*m.EditMessageSeq = 0
			}
		},
		OnNewSession: func() {
			if m.OnCreateSession != nil {
				m.OnCreateSession()
			} else {
				m.Store.CreateSession(context.Background())
			}
		},
		OnExecuteSlash: func(ctx context.Context, line string) {
			_ = m.Store.ExecuteCommandLine(ctx, line)
		},
		OnPickCommand: func(generation uint64, sessionID, line string) {
			current := m.Store.Published().Value
			if generation != current.ComposerHostGeneration || sessionID != current.SelectedID {
				return
			}
			if strings.TrimSpace(line) == "/export" && m.OnDownloadSessionLog != nil {
				for _, descriptor := range current.SlashCommands {
					if descriptor.Name == "export" && descriptor.Input == nil && descriptor.DefinitionId != nil && *descriptor.DefinitionId == "@deepseek-ai/dsh-session-log-export" {
						m.OnDownloadSessionLog(sessionID)
						return
					}
				}
			}
			m.Store.PickComposerCommand(generation, sessionID, line)
		},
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
		OnPromptModeChange: func(mode session.PromptMode) {
			m.Store.SetPromptMode(mode)
		},
	})
}

var (
	telemetrySpeedSVG = ui.MustParseSVG([]byte(`<svg width="16" height="16" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg" stroke-width="1"><path d="M3.4041 13.096C2.49514 12.187 1.87614 11.0288 1.62537 9.76798C1.37459 8.50716 1.50331 7.20028 1.99525 6.01261C2.48719 4.82494 3.32025 3.80981 4.3891 3.09557C5.45795 2.38134 6.71458 2.00008 8.0001 2C9.28563 2.00008 10.5423 2.38134 11.6111 3.09557C12.68 3.80981 13.513 4.82494 14.005 6.01261C14.4969 7.20028 14.6256 8.50716 14.3748 9.76798C14.1241 11.0288 13.5051 12.187 12.5961 13.096" stroke="currentColor"/><path d="M8 8.49994L11.6114 4.88855" stroke="currentColor"/><path d="M8 9.75C8.69036 9.75 9.25 9.19036 9.25 8.5C9.25 7.80964 8.69036 7.25 8 7.25C7.30964 7.25 6.75 7.80964 6.75 8.5C6.75 9.19036 7.30964 9.75 8 9.75Z" fill="currentColor"/></svg>`))
	telemetryCacheSVG = ui.MustParseSVG([]byte(`<svg width="16" height="16" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg" stroke-width="1"><path d="M13.1967 5.1869C13.7232 4.77378 14.0003 4.30517 14.0001 3.82819C14.0003 3.3512 13.7232 2.88259 13.1967 2.46947C12.6702 2.05635 11.9128 1.71328 11.0006 1.47475C10.0885 1.23621 9.05371 1.11062 8.00039 1.1106C6.94707 1.11057 5.9123 1.23612 5.00009 1.47461C4.08742 1.71301 3.32948 2.05604 2.80249 2.46919C2.2755 2.88235 1.99805 3.35106 1.99805 3.82819C1.99805 4.30531 2.2755 4.77402 2.80249 5.18718C3.32948 5.60033 4.08742 5.94336 5.00009 6.18176C5.9123 6.42025 6.94707 6.5458 8.00039 6.54578C9.05371 6.54575 10.0885 6.42016 11.0006 6.18163C11.9128 5.94309 12.6702 5.60002 13.1967 5.1869Z" stroke="currentColor"/><path d="M2 3.80371V11.7848" stroke="currentColor"/><path d="M14 3.80371V11.7848" stroke="currentColor"/><path d="M2 7.81396C2 8.60524 2.63214 9.36411 3.75736 9.92363C4.88258 10.4832 6.4087 10.7975 8 10.7975C9.5913 10.7975 11.1174 10.4832 12.2426 9.92363C13.3679 9.36411 14 8.60524 14 7.81396" stroke="currentColor"/><path d="M2 11.7847C2 12.6081 2.63214 13.3977 3.75736 13.98C4.88258 14.5622 6.4087 14.8893 8 14.8893C9.5913 14.8893 11.1174 14.5622 12.2426 13.98C13.3679 13.3977 14 12.6081 14 11.7847" stroke="currentColor"/></svg>`))
)

func composerTelemetryDock(c *ui.Context, snap session.ViewState, m costui.Model, muted ui.Color) bool {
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
	perfTokens, perfMS, _ := memo.RecordedPerformance(snap)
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
