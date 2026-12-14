// Package chat renders the conversation message list: Markdown, tool cards,
// diffs, thinking blocks, images, feedback, usage and plan panels.
package chat

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/cottranslation"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/planpreview"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
	"whaleisle/internal/ui/widgets/diff"
	"whaleisle/internal/ui/widgets/markdown"
)

// Model is chat state for one frame.
type Model struct {
	OpenUIParent          uintptr
	OpenUIWindow          *mygo.Window
	OpenUIMediaOcclusions []mygo.Rectangle
	// OnInspectToolCall opens the session inspector at the record that carries a
	// tool call. The message ID and sequence travel with the call ID so the
	// inspector can select the exact log row instead of guessing.
	OnInspectToolCall     func(callID, messageID string, seq float64)
	Inspector             *InspectorNavigation
	Find                  *FindState
	AllowFindShortcut     func() bool
	DisableDeveloperTools bool
	GroupRoom             bool
	GroupMembers          []session.GroupMember
	OnReplyGroupThread    func(string)
	Preferences           settings.ChatPreferences
	CotTranslationStore   *cottranslation.Store
	ScheduleStore         *schedstore.Store
	OnOpenScheduleTask    func(schedstore.Entry)
	HistoryStore          *session.Store
	FeedbackStore         *session.Store
	EditReturnSeq         *float64
	EditingSeq            float64
	OnCancelEdit          func()
	Snapshot              session.ViewState
	ThemeID               string
	SystemDark            bool
	// ContentWidth is the shared chat width axis; zero uses the original 748px fallback.
	ContentWidth float32
	// FullColumnViewport keeps the main transcript's scrollbar at the column edge.
	FullColumnViewport bool
	List               *ui.ListState
	Scroll             *ui.ScrollState
	ThinkingExpanded   *map[string]bool
	ConnectionBanner   string
	OnReconnect        func()
	CheckpointBanner   string
	OnRetryCheckpoint  func()
	// SuppressStatus lets the conversation shell keep status visible in Hero,
	// settling and transcript phases without rendering it a second time here.
	SuppressStatus bool
	// UsageJobsToday nil omits the jobs segment; non-nil shows even when zero.
	UsageJobsToday *int
	UsageBalance   string
	OnOpenUsage    func()
	// OnMessageFeedback submits thumbs (rating "up"|"down") with optional note.
	OnMessageFeedback func(messageID, rating, note string)
	// OnClearMessageFeedback maps to messageFeedback/delete.
	OnClearMessageFeedback func(messageID string)
	// FeedbackCommentMsgID / FeedbackCommentDraft drive the optional dislike reason field.
	FeedbackCommentMsgID *string
	FeedbackCommentDraft *string
	OnEditMessage        func(seq float64, body string)
	OnForkTurn           func(seq float64)
	// TurnContributions adds native entry points; original plugin bodies stay in
	// their retained browser owner. The callback receives the actual closing row.
	TurnContributions func(*ui.Context, session.ViewState, session.Message)
	// OnQuoteMessage inserts a markdown quote of the message into the composer draft.
	OnQuoteMessage       func(body string)
	OnLoadEarlier        func()
	ImageLightboxPath    *string
	OnOpenImageLightbox  func(displayPath string)
	OnCloseImageLightbox func()
	OnOpenCitationURL    func(url string)
	OnOpenPlanResource   func(planpreview.Document)
	// OnOpenDeliverable retains the existing open behavior for message references.
	OnOpenDeliverable func(path string)
	// OnPreviewDeliverable is a separate read-only entry point for an authorized
	// delivery. It must return an error rather than invoking a Host opener.
	OnPreviewDeliverable             func(path string) error
	OnPreviewDeliverablePresentation func(path, presentation string) error
	// Starts on the UI thread and completes on the UI thread. The local
	// reference owns failure/retry presentation; later preview loading does not.
	OnOpenHistoryReference       func(path string, complete func(error))
	OnOpenChangesReview          func(session.TurnFileScope, session.TurnFileTarget)
	VisualReply                  session.VisualReplyState
	VisualReplyBitmap            *ui.Bitmap
	OnPreviewVisualReply         func(attachmentID string)
	OnInteractVisualReply        func(attachmentID string)
	OnStopInteractiveVisualReply func()
	OnReadVisualReply            func(attachmentID string)
	OnSaveVisualReply            func(attachmentID string)
	OnCloseVisualReply           func()
	OnSendCodeBlockToTerminal    func(language, code string)
	OnSaveCodeBlock              func(language, code string)
}

// JumpToLatestButton renders a compact circular floating button anchored near
// the bottom of the transcript container to scroll back to the latest message.
func JumpToLatestButton(c *ui.Context, list *ui.ListState) {
	if list == nil || list.AtEnd() {
		return
	}
	t := design.For(c)
	label := i18n.Pick("回到底部", "Jump to latest")
	ui.Row(c).Key("chat-jump-to-latest-seat").Absolute().Left(0).Right(design.Sp(8)).Bottom(design.Sp(3)).
		Justify(ui.End).PassThrough().Children(func() {
		btn := coss.Button(c, "", coss.ButtonOptions{
			Variant: coss.ButtonOutline,
			Size:    coss.ButtonIconSM,
			Icon:    coss.IconArrowDown,
			Label:   label,
			Key:     "chat-jump-to-latest",
		}).Radius(design.RadiusFull).Background(t.Card).Tooltip(label)
		if btn.Clicked() {
			list.ScrollToEnd()
		}
	})
}

// View paints the message list with FollowEnd for future streaming.
func View(c *ui.Context, m Model) {
	renderAttachmentSnapshot(m.Snapshot, func() { conversationView(c, m) })
}

func conversationView(c *ui.Context, m Model) {
	if m.GroupRoom {
		if m.Inspector != nil {
			m.Inspector.CancelPicking()
			m.Inspector.CancelReveal()
		}
		groupThreadsView(c, m)
		return
	}
	th := theme.Resolve(m.ThemeID)
	colors := th.ActiveFor(c, m.SystemDark)
	tokens := design.For(c)
	fg := tokens.Foreground
	muted := tokens.MutedForeground
	border := tokens.Border
	field := tokens.Muted
	accent := tokens.Primary
	hover := tokens.Accent
	_ = th
	_ = colors.BG

	// The snapshot carries the tool/workflow/delivery projection built with it;
	// re-projecting here re-decoded every message on every render pass. Fixtures
	// that assemble a ViewState by hand go through the memo in render_memo.go.
	root := ui.Column(c).Fill().MinHeight(0)
	list := m.List
	if list == nil {
		list = ui.Local(root, "transcript-list", func() ui.ListState { return ui.ListState{FollowEnd: true} })
	}

	projected := projectChatMessages(m.Snapshot)
	viewMemo := ui.Local(root, "transcript-view-memo", func() transcriptViewMemo { return transcriptViewMemo{} })
	msgs, transcriptControls, actionTargets, messageKeys := viewMemo.resolve(m)

	derived := ui.Local(root, "history-derived", func() session.HistoryDerivedMemo { return session.HistoryDerivedMemo{} })
	cards := prepareScheduleContextCached(root, m, derived)
	// Index each todo_write call's predecessor from the same loaded event window
	// the transcript draws, as the installed todo history does.
	todoBaselines := projectedTodoBaselines(m.Snapshot)
	historyRows := transcriptHistoryRows(m)
	runningStatus := deriveRunningTurnStatus(m.Snapshot, m.ConnectionBanner)
	runningRows := transcriptRunningStatusRows(runningStatus)
	runningClock := ui.Local(root, "running-turn-clock", func() runningTurnClock { return runningTurnClock{} })
	runningClock.observe(runningStatus, m.Snapshot.PlanHistoryBinding+":"+m.Snapshot.SelectedID, c.Now())
	prepareTranscriptListWithTail(m, messageKeys, list, runningRows > 0)
	history := ui.Local(root, "transcript-history", func() transcriptHistoryState { return transcriptHistoryState{} })
	history.prepare(m, msgs, list)
	history.observeInput(c, list)
	prepareHistoryNavigationLanding(m, msgs, list)
	find := m.Find
	if find == nil {
		find = ui.Local(root, "chat-find-state", func() FindState { return FindState{} })
	}
	allowFind := m.AllowFindShortcut == nil || m.AllowFindShortcut()
	if allowFind && (root.Shortcut(ui.Cmd, ui.KeyF) || c.PageShortcut(ui.Cmd, ui.KeyF)) {
		find.TriggerOpen()
	}
	var findVisible []session.Message
	if find.Open || find.pendingHandoff != nil {
		findVisible = visibleProjectedMessages(m.Snapshot)
	}
	find.prepareFrame(c, m, findVisible, msgs, transcriptControls, list)
	if m.Inspector != nil {
		prepareSessionInspector(m, msgs, transcriptControls, list, projected)
		if m.Inspector.SessionID == m.Snapshot.SelectedID && m.Inspector.Target != nil {
			c.Services().Invalidate()
		}
	}
	root.Children(func() {
		if !m.SuppressStatus {
			StatusView(c, m)
		}
		HistoryNavigationView(c, m, list, muted)
		chatFindBarView(c, m, find, findVisible, msgs, transcriptControls, list, history)
		panelRendered := whaleUIPanelView(c, m)
		if !m.FullColumnViewport {
			coss.Separator(c, coss.Horizontal)
		}
		if len(msgs) == 0 && historyRows == 0 && runningRows == 0 {
			if m.Inspector != nil {
				m.Inspector.CancelPicking()
				m.Inspector.CancelReveal()
			}
			// The empty Session is the Hero's job (conversationPhase), so this
			// only paints for a standalone surface, an errored settle, or the
			// Whale assistant session (which opts out of the Hero shell).
			if m.Snapshot.HistoryError == nil && !panelRendered {
				if isWhaleAssistantConversation(m.Snapshot) {
					whaleEmptyWelcomeView(c, m.Snapshot, colors, muted)
					return
				}
				if !m.FullColumnViewport {
					ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Text(c, i18n.T(i18n.KeyChatEmpty)).FontSize(theme.InterfaceSize(14)).TextColor(muted)
					})
				}
			}
			ui.Box(c).Grow(1) // keep composer pinned to the bottom of the dialogue column
			return
		}
		services := c.Services()
		inspector := inspectorChatNavigation(m)
		transcript := ui.List(c, list, len(msgs)+historyRows+runningRows).Fill().ObserveLayout(func(box ui.Rect) {
			history.observeViewport(box)
			if history.requested && !m.Snapshot.HistoryPageBusy {
				services.Invalidate()
			}
		})
		scroll := m.Scroll
		if scroll == nil && inspector != nil {
			scroll = ui.Local(transcript, "inspector-scroll", func() ui.ScrollState { return ui.ScrollState{} })
		}
		if scroll != nil {
			transcript.TrackScroll(scroll)
		}
		if inspector != nil {
			inspectorChatViewportActive(c, m, inspector, transcript, list)
		}
		chatFindViewportActive(find, transcript)
		if find.returnFocusPending {
			transcript.Focus()
			find.returnFocusPending = false
		}
		if m.FullColumnViewport {
			transcript.ScrollbarInsets(0, -3, 0, 0)
		}
		if inspector != nil {
			inspectorChatPickerOverlay(c, m, colors, list, scroll)
		}
		if !m.FullColumnViewport && !list.AtEnd() {
			JumpToLatestButton(c, list)
		}
		transcript.Rows(func(row ui.ListRow) {
			if row.Index < historyRows {
				transcriptRowContent(row.Context, m, func() {
					transcriptLoadEarlierView(row.Context, m, history, colors, muted)
				})
				return
			}
			messageIndex := row.Index - historyRows
			if messageIndex >= len(msgs) {
				transcriptRowContent(row.Context, m, func() {
					runningTurnStatusView(row.Context, m, runningStatus, runningClock, muted, border, theme.RenderPreferences().Chat.Size-14)
				})
				return
			}
			ui.Column(row.Context).FillWidth().ObserveLayout(func(box ui.Rect) {
				history.observeMessage(messageKeys[messageIndex], messageIndex, box)
			}).Children(func() {
				paintMessage := func() {
					msg := msgs[messageIndex]
					// The transcript column already clears the Original 32 DIP side
					// gutter when it owns the scrollbar, so a row spends its padding
					// vertically only there: process rows sit 6 apart, an answer 12,
					// a turn header 16. A standalone surface keeps its own 16 DIP side
					// inset because no column provides one.
					var prev session.Message
					if messageIndex > 0 {
						prev = msgs[messageIndex-1]
					}
					padT, padB := messageSpacing(msg, prev)
					if padB < 0 && (!transcriptControls[msg.ID].open) {
						padB = 0
					}
					padL, padR := float32(16), float32(16)
					if m.FullColumnViewport {
						padL, padR = 0, 0
					}
					if msg.Kind == session.MessageKindThinking || msg.Kind == session.MessageKindTool {
						// ChatGroupSeat .body reserves a stable scrollbar gutter
						// (~4.67 DIP) beside its members; mirror the reservation on
						// the right edge of process rows.
						padR = max(padR, 4.67)
					}
					isSystem := msg.Kind == session.MessageKindText && msg.Role == "system"
					messageRoot := ui.Column(row.Context).Padding(padT, padR, padB, padL).Gap(design.Sp(1)).Fill()
					if inspector != nil {
						inspectorChatRowGeometryActive(inspector, msg, messageRoot, padT, padR, padB, padL)
					}
					chatFindRowGeometry(find, msg, messageRoot, padT, padR, padB, padL)
					messageRoot.Children(func() {
						if control, ok := transcriptControls[msg.ID]; ok {
							transcriptControlView(row.Context, control, m, colors)
							return
						}
						if msg.Kind == session.MessageKindQuestionReply {
							QuestionReplyView(row.Context, msg, m.Snapshot.PlanHistoryBinding+":"+m.Snapshot.SelectedID, colors, fg, muted)
							return
						}
						if msg.Kind == session.MessageKindContext {
							if msg.ContextWaking {
								TurnTriggerView(row.Context, msg, m.Snapshot.PlanHistoryBinding+":"+m.Snapshot.SelectedID, colors)
							} else {
								ContextInjectionView(row.Context, msg, m.Snapshot.PlanHistoryBinding+":"+m.Snapshot.SelectedID, colors)
							}
							return
						}
						if msg.Kind == session.MessageKindSystemPrompt {
							SystemPromptView(row.Context, m, msg, fg, muted)
							return
						}
						if msg.Retry != nil {
							RetryStatusView(row.Context, m, msg, fg, muted)
							return
						}
						if msg.Submission != nil {
							paintPendingSubmission(row.Context, *msg.Submission, fg, muted)
							return
						}
						if msg.TurnDelivery != nil {
							TurnDeliveryView(row.Context, *msg.TurnDelivery, m, toolCardStyle(colors, fg, muted, border))
							if hasVisibleTurnDelivery(*msg.TurnDelivery, m) && messageIndex > 0 && msgs[messageIndex-1].EventType == "turn/end" {
								if target, ok := actionTargets[messageIndex-1]; ok {
									assistantMessageActions(row.Context, m, target, messageRoot, muted)
								} else {
									TurnUsageView(row.Context, m, msgs[messageIndex-1], muted)
								}
							}
							return
						}
						if msg.Workflow != nil {
							WorkflowRunView(row.Context, *msg.Workflow, m, toolCardStyle(colors, fg, muted, border))
							return
						}
						if msg.Kind == session.MessageKindSubmittedPlan {
							SubmittedPlanCardView(row.Context, msg, m.Snapshot.SelectedID, planpreview.Style{FG: fg, Muted: muted, Border: border, Field: tokens.Card, Accent: accent}, m.OnOpenPlanResource)
							return
						}
						// Electron turn/end strip: 「已完成，用时 …」 with the usage row
						// below it. The store writes elapsed milliseconds into Body.
						if msg.Role == "status" && msg.EventType == "turn/end" {
							if m.TurnContributions != nil {
								m.TurnContributions(row.Context, m.Snapshot, msg)
							}
							ScheduleTurnCardsView(row.Context, m, cards[msg.Seq])
							key := "turn-end:" + msg.ID
							open := isThinkingExpanded(m.ThinkingExpanded, key)
							detail := terminalReasonDetail(msg)
							if failure, ok := terminalFailure(msg); ok {
								paintTurnFailure(row.Context, failure, colors)
								TurnUsageView(row.Context, m, msg, muted)
								return
							}
							status := turnStatusRowStatus(msg)
							if status == statusDone {
								status = statusNone
							}
							hasTurnHeader := false
							if turn, _, ok := transcriptEventCoordinates(msg); ok {
								turnKey := fmt.Sprintf("transcript-turn:%s:%.0f", m.Snapshot.PlanHistoryBinding+":"+m.Snapshot.SelectedID, turn)
								_, hasTurnHeader = transcriptControls[turnKey]
							}
							if status == statusNone && detail == "" {
								if !hasTurnHeader {
									ui.Row(row.Context).FillWidth().MinWidth(0).MinHeight(24).AlignItems(ui.Center).Children(func() {
										ui.Text(row.Context, turnStatusLabel(msg)).FontSize(13).FixedLineHeight(24).TextColor(muted).SingleLine()
									})
								}
							} else {
								root := ui.Column(row.Context).FillWidth().MinWidth(0).Gap(design.Sp(0.5))
								root.Children(func() {
									paintDisclosureRow(row.Context, disclosureRow{
										Key:        key,
										Title:      turnStatusLabel(msg),
										TitleColor: muted,
										Status:     status,
										Expandable: detail != "",
										Open:       open,
										OnToggle:   func() { toggleThinkingExpanded(m.ThinkingExpanded, key) },
									}, disclosureStyle{FG: fg, Muted: muted, Hover: hover, Accent: accent, Size: 12})
									if open && detail != "" {
										ui.Column(row.Context).Key("turn-end-detail").Padding(0, 0, design.Sp(0.5), design.Sp(5.5)).
											Transition(ui.ElementTransition{Duration: widgets.DefaultDuration, Ease: widgets.DesignEase, Colors: true,
												Enter: &ui.Motion{Opacity: 0, Y: -4}, Exit: &ui.Motion{Opacity: 0, Y: -4}}).
											Children(func() {
												ui.Text(row.Context, detail).FontSize(12).TextColor(fg).Selectable()
											})
									}
								})
							}
							deferredToDelivery := messageIndex+1 < len(msgs) && msgs[messageIndex+1].TurnDelivery != nil && hasVisibleTurnDelivery(*msgs[messageIndex+1].TurnDelivery, m)
							if !deferredToDelivery {
								if target, ok := actionTargets[messageIndex]; ok {
									assistantMessageActions(row.Context, m, target, messageRoot, muted)
								} else {
									TurnUsageView(row.Context, m, msg, muted)
								}
							}
							return
						}
						// Electron chat: system failures as red banner; no role chips on user/assistant.
						if isSystem {
							text, code := splitTurnFailure(msg.Body)
							paintTurnFailure(row.Context, turnFailure{Message: text, Code: code}, colors)
							return
						}
						rowMeta := ui.Local(messageRoot, "row-meta", func() rowContentMemo { return rowContentMemo{} })
						rowMeta.update(msg)
						if rowMeta.hasPublication {
							VisualReplyView(row.Context, rowMeta.publication, m, fg, muted, border, field)
						}
						switch msg.Kind {
						case session.MessageKindCommand:
							CommandCardView(row.Context, msg, m, toolCardStyle(colors, fg, muted, border))
						case session.MessageKindTool:
							pluginRecommendationView(row.Context, m, msg)
							if whaleUIToolView(row.Context, m, msg) {
								break
							}
							tc := toolCardStyle(colors, fg, muted, border)
							ToolMessageView(row.Context, msg, tc, ToolImageGalleryOptions{
								ID: msg.ID, Cwd: m.Snapshot.SelectedCwd, Expanded: m.ThinkingExpanded, Inspector: inspectorChatNavigation(m),
								OnOpenURL:     m.OnOpenCitationURL,
								OnOpenFile:    m.OnOpenDeliverable,
								OnInspectCall: inspectCallHandler(m.OnInspectToolCall, msg.ID, msg.Seq),
								Todo:          todoBaselineForCall(todoBaselines, msg),
								TodoBaselines: todoBaselines,
								OnOpen: func(path string) {
									if m.OnOpenImageLightbox != nil {
										m.OnOpenImageLightbox(path)
									} else if m.ImageLightboxPath != nil {
										*m.ImageLightboxPath = path
									}
								},
							})
						case session.MessageKindDeliverables:
							// Unbound/legacy declarations remain readable without path-open authority.
							DeliverablesView(row.Context, msg, fg, muted, border, field, nil)
						case session.MessageKindCompaction:
							CompactionView(row.Context, msg, fg, muted, field)
						case session.MessageKindThinking:
							thSize := secondaryChatSize()
							cotBody := cotTranslationThinkingBody(m.CotTranslationStore, m.Snapshot.SelectedID, msg.ID, msg.Body, msg.Streaming, thSize)
							thSt := ThinkingStyle{
								Body:          cotBody,
								CustomActions: cotBody != nil,
								HidePreview:   m.Preferences.TranscriptView == "compact" && !msg.Streaming,
								Streaming:     msg.Streaming,
								FG:            fg,
								Muted:         muted,
								Border:        border,
								Field:         field,
								Size:          thSize,
								Accent:        accent,
								Hover:         hover,
							}
							ThinkingBlockView(row.Context, msg.ID, msg.Body, m.ThinkingExpanded, thSt)
						case session.MessageKindUnknown:
							ui.Text(row.Context, i18n.T(i18n.KeyChatUnknownContent)).TextColor(muted)
							ui.Text(row.Context, string(msg.ContentBlock)).TextColor(fg)
						default:
							body := msg.Body
							onOpenImage := func(ref string) {
								p := DisplayImagePath(ref)
								if p == "" {
									return
								}
								if m.OnOpenImageLightbox != nil {
									m.OnOpenImageLightbox(p)
								} else if m.ImageLightboxPath != nil {
									*m.ImageLightboxPath = p
								}
							}
							if msg.Role == "user" {
								userMessageView(row.Context, m, msg, colors, rowMeta.userRefs, rowMeta.userBody, onOpenImage)
								break
							}
							var openImage func(string)
							if m.OnOpenImageLightbox != nil || m.ImageLightboxPath != nil {
								openImage = onOpenImage
							}
							if msg.ImageRef != "" {
								ImageInlineView(row.Context, msg.ImageRef, fg, muted, openImage)
							}
							patch := rowMeta.patch
							if patch != "" {
								diff.View(row.Context, patch, diff.Style{
									FG:    fg,
									Add:   tokens.SuccessForeground,
									Del:   tokens.DestructiveForeground,
									Hunk:  accent,
									File:  muted,
									Muted: muted,
								})
							} else if body != "" {
								paintMarkdown := func(ctx *ui.Context) {
									md := transcriptMarkdownStyleFor(ctx, theme.CurrentPreferences().Chat.Size)
									md.Streaming = msg.Streaming
									md.OnOpenURL = m.OnOpenCitationURL
									md.RenderImage = func(ictx *ui.Context, ref, _ string) bool {
										ImageInlineView(ictx, ref, fg, muted, openImage)
										return true
									}
									// Tables size their columns from measured content and
									// only scroll once they no longer fit the message axis.
									if m.ContentWidth > 0 {
										md.AvailableWidth = m.ContentWidth
									}
									md.ResolveFile = projectedFileMentionResolver(m.Snapshot, msg)
									if md.ResolveFile != nil {
										md.ResolveRevision = projectedFileMentionRevision(m.Snapshot, msg)
									}
									md.OnOpenFile = m.OnOpenDeliverable
									md.OnSendCodeToTerminal = m.OnSendCodeBlockToTerminal
									md.OnSaveCodeBlock = m.OnSaveCodeBlock
									md.RenderFence = func(fctx *ui.Context, language, program string, offset int) bool {
										return openUIFence(fctx, m, msg, language, program, offset)
									}
									markdown.View(ctx, body, md)
								}
								if mdVer, ok := chatMarkdownMemoVersion(row.Context, m, msg, body); ok {
									ui.Column(row.Context.Key(chatContentMemoKey{id: msg.ID, seq: msg.Seq})).FillWidth().MinWidth(0).Memo(mdVer).Children(func() {
										paintMarkdown(row.Context)
									})
								} else {
									paintMarkdown(row.Context)
								}
							}
							if msg.Role == "assistant" {
								CitationsView(row.Context, rowMeta.citations, muted, accent, m.OnOpenCitationURL)
							}
						}
						if target, ok := actionTargets[messageIndex]; ok {
							assistantMessageActions(row.Context, m, target, messageRoot, muted)
						}
					})
				}
				transcriptRowContent(row.Context, m, paintMessage)
			})
		})
	})
	if m.Inspector != nil {
		inspectorChatRevealOverlay(c, m, colors)
	}
	chatFindHighlightOverlay(c, find)
	// FeedbackDialog's overlay is session-owned, outside the virtualized rows.
	// Scrolling the voted message away must not unmount its open modal.
	if m.FeedbackStore != nil {
		messageFeedbackDialog(c, m)
	}
	if m.ImageLightboxPath != nil && m.OnCloseImageLightbox != nil {
		ImageLightboxOverlay(c, *m.ImageLightboxPath, m.ThemeID, m.SystemDark, m.OnCloseImageLightbox)
	}
}

// StatusView belongs to the conversation shell as well as stand-alone chat
// surfaces: connection failures and action feedback must survive an empty body.
func StatusView(c *ui.Context, m Model) {
	tokens := design.For(c)
	muted := tokens.MutedForeground
	field := tokens.Muted
	border := tokens.Border
	ConnBannerView(c, theme.Colors{}, m.ConnectionBanner, muted, field, border, m.OnReconnect)
	CheckpointBannerView(c, theme.Colors{}, m.CheckpointBanner, muted, field, border, m.OnRetryCheckpoint)
	// Host bookkeeping strings (e.g. "workspace ready: <title>") are internal
	// state, not transcript copy; the shell shows user-facing status only.
	checkpointNotice := normalizeConversationNotice(m.CheckpointBanner)
	if action := displayableAction(m.Snapshot.LastAction); action != "" && action != checkpointNotice {
		ui.Text(c, action).FontSize(theme.InterfaceSize(11)).TextColor(muted).Padding(design.Sp(2), design.Sp(3), 0, design.Sp(3))
	} else if notice := conversationSessionNotice(m.Snapshot); notice != "" {
		ui.Text(c, notice).FontSize(theme.InterfaceSize(11)).TextColor(muted).Padding(design.Sp(2), design.Sp(3), 0, design.Sp(3))
	}
}

// internalActionPrefixes are Host-side bookkeeping phrases that must never be
// painted as conversation status.
var internalActionPrefixes = []string{
	"workspace ready:",
	"workspace ready",
	"session ready:",
	"session ready",
	"session created",
	"session deleted",
	"session archived",
	"session unarchived",
	"blank session",
	"agent preset selected",
	"prompt accepted",
	"goal created",
	"goal edited",
	"goal ",
	"creator task:",
	"feedback saved",
	"feedback:",
	"band ",
	"batch ",
	"llm:",
	"queue ",
	"session forked",
	"session pinned",
	"session renamed",
	"session reordered",
	"session unpinned",
	"prompt edited",
	"prompt sent",
	"cancel accepted",
	"cancel rejected",
	"interrupt accepted",
	"file uploaded",
	"skill created",
	"skill update",
	"skill updated:",
	"skill saved:",
	"skill installed",
	"skill invocation",
	"skill hub",
	"skill directory opened",
	"speech:",
	"speech catalog:",
	"speech configure:",
	"subagent prompt sent",
	"session feedback recorded",
	"goal action returned",
	"current host",
	"workspace path opened",
	"workspace selected:",
	"workspace renamed:",
	"current session model updated",
	"当前会话模型已更新",
}

// displayableAction drops internal status phrases and keeps user-facing ones.
func displayableAction(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range internalActionPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return ""
		}
	}
	return normalizeConversationNotice(trimmed)
}

// messageSpacing grades the vertical rhythm of one transcript row. The side
// gutter is the column's job; this only owns the block gap above and below, as
// the Original flow does (process rows 4, an answer 12, a turn header 16).
// The prev argument is the row's transcript predecessor, needed because the
// Original's step-process gap depends on the pair: a step title sits 12 DIP
// under a response, 4 under another process row and 16 under the turn control.
func messageSpacing(msg, prev session.Message) (top, bottom float32) {
	switch {
	case msg.Role == "user":
		return 16, 2
	case msg.Role == "status":
		return 16, 2
	case msg.Kind == session.MessageKindContext, msg.Kind == session.MessageKindCompaction:
		// Context snapshots and compaction rows read as quiet disclosure lines,
		// not as separate full-weight transcript entries; keep their rhythm tight.
		return 4, 0
	case msg.Kind == transcriptControlKind:
		if strings.HasPrefix(msg.ID, "transcript-group:") {
			// The group title's own 8 DIP bottom pad is inside the row; the
			// Original's step-process body starts its first member flush, so
			// the message-level bottom pad pays back the member's 6 DIP top pad.
			top = 12
			switch {
			case prev.Role == "assistant" && prev.Kind == session.MessageKindText:
				// A step after the response takes the response's 12 DIP
				// neighbour gap, so its own 4 DIP bottom pad is repaid here.
				top = 8
			case prev.Kind == session.MessageKindThinking || prev.Kind == session.MessageKindTool || strings.HasPrefix(prev.ID, "transcript-group:"):
				// Step rows sit 4 apart; members end flush with their step.
				top = 4
			}
			return top, -6
		}
		// TurnProcessNodeView rows sit in a 16 DIP flow gap on both sides.
		return 14, 4
	case msg.Kind == session.MessageKindThinking, msg.Kind == session.MessageKindTool:
		return 6, 0
	case msg.Role == "assistant" && msg.Kind == session.MessageKindText:
		return 12, 4
	default:
		return 12, 2
	}
}

func formatTurnStatus(elapsedMsBody string) string {
	ms, err := strconv.ParseFloat(strings.TrimSpace(elapsedMsBody), 64)
	if err != nil || ms <= 0 {
		return i18n.T(i18n.KeyChatTurnDone)
	}
	totalSec := int(ms/1000 + 0.5)
	if totalSec < 60 {
		return fmt.Sprintf(i18n.T(i18n.KeyChatTurnDoneSec), totalSec)
	}
	min := totalSec / 60
	sec := totalSec % 60
	if sec == 0 {
		return fmt.Sprintf(i18n.T(i18n.KeyChatTurnDoneMin), min)
	}
	return fmt.Sprintf(i18n.T(i18n.KeyChatTurnDoneMinSec), min, sec)
}

func showMessageEdit(msg session.Message) bool {
	return msg.Role == "user" && msg.Seq > 0 && msg.Kind == session.MessageKindText && !msg.Streaming
}

func showMessageCopy(msg session.Message) bool {
	if msg.Streaming || strings.TrimSpace(msg.Body) == "" {
		return false
	}
	return msg.Kind == session.MessageKindText && (msg.Role == "user" || msg.Role == "assistant")
}

func showMessageFeedback(msg session.Message) bool {
	return msg.Role == "assistant" && !msg.Streaming && msg.Kind != session.MessageKindTool
}

// inspectCallHandler binds one tool call to the message that carries it. The
// inspector selects log rows by chat message ID (or sequence), so the call ID
// alone would not be enough to open the right record. Nil keeps the card's
// inspect action hidden rather than offering a dead button.
func inspectCallHandler(inspect func(callID, messageID string, seq float64), messageID string, seq float64) func(string) {
	if inspect == nil {
		return nil
	}
	return func(callID string) {
		inspect(callID, messageID, seq)
	}
}

type transcriptControlState struct {
	key     string
	present bool
	val     bool
}

type transcriptViewMemoKey struct {
	projKey        session.ProjectionKey
	messages       int
	runs           int
	firstID        string
	lastID         string
	binding        string
	selectedID     string
	mode           string
	collapseTiming string
	locale         string
	expandedLen    int
	expandedXOR    uint64
	expandedSum    uint64
}

type transcriptTailMeta struct {
	valid              bool
	lastVisible        session.Message
	tailRowIdx         int
	controlIdx         int
	controlKey         string
	earlierRunningTool bool
}

type transcriptViewMemo struct {
	ready         bool
	prefixGen     uint64
	key           transcriptViewMemoKey
	msgs          []session.Message
	controls      map[string]transcriptControl
	actionTargets map[int]assistantActionTarget
	messageKeys   []transcriptMessageKey
	tail          transcriptTailMeta
	turnPrefix    transcriptTurnPrefixViewMemo
}

type turnPrefixChunk struct {
	start, end             int
	msgs                   []session.Message
	controls               map[string]transcriptControl
	controlStates          []transcriptControlState
	keys                   []transcriptMessageKey
	keySet                 map[transcriptMessageKey]struct{}
	localTargets           map[int]assistantActionTarget
	lastSeat               int
	lastSeatHadLatest      bool
	hasPostSeatUserOrReply bool
	startsWithUser         bool
	endsWithFlush          bool
	hasUserOrAssistant     bool
	copyableSources        map[string]struct{}
}

type transcriptTurnPrefixViewMemo struct {
	ready                   bool
	turnPrefixGen           uint64
	visPrefixLen            int
	key                     transcriptViewMemoKey
	prefixLastInput         float64
	chunks                  []turnPrefixChunk
	chunkMsgOffsets         []int
	chunkRebuilds           int
	chunkHits               int
	canSpliceKeys           bool
	canSpliceTargets        bool
	seenSources             map[string]struct{}
	lastTargetChunk         int
	globalLastSeat          int
	prefixMsgs              []session.Message
	prefixKeys              []transcriptMessageKey
	prefixKeySet            map[transcriptMessageKey]struct{}
	prefixControlStates     []transcriptControlState
	workingControls         map[string]transcriptControl
	lastTailControlKeys     []string
	actionTargetsLatest     map[int]assistantActionTarget
	actionTargetsHistorical map[int]assistantActionTarget
	msgsBuf                 []session.Message
	keysBuf                 []transcriptMessageKey
}

func (k transcriptViewMemoKey) sameExceptProjKey(o transcriptViewMemoKey) bool {
	k.projKey = session.ProjectionKey{}
	o.projKey = session.ProjectionKey{}
	return k == o
}

func (k transcriptViewMemoKey) samePrefixConfig(o transcriptViewMemoKey) bool {
	return k.runs == o.runs &&
		k.firstID == o.firstID &&
		k.binding == o.binding &&
		k.selectedID == o.selectedID &&
		k.mode == o.mode &&
		k.collapseTiming == o.collapseTiming &&
		k.locale == o.locale
}

func isTranscriptProjectionExpandedKey(k string) bool {
	return strings.HasPrefix(k, "transcript-turn:") || strings.HasPrefix(k, "transcript-group:")
}

func controlStatesMatch(states []transcriptControlState, exp map[string]bool) bool {
	for _, st := range states {
		val, ok := exp[st.key]
		if ok != st.present || (ok && val != st.val) {
			return false
		}
	}
	return true
}

func (tp *transcriptTurnPrefixViewMemo) controlsMatch(expanded *map[string]bool, key transcriptViewMemoKey) bool {
	if tp.key.expandedLen == key.expandedLen &&
		tp.key.expandedXOR == key.expandedXOR &&
		tp.key.expandedSum == key.expandedSum {
		return true
	}
	var exp map[string]bool
	if expanded != nil {
		exp = *expanded
	}
	if !controlStatesMatch(tp.prefixControlStates, exp) {
		return false
	}
	tp.key.expandedLen = key.expandedLen
	tp.key.expandedXOR = key.expandedXOR
	tp.key.expandedSum = key.expandedSum
	return true
}

func splitTurnPrefixSpans(visPrefix []session.Message) [][2]int {
	if len(visPrefix) == 0 {
		return nil
	}
	keys, _, known := transcriptMessageTurnKeys(visPrefix)
	turnSpan := map[float64][2]int{}
	for i := range visPrefix {
		if !known[i] {
			continue
		}
		k := keys[i]
		sp, ok := turnSpan[k]
		if !ok {
			turnSpan[k] = [2]int{i, i}
		} else {
			sp[1] = i
			turnSpan[k] = sp
		}
	}
	var rawSpans [][2]int
	for i := 0; i < len(visPrefix); {
		end := i + 1
		if known[i] {
			end = turnSpan[keys[i]][1] + 1
			for j := i + 1; j < end; j++ {
				if known[j] {
					if otherEnd := turnSpan[keys[j]][1] + 1; otherEnd > end {
						end = otherEnd
					}
				}
			}
		} else if visPrefix[i].Kind == session.MessageKindThinking || visPrefix[i].Kind == session.MessageKindTool {
			for end < len(visPrefix) && !known[end] && (visPrefix[end].Kind == session.MessageKindThinking || visPrefix[end].Kind == session.MessageKindTool) {
				end++
			}
		}
		rawSpans = append(rawSpans, [2]int{i, end})
		i = end
	}
	// Coalesce a standalone user prompt row into the turn immediately after it so
	// turn boundaries align cleanly for chunked action-target splicing.
	spans := make([][2]int, 0, len(rawSpans))
	for i := 0; i < len(rawSpans); i++ {
		sp := rawSpans[i]
		if sp[1]-sp[0] == 1 && !known[sp[0]] && visPrefix[sp[0]].Role == "user" && i+1 < len(rawSpans) {
			sp[1] = rawSpans[i+1][1]
			i++
		}
		spans = append(spans, sp)
	}
	return spans
}

func buildTurnPrefixChunk(spanMsgs []session.Message, start, end int, m Model, lastInput float64) turnPrefixChunk {
	msgs, controls := projectTranscriptWithLastInput(spanMsgs, m, true, lastInput)
	keys := transcriptMessageKeys(m, msgs)
	keySet := make(map[transcriptMessageKey]struct{}, len(keys))
	for _, k := range keys {
		k.Occurrence = 0
		keySet[k] = struct{}{}
	}
	var states []transcriptControlState
	if len(controls) > 0 {
		states = make([]transcriptControlState, 0, len(controls))
		var exp map[string]bool
		if m.ThinkingExpanded != nil {
			exp = *m.ThinkingExpanded
		}
		for ck := range controls {
			val, ok := exp[ck]
			states = append(states, transcriptControlState{
				key:     ck,
				present: ok,
				val:     val,
			})
		}
	}
	localTargets, lastSeat := assistantActionTargetsWithLastSeat(msgs)
	lastSeatHadLatest := false
	hasPostSeatUserOrReply := false
	if target, ok := localTargets[lastSeat]; ok {
		lastSeatHadLatest = target.latest
		if !target.latest {
			hasPostSeatUserOrReply = true
		}
		target.latest = false
		localTargets[lastSeat] = target
	}
	startsWithUser := len(msgs) > 0 && msgs[0].Role == "user"
	endsWithFlush := true
	hasPendingAssistant := false
	hasUserOrAssistant := false
	var copyableSources map[string]struct{}
	for _, msg := range msgs {
		if msg.Kind != session.MessageKindTurnDelivery && msg.TurnDelivery == nil && (msg.Role == "user" || msg.Role == "assistant") {
			hasUserOrAssistant = true
		}
		if msg.Role == "user" {
			hasPendingAssistant = false
		}
		if showMessageCopy(msg) && msg.SourceMessageID != "" {
			if copyableSources == nil {
				copyableSources = make(map[string]struct{}, 2)
			}
			copyableSources[msg.SourceMessageID] = struct{}{}
		}
		if msg.Role == "assistant" && showMessageCopy(msg) {
			hasPendingAssistant = true
		}
		if msg.EventType == "turn/end" {
			hasPendingAssistant = false
		}
	}
	endsWithFlush = !hasPendingAssistant

	return turnPrefixChunk{
		start:                  start,
		end:                    end,
		msgs:                   msgs,
		controls:               controls,
		controlStates:          states,
		keys:                   keys,
		keySet:                 keySet,
		localTargets:           localTargets,
		lastSeat:               lastSeat,
		lastSeatHadLatest:      lastSeatHadLatest,
		hasPostSeatUserOrReply: hasPostSeatUserOrReply,
		startsWithUser:         startsWithUser,
		endsWithFlush:          endsWithFlush,
		hasUserOrAssistant:     hasUserOrAssistant,
		copyableSources:        copyableSources,
	}
}

// spliceTurnPrefixTail updates tp in place when only the final chunk at
// len(tp.chunks)-1 was replaced (same chunk count) and prior prefix chunks
// remain unchanged. Returns false when a full splice is required (key or
// target collision, non-flush boundary, or missing incremental metadata).
func spliceTurnPrefixTail(tp *transcriptTurnPrefixViewMemo, oldTail turnPrefixChunk) bool {
	lastIdx := len(tp.chunks) - 1
	if lastIdx <= 0 || !tp.canSpliceKeys || !tp.canSpliceTargets || len(tp.chunkMsgOffsets) != len(tp.chunks) {
		return false
	}
	ch := &tp.chunks[lastIdx]
	prevChunk := &tp.chunks[lastIdx-1]
	if !prevChunk.endsWithFlush && !ch.startsWithUser {
		return false
	}
	// Verify no key collision between the new tail chunk and prior prefix chunks.
	// Remove oldTail keys first so self-overlap doesn't falsely trigger collision.
	for k := range oldTail.keySet {
		delete(tp.prefixKeySet, k)
	}
	for k := range ch.keySet {
		if _, dup := tp.prefixKeySet[k]; dup {
			// Restore and fall back to full splice.
			for ok := range oldTail.keySet {
				tp.prefixKeySet[ok] = struct{}{}
			}
			return false
		}
	}
	// Verify no copyableSource collision.
	for src := range oldTail.copyableSources {
		delete(tp.seenSources, src)
	}
	for src := range ch.copyableSources {
		if _, dup := tp.seenSources[src]; dup {
			for osrc := range oldTail.copyableSources {
				tp.seenSources[osrc] = struct{}{}
			}
			for ok := range oldTail.keySet {
				tp.prefixKeySet[ok] = struct{}{}
			}
			return false
		}
	}
	// Commit keySet and seenSources updates.
	for k := range ch.keySet {
		tp.prefixKeySet[k] = struct{}{}
	}
	for src := range ch.copyableSources {
		tp.seenSources[src] = struct{}{}
	}

	prefixOffset := tp.chunkMsgOffsets[lastIdx]
	totalMsgs := prefixOffset + len(ch.msgs)

	// Reuse tp.msgsBuf and tp.keysBuf backing arrays in place without copying [0:prefixOffset].
	if cap(tp.msgsBuf) < totalMsgs {
		next := make([]session.Message, totalMsgs, totalMsgs+32)
		copy(next, tp.msgsBuf[:prefixOffset])
		tp.msgsBuf = next
	} else {
		prevLen := len(tp.msgsBuf)
		tp.msgsBuf = tp.msgsBuf[:totalMsgs]
		if totalMsgs < prevLen {
			clear(tp.msgsBuf[totalMsgs:prevLen])
		}
	}
	copy(tp.msgsBuf[prefixOffset:], ch.msgs)
	tp.prefixMsgs = tp.msgsBuf[:totalMsgs:totalMsgs]

	if cap(tp.keysBuf) < totalMsgs {
		next := make([]transcriptMessageKey, totalMsgs, totalMsgs+32)
		copy(next, tp.keysBuf[:prefixOffset])
		tp.keysBuf = next
	} else {
		tp.keysBuf = tp.keysBuf[:totalMsgs]
	}
	copy(tp.keysBuf[prefixOffset:], ch.keys)
	tp.prefixKeys = tp.keysBuf[:totalMsgs:totalMsgs]

	// Update workingControls only for oldTail -> newTail.
	for _, k := range tp.lastTailControlKeys {
		delete(tp.workingControls, k)
	}
	tp.lastTailControlKeys = tp.lastTailControlKeys[:0]
	for k := range oldTail.controls {
		delete(tp.workingControls, k)
	}
	for k, v := range ch.controls {
		tp.workingControls[k] = v
	}

	// Update prefixControlStates tail slice in place.
	oldStatesLen := len(tp.prefixControlStates) - len(oldTail.controlStates)
	if oldStatesLen >= 0 {
		tp.prefixControlStates = append(tp.prefixControlStates[:oldStatesLen], ch.controlStates...)
	}

	// Update actionTargetsLatest / actionTargetsHistorical for tail chunk.
	if tp.actionTargetsLatest == nil {
		tp.actionTargetsLatest = make(map[int]assistantActionTarget, len(tp.chunks))
	}
	// Reset prior globalLastSeat if it was marked latest.
	if tp.globalLastSeat >= 0 {
		if t, ok := tp.actionTargetsLatest[tp.globalLastSeat]; ok && t.latest {
			t.latest = false
			tp.actionTargetsLatest[tp.globalLastSeat] = t
		}
	}
	for seat := range oldTail.localTargets {
		delete(tp.actionTargetsLatest, prefixOffset+seat)
	}
	for seat, target := range ch.localTargets {
		target.latest = false
		tp.actionTargetsLatest[prefixOffset+seat] = target
	}
	// Recompute lastTargetChunk & globalLastSeat (only inspect backwards from end).
	lastTargetChunk := -1
	globalLastSeat := -1
	for i := len(tp.chunks) - 1; i >= 0; i-- {
		if len(tp.chunks[i].localTargets) > 0 && tp.chunks[i].lastSeat >= 0 {
			lastTargetChunk = i
			globalLastSeat = tp.chunkMsgOffsets[i] + tp.chunks[i].lastSeat
			break
		}
	}
	tp.lastTargetChunk = lastTargetChunk
	tp.globalLastSeat = globalLastSeat

	var historicalTargets map[int]assistantActionTarget
	if lastTargetChunk >= 0 {
		lch := &tp.chunks[lastTargetChunk]
		isLatest := lch.lastSeatHadLatest
		if isLatest {
			for j := lastTargetChunk + 1; j < len(tp.chunks); j++ {
				if tp.chunks[j].hasUserOrAssistant {
					isLatest = false
					break
				}
			}
		}
		if isLatest {
			target := tp.actionTargetsLatest[globalLastSeat]
			target.latest = true
			tp.actionTargetsLatest[globalLastSeat] = target
			historicalTargets = make(map[int]assistantActionTarget, len(tp.actionTargetsLatest))
			for k, v := range tp.actionTargetsLatest {
				historicalTargets[k] = v
			}
			target.latest = false
			historicalTargets[globalLastSeat] = target
		} else {
			historicalTargets = tp.actionTargetsLatest
		}
	} else {
		historicalTargets = tp.actionTargetsLatest
	}
	tp.actionTargetsHistorical = historicalTargets
	return true
}

func spliceTurnPrefixChunks(tp *transcriptTurnPrefixViewMemo, m Model) {
	totalMsgs := 0
	totalControls := 0
	totalStates := 0
	canSpliceKeys := true
	seenKeys := make(map[transcriptMessageKey]struct{}, max(64, len(tp.prefixKeySet)))
	canSpliceTargets := true
	seenSources := make(map[string]struct{}, max(16, len(tp.seenSources)))

	for i := range tp.chunks {
		ch := &tp.chunks[i]
		totalMsgs += len(ch.msgs)
		totalControls += len(ch.controls)
		totalStates += len(ch.controlStates)
		if canSpliceKeys {
			for k := range ch.keySet {
				if _, dup := seenKeys[k]; dup {
					canSpliceKeys = false
					break
				}
				seenKeys[k] = struct{}{}
			}
		}
		if canSpliceTargets {
			if i > 0 && !tp.chunks[i-1].endsWithFlush && !ch.startsWithUser {
				canSpliceTargets = false
			}
			for src := range ch.copyableSources {
				if _, dup := seenSources[src]; dup {
					canSpliceTargets = false
					break
				}
				seenSources[src] = struct{}{}
			}
		}
	}

	// Allocate a fresh backing buffer for full prefix splices (preserving slice
	// identity for rebuild observers while sharing storage with msgsBuf/keysBuf
	// for subsequent O(tail) in-place tail updates).
	tp.msgsBuf = make([]session.Message, totalMsgs, totalMsgs+32)
	prefixMsgs := tp.msgsBuf[:totalMsgs:totalMsgs]

	controls := make(map[string]transcriptControl, totalControls)
	states := make([]transcriptControlState, 0, totalStates)
	var prefixKeys []transcriptMessageKey
	if canSpliceKeys {
		tp.keysBuf = make([]transcriptMessageKey, totalMsgs, totalMsgs+32)
		prefixKeys = tp.keysBuf[:totalMsgs:totalMsgs]
	}
	var latestTargets map[int]assistantActionTarget
	if canSpliceTargets {
		latestTargets = make(map[int]assistantActionTarget, len(tp.chunks))
	}
	if cap(tp.chunkMsgOffsets) < len(tp.chunks) {
		tp.chunkMsgOffsets = make([]int, len(tp.chunks))
	} else {
		tp.chunkMsgOffsets = tp.chunkMsgOffsets[:len(tp.chunks)]
	}

	offset := 0
	lastTargetChunk := -1
	globalLastSeat := -1
	for i := range tp.chunks {
		ch := &tp.chunks[i]
		tp.chunkMsgOffsets[i] = offset
		copy(prefixMsgs[offset:], ch.msgs)
		if canSpliceKeys {
			copy(prefixKeys[offset:], ch.keys)
		}
		for k, v := range ch.controls {
			controls[k] = v
		}
		states = append(states, ch.controlStates...)
		if canSpliceTargets && len(ch.localTargets) > 0 {
			for seat, target := range ch.localTargets {
				target.latest = false
				latestTargets[offset+seat] = target
			}
			if ch.lastSeat >= 0 {
				lastTargetChunk = i
				globalLastSeat = offset + ch.lastSeat
			}
		}
		offset += len(ch.msgs)
	}

	if !canSpliceKeys {
		prefixKeys = transcriptMessageKeys(m, prefixMsgs)
		if cap(tp.keysBuf) < len(prefixKeys) {
			tp.keysBuf = make([]transcriptMessageKey, len(prefixKeys), len(prefixKeys)+32)
		} else {
			tp.keysBuf = tp.keysBuf[:len(prefixKeys)]
		}
		copy(tp.keysBuf, prefixKeys)
		prefixKeys = tp.keysBuf[:len(prefixKeys):len(prefixKeys)]
	}

	var historicalTargets map[int]assistantActionTarget
	if !canSpliceTargets {
		latestTargets, historicalTargets = assistantActionTargetsForTurnPrefix(prefixMsgs)
	} else {
		if lastTargetChunk >= 0 {
			ch := &tp.chunks[lastTargetChunk]
			isLatest := ch.lastSeatHadLatest
			if isLatest {
				for j := lastTargetChunk + 1; j < len(tp.chunks); j++ {
					if tp.chunks[j].hasUserOrAssistant {
						isLatest = false
						break
					}
				}
			}
			if isLatest {
				target := latestTargets[globalLastSeat]
				target.latest = true
				latestTargets[globalLastSeat] = target
				historicalTargets = make(map[int]assistantActionTarget, len(latestTargets))
				for k, v := range latestTargets {
					historicalTargets[k] = v
				}
				target.latest = false
				historicalTargets[globalLastSeat] = target
			} else {
				historicalTargets = latestTargets
			}
		} else {
			historicalTargets = latestTargets
		}
	}

	prefixKeySet := seenKeys
	if !canSpliceKeys {
		prefixKeySet = make(map[transcriptMessageKey]struct{}, len(prefixKeys))
		for _, pk := range prefixKeys {
			pk.Occurrence = 0
			prefixKeySet[pk] = struct{}{}
		}
	}

	tp.canSpliceKeys = canSpliceKeys
	tp.canSpliceTargets = canSpliceTargets
	tp.seenSources = seenSources
	tp.lastTargetChunk = lastTargetChunk
	tp.globalLastSeat = globalLastSeat
	tp.prefixMsgs = prefixMsgs
	tp.prefixKeys = prefixKeys
	tp.prefixKeySet = prefixKeySet
	tp.prefixControlStates = states
	tp.workingControls = controls
	tp.lastTailControlKeys = tp.lastTailControlKeys[:0]
	tp.actionTargetsLatest = latestTargets
	tp.actionTargetsHistorical = historicalTargets
}

func sameStreamingToolMeta(prev, curr *session.ToolCallView) bool {
	if prev == nil || curr == nil {
		return prev == curr
	}
	return prev.CallID == curr.CallID &&
		prev.ParentCallID == curr.ParentCallID &&
		prev.RootCallID == curr.RootCallID &&
		prev.Name == curr.Name &&
		prev.State == curr.State &&
		prev.ParentIssue == curr.ParentIssue &&
		prev.Call == curr.Call &&
		prev.Result == curr.Result &&
		len(prev.Events) == 0 && len(curr.Events) == 0 &&
		len(prev.Children) == 0 && len(curr.Children) == 0
}

func canReuseStreamingTranscriptTail(prev, curr session.Message) bool {
	if !prev.Streaming || !curr.Streaming ||
		prev.Kind != curr.Kind ||
		prev.Role != curr.Role ||
		prev.Seq != 0 || curr.Seq != 0 ||
		len(prev.Raw) != 0 || len(curr.Raw) != 0 ||
		prev.TurnDelivery != nil || curr.TurnDelivery != nil ||
		prev.ID != curr.ID || prev.TurnSeq != curr.TurnSeq || prev.EventType != curr.EventType ||
		!sameProjectionNumber(prev.ConversationTurn, curr.ConversationTurn) ||
		!sameProjectionNumber(prev.ConversationStep, curr.ConversationStep) {
		return false
	}
	switch curr.Kind {
	case session.MessageKindText:
		return prev.Role == "assistant" && prev.Tool == nil && curr.Tool == nil
	case session.MessageKindThinking:
		return prev.Tool == nil && curr.Tool == nil
	case session.MessageKindTool:
		return prev.Body == curr.Body && sameStreamingToolMeta(prev.Tool, curr.Tool)
	default:
		return false
	}
}

func groupHasEarlierRunningTool(earlier []session.Message) bool {
	for _, msg := range earlier {
		if msg.Kind == session.MessageKindTool && msg.Tool != nil &&
			(msg.Tool.State == "running" || msg.Tool.State == "preparing") {
			return true
		}
	}
	return false
}

func computeTranscriptTailMeta(visible, msgs []session.Message, controls map[string]transcriptControl, m Model) transcriptTailMeta {
	if len(visible) == 0 || len(msgs) == 0 {
		return transcriptTailMeta{}
	}
	lastVis := visible[len(visible)-1]
	if !lastVis.Streaming || lastVis.Seq != 0 || len(lastVis.Raw) != 0 || lastVis.TurnDelivery != nil {
		return transcriptTailMeta{}
	}
	lastIdx := len(msgs) - 1
	switch lastVis.Kind {
	case session.MessageKindText:
		if lastVis.Role != "assistant" || lastVis.Tool != nil {
			return transcriptTailMeta{}
		}
		if msgs[lastIdx].Kind == session.MessageKindText && msgs[lastIdx].ID == lastVis.ID && msgs[lastIdx].Streaming {
			return transcriptTailMeta{
				valid:       true,
				lastVisible: lastVis,
				tailRowIdx:  lastIdx,
				controlIdx:  -1,
			}
		}
		return transcriptTailMeta{}
	case session.MessageKindThinking, session.MessageKindTool:
		if lastVis.Kind == session.MessageKindThinking && lastVis.Tool != nil {
			return transcriptTailMeta{}
		}
		mode := m.Preferences.TranscriptView
		if mode == "" {
			mode = "standard"
		}
		if mode != "verbose" {
			scope := m.Snapshot.PlanHistoryBinding + ":" + m.Snapshot.SelectedID
			expectedKey := fmt.Sprintf("transcript-group:%s:%s:%.0f", scope, lastVis.ID, lastVis.Seq)
			if ctrl, ok := controls[expectedKey]; ok && len(ctrl.members) > 0 && len(ctrl.members) <= len(visible) {
				if !ctrl.open && msgs[lastIdx].Kind == transcriptControlKind && msgs[lastIdx].ID == expectedKey {
					return transcriptTailMeta{
						valid:              true,
						lastVisible:        lastVis,
						tailRowIdx:         -1,
						controlIdx:         lastIdx,
						controlKey:         expectedKey,
						earlierRunningTool: groupHasEarlierRunningTool(visible[len(visible)-len(ctrl.members) : len(visible)-1]),
					}
				}
				controlIdx := lastIdx - len(ctrl.members)
				if ctrl.open && controlIdx >= 0 &&
					msgs[controlIdx].Kind == transcriptControlKind && msgs[controlIdx].ID == expectedKey &&
					msgs[lastIdx].Kind == lastVis.Kind && msgs[lastIdx].ID == lastVis.ID && msgs[lastIdx].Streaming {
					return transcriptTailMeta{
						valid:              true,
						lastVisible:        lastVis,
						tailRowIdx:         lastIdx,
						controlIdx:         controlIdx,
						controlKey:         expectedKey,
						earlierRunningTool: groupHasEarlierRunningTool(visible[len(visible)-len(ctrl.members) : len(visible)-1]),
					}
				}
			}
		}
		if msgs[lastIdx].Kind == lastVis.Kind && msgs[lastIdx].ID == lastVis.ID && msgs[lastIdx].Streaming {
			return transcriptTailMeta{
				valid:       true,
				lastVisible: lastVis,
				tailRowIdx:  lastIdx,
				controlIdx:  -1,
			}
		}
		return transcriptTailMeta{}
	default:
		return transcriptTailMeta{}
	}
}

func streamingProcessGroupLabel(curr session.Message, earlierRunningTool bool) (string, bool) {
	switch curr.Kind {
	case session.MessageKindThinking:
		if earlierRunningTool {
			return "", false
		}
		label := i18n.T(i18n.KeyChatProcessAnalyzing)
		if curr.Body != "" {
			label += " · " + thinkingPreview(curr.Body, 120)
		}
		return label, true
	case session.MessageKindTool:
		if curr.Tool == nil || (curr.Tool.State != "running" && curr.Tool.State != "preparing") {
			return "", false
		}
		kind, _ := ClassifyToolName(curr.Tool.Name)
		label := processCategory(kind, false)
		if detail := toolRunningDetail(curr.Tool.Name, curr.Tool.Arguments); detail != "" {
			label += " · " + detail
		}
		return label, true
	default:
		return "", false
	}
}

func makeTranscriptViewMemoKey(m Model) (transcriptViewMemoKey, bool) {
	projKey := m.Snapshot.HistoryProjectionKey()
	if !projKey.Valid() {
		return transcriptViewMemoKey{}, false
	}
	var firstID, lastID string
	msgCount := m.Snapshot.MessageCount()
	if msgCount > 0 {
		firstID = m.Snapshot.MessageAt(0).ID
		lastID = m.Snapshot.MessageAt(msgCount - 1).ID
	}
	var expLen int
	var expXOR, expSum uint64
	if m.ThinkingExpanded != nil && *m.ThinkingExpanded != nil {
		for k, v := range *m.ThinkingExpanded {
			if !isTranscriptProjectionExpandedKey(k) {
				continue
			}
			expLen++
			h := uint64(14695981039346656037)
			for i := 0; i < len(k); i++ {
				h ^= uint64(k[i])
				h *= 1099511628211
			}
			if v {
				h ^= 1
			} else {
				h ^= 2
			}
			h *= 1099511628211
			expXOR ^= h
			expSum += h
		}
	}
	return transcriptViewMemoKey{
		projKey:        projKey,
		messages:       msgCount,
		runs:           len(m.Snapshot.WorkflowRuns),
		firstID:        firstID,
		lastID:         lastID,
		binding:        m.Snapshot.PlanHistoryBinding,
		selectedID:     m.Snapshot.SelectedID,
		mode:           m.Preferences.TranscriptView,
		collapseTiming: m.Preferences.CollapseTiming,
		locale:         i18n.Locale(),
		expandedLen:    expLen,
		expandedXOR:    expXOR,
		expandedSum:    expSum,
	}, true
}

// resolve returns the rows to draw. The slices belong to the memo: while a reply
// streams, the last row is replaced in place on the next revision, so they are
// read within the pass on the UI thread and copied before any goroutine gets them.
func (memo *transcriptViewMemo) resolve(m Model) ([]session.Message, map[string]transcriptControl, map[int]assistantActionTarget, []transcriptMessageKey) {
	key, cacheable := makeTranscriptViewMemoKey(m)
	if cacheable && memo.ready && memo.key == key {
		return memo.msgs, memo.controls, memo.actionTargets, memo.messageKeys
	}
	visible := visibleProjectedMessages(m.Snapshot)
	prefixGen := chatProjectionOf(m.Snapshot).revisionPrefixGen(m.Snapshot)
	if cacheable && memo.ready && prefixGen > 0 && memo.prefixGen == prefixGen &&
		key.sameExceptProjKey(memo.key) && len(visible) > 0 && memo.tail.valid &&
		canReuseStreamingTranscriptTail(memo.tail.lastVisible, visible[len(visible)-1]) {
		curr := visible[len(visible)-1]
		if memo.tail.tailRowIdx >= 0 && memo.tail.tailRowIdx < len(memo.msgs) {
			memo.msgs[memo.tail.tailRowIdx] = curr
		}
		if memo.tail.controlIdx >= 0 && memo.tail.controlIdx < len(memo.msgs) && memo.tail.controlKey != "" {
			if ctrl, ok := memo.controls[memo.tail.controlKey]; ok && ctrl.running {
				mode := m.Preferences.TranscriptView
				if mode == "" {
					mode = "standard"
				}
				if mode == "standard" {
					if label, ok := streamingProcessGroupLabel(curr, memo.tail.earlierRunningTool); ok {
						ctrl.label = label
						memo.controls[memo.tail.controlKey] = ctrl
						memo.msgs[memo.tail.controlIdx].Body = label
					}
				}
			}
		}
		memo.tail.lastVisible = curr
		memo.key = key
		return memo.msgs, memo.controls, memo.actionTargets, memo.messageKeys
	}
	turnPrefixGen, visPrefixLen := chatProjectionOf(m.Snapshot).revisionTurnPrefix(m.Snapshot)
	if cacheable && turnPrefixGen > 0 && visPrefixLen > 0 && visPrefixLen <= len(visible) &&
		visible[visPrefixLen-1].Kind != session.MessageKindThinking &&
		visible[visPrefixLen-1].Kind != session.MessageKindTool {
		tp := &memo.turnPrefix
		visPrefix := visible[:visPrefixLen]
		if !tp.ready || tp.turnPrefixGen != turnPrefixGen || tp.visPrefixLen != visPrefixLen || !key.samePrefixConfig(tp.key) {
			lastInput := float64(0)
			for _, msg := range visPrefix {
				if msg.Role == "user" && msg.Kind == session.MessageKindText {
					lastInput = max(lastInput, msg.Seq)
				}
			}
			spans := splitTurnPrefixSpans(visPrefix)
			chunks := make([]turnPrefixChunk, len(spans))
			for idx, sp := range spans {
				chunks[idx] = buildTurnPrefixChunk(visPrefix[sp[0]:sp[1]], sp[0], sp[1], m, lastInput)
			}
			tp.ready = true
			tp.turnPrefixGen = turnPrefixGen
			tp.visPrefixLen = visPrefixLen
			tp.key = key
			tp.prefixLastInput = lastInput
			tp.chunks = chunks
			tp.chunkRebuilds += len(spans)
			spliceTurnPrefixChunks(tp, m)
		} else if !tp.controlsMatch(m.ThinkingExpanded, key) {
			var exp map[string]bool
			if m.ThinkingExpanded != nil {
				exp = *m.ThinkingExpanded
			}
			dirty := 0
			dirtyIdx := -1
			var oldTail turnPrefixChunk
			for idx := range tp.chunks {
				ch := &tp.chunks[idx]
				if controlStatesMatch(ch.controlStates, exp) {
					tp.chunkHits++
					continue
				}
				if idx == len(tp.chunks)-1 {
					oldTail = *ch
				}
				tp.chunks[idx] = buildTurnPrefixChunk(visPrefix[ch.start:ch.end], ch.start, ch.end, m, tp.prefixLastInput)
				dirty++
				dirtyIdx = idx
			}
			tp.chunkRebuilds += dirty
			tp.key = key
			if dirty == 1 && dirtyIdx == len(tp.chunks)-1 {
				if !spliceTurnPrefixTail(tp, oldTail) {
					spliceTurnPrefixChunks(tp, m)
				}
			} else {
				spliceTurnPrefixChunks(tp, m)
			}
		} else {
			tp.chunkHits += len(tp.chunks)
		}
		for _, k := range tp.lastTailControlKeys {
			delete(tp.workingControls, k)
		}
		tp.lastTailControlKeys = tp.lastTailControlKeys[:0]

		visTail := visible[visPrefixLen:]
		tailMsgs, tailControls := projectTranscript(visTail, m)
		for k, v := range tailControls {
			if _, inPrefix := tp.workingControls[k]; inPrefix {
				continue
			}
			tp.workingControls[k] = v
			tp.lastTailControlKeys = append(tp.lastTailControlKeys, k)
		}

		prevMsgsLen := len(tp.msgsBuf)
		needMsgs := len(tp.prefixMsgs) + len(tailMsgs)
		if cap(tp.msgsBuf) < needMsgs {
			tp.msgsBuf = make([]session.Message, needMsgs, needMsgs+32)
			copy(tp.msgsBuf, tp.prefixMsgs)
		} else if needMsgs < prevMsgsLen {
			clear(tp.msgsBuf[needMsgs:prevMsgsLen])
		}
		tp.msgsBuf = tp.msgsBuf[:needMsgs]
		copy(tp.msgsBuf[len(tp.prefixMsgs):], tailMsgs)

		targets := combineTurnPrefixActionTargets(
			tp.actionTargetsLatest,
			tp.actionTargetsHistorical,
			len(tp.prefixMsgs),
			tailMsgs,
		)

		tailKeys := transcriptMessageKeys(m, tailMsgs)
		keyCollision := false
		for _, tk := range tailKeys {
			probe := tk
			probe.Occurrence = 0
			if _, exists := tp.prefixKeySet[probe]; exists {
				keyCollision = true
				break
			}
		}
		var keys []transcriptMessageKey
		if keyCollision {
			keys = transcriptMessageKeys(m, tp.msgsBuf)
		} else {
			needKeys := len(tp.prefixKeys) + len(tailKeys)
			if cap(tp.keysBuf) < needKeys {
				tp.keysBuf = make([]transcriptMessageKey, needKeys, needKeys+32)
				copy(tp.keysBuf, tp.prefixKeys)
			}
			tp.keysBuf = tp.keysBuf[:needKeys]
			copy(tp.keysBuf[len(tp.prefixKeys):], tailKeys)
			keys = tp.keysBuf
		}

		memo.ready = true
		memo.prefixGen = prefixGen
		memo.key = key
		memo.msgs = tp.msgsBuf
		memo.controls = tp.workingControls
		memo.actionTargets = targets
		memo.messageKeys = keys
		memo.tail = computeTranscriptTailMeta(visible, memo.msgs, memo.controls, m)
		return memo.msgs, memo.controls, memo.actionTargets, memo.messageKeys
	}
	msgs, controls := projectTranscript(visible, m)
	targets := assistantActionTargets(msgs)
	keys := transcriptMessageKeys(m, msgs)
	if cacheable {
		*memo = transcriptViewMemo{
			ready:         true,
			prefixGen:     prefixGen,
			key:           key,
			msgs:          msgs,
			controls:      controls,
			actionTargets: targets,
			messageKeys:   keys,
			tail:          computeTranscriptTailMeta(visible, msgs, controls, m),
		}
	}
	return msgs, controls, targets, keys
}

type rowContentMemo struct {
	ready          bool
	id             string
	seq            float64
	role           string
	kind           session.MessageKind
	streaming      bool
	body           string
	raw            []byte
	hasWeb         bool
	webURLs        int
	publication    session.VisualReplyPublication
	hasPublication bool
	userRefs       []string
	userBody       string
	patch          string
	citations      []Citation
}

func (memo *rowContentMemo) matches(msg session.Message) bool {
	if !memo.ready || memo.id != msg.ID || memo.seq != msg.Seq || memo.role != msg.Role ||
		memo.kind != msg.Kind || memo.streaming != msg.Streaming || memo.body != msg.Body {
		return false
	}
	hasWeb := msg.Web != nil
	webURLs := 0
	if hasWeb {
		webURLs = len(msg.Web.Sources)
		if msg.Web.URL != "" {
			webURLs++
		}
	}
	if memo.hasWeb != hasWeb || memo.webURLs != webURLs {
		return false
	}
	if len(memo.raw) != len(msg.Raw) {
		return false
	}
	if len(memo.raw) > 0 && &memo.raw[0] != &msg.Raw[0] && !bytes.Equal(memo.raw, msg.Raw) {
		return false
	}
	return true
}

func (memo *rowContentMemo) update(msg session.Message) {
	if memo.matches(msg) {
		return
	}
	pub, hasPub := session.PublishedVisualReply(msg.Raw)
	var userRefs []string
	var userBody, patch string
	var citations []Citation
	switch msg.Kind {
	case session.MessageKindCommand, session.MessageKindTool, session.MessageKindDeliverables,
		session.MessageKindCompaction, session.MessageKindThinking, session.MessageKindUnknown:
	default:
		if msg.Role == "user" {
			userRefs, userBody = userMessageParts(msg.Body)
		} else {
			patch = diff.ExtractPatchText(msg.Body)
			if msg.Role == "assistant" {
				citations = CitationsForMessage(msg)
			}
		}
	}
	hasWeb := msg.Web != nil
	webURLs := 0
	if hasWeb {
		webURLs = len(msg.Web.Sources)
		if msg.Web.URL != "" {
			webURLs++
		}
	}
	*memo = rowContentMemo{
		ready:          true,
		id:             msg.ID,
		seq:            msg.Seq,
		role:           msg.Role,
		kind:           msg.Kind,
		streaming:      msg.Streaming,
		body:           msg.Body,
		raw:            msg.Raw,
		hasWeb:         hasWeb,
		webURLs:        webURLs,
		publication:    pub,
		hasPublication: hasPub,
		userRefs:       userRefs,
		userBody:       userBody,
		patch:          patch,
		citations:      citations,
	}
}
