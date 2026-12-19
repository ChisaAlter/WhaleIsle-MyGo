package main

// Captain work-items pane glue: translates internal/desktop/captain plus the
// dshbot roster into the pure view snapshot of internal/ui/captain, and
// forwards the pane's owner mutations to the assistant service's serialized
// write path. Layering note: the translation lives here because internal/ui
// must not import internal/desktop (archguard) and internal/app must not
// import internal/ui beyond i18n — cmd is the only layer that sees both.

import (
	"strings"
	"time"

	"github.com/egoist/mygo"

	assistantctl "whaleisle/internal/app/assistant"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/captain"
	dshbotstore "whaleisle/internal/store/dshbot"
	captainui "whaleisle/internal/ui/captain"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/sidebar"
)

// openCaptainPane selects one roster bot in the Captain pane and opens the
// right dock on it. An empty botID keeps the current selection.
func (s *mainState) openCaptainPane(win *mygo.Window, botID string) {
	s.mu.Lock()
	if botID != "" {
		s.captainBotID = botID
		if s.captainUI != nil {
			s.captainUI.OpenUID = ""
		}
	}
	s.filesPaneOpen = true
	s.rightPaneTab = "captain"
	s.mu.Unlock()
	if win != nil {
		win.Update(func() {})
	}
}

// captainPaneBotID returns the currently selected bot id.
func (s *mainState) captainPaneBotID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captainBotID
}

// captainInvalidate repaints when the service's mutation epoch moved behind
// the UI's back (Host bridge writes); it converges because the frame after
// the update observes the same version.
func (s *mainState) captainInvalidate(win *mygo.Window, service *captain.Service) {
	if service == nil || win == nil {
		return
	}
	version := service.Version()
	s.mu.Lock()
	seen := s.captainVersionSeen
	if version != seen {
		s.captainVersionSeen = version
	}
	s.mu.Unlock()
	if version != seen {
		win.Update(func() {})
	}
}

// buildCaptainModel assembles the pane model for one frame. The snapshot is
// rebuilt unconditionally: the service reads are in-memory copies and the
// item counts are small.
func (s *mainState) buildCaptainModel(win *mygo.Window, asstSvc *assistantctl.Service, themeID string, systemDark bool) *captainui.Model {
	s.mu.Lock()
	cfgStore := s.cfgStore
	s.mu.Unlock()
	if !captainSurfaceAvailable(asstSvc, cfgStore) {
		return nil
	}
	service := asstSvc.CaptainService()
	s.mu.Lock()
	st := s.captainUI
	if st == nil {
		st = &captainui.State{}
		s.captainUI = st
	}
	selectedBot := s.captainBotID
	s.mu.Unlock()

	invalidate := func() {
		if win != nil {
			win.Update(func() {})
		}
	}
	writeState := asstSvc.CaptainWriteState()
	m := &captainui.Model{
		State:            st,
		Now:              time.Now().UnixMilli(),
		ThemeID:          themeID,
		SystemDark:       systemDark,
		WriteBusy:        writeState.Busy,
		WriteError:       writeState.Error,
		RevisionConflict: writeState.Conflict,
		OnClose: func() {
			s.mu.Lock()
			if s.rightPaneTab == "captain" {
				s.rightPaneTab = "files"
			}
			s.mu.Unlock()
			invalidate()
		},
		OnAccept: func(uid string, revision int) {
			asstSvc.ApplyCaptainOwner(assistantctl.CaptainAcceptCommand(uid, revision), invalidate)
		},
		OnSnooze: func(uid string, revision int, until int64) {
			asstSvc.ApplyCaptainOwner(assistantctl.CaptainSnoozeCommand(uid, revision, until), invalidate)
		},
		OnReassign: func(uid string, revision int, toBotID string) {
			asstSvc.ApplyCaptainOwner(assistantctl.CaptainReassignCommand(uid, revision, toBotID), invalidate)
		},
		OnCancel: func(uid string, revision int, reason string) {
			asstSvc.ApplyCaptainOwner(assistantctl.CaptainCancelCommand(uid, revision, reason), invalidate)
		},
		OnPlanApprove: func(uid string) {
			asstSvc.DecideRoomPlanForItem(uid, true, "", invalidate)
		},
		OnPlanReject: func(uid string, reason string) {
			asstSvc.DecideRoomPlanForItem(uid, false, reason, invalidate)
		},
		OnComment: func(uid string, revision int, text string) {
			asstSvc.ApplyCaptainOwner(assistantctl.CaptainCommentCommand(uid, revision, text), invalidate)
		},
		OnWorkMerge: func(dispatchID, expectedTargetOid, expectedTreeOid string) {
			asstSvc.MergeCaptainWork(dispatchID, expectedTargetOid, expectedTreeOid, invalidate)
		},
		OnWorkDiscard: func(dispatchID string) {
			asstSvc.DiscardCaptainWork(dispatchID, invalidate)
		},
		OnWorkStop: func(dispatchID string) {
			asstSvc.StopCaptainWork(dispatchID, invalidate)
		},
		OnWorkRefresh: func(dispatchID string) {
			asstSvc.RefreshCaptainWorkInspection(dispatchID, invalidate)
		},
		OnOpenSession: func(sessionID string) {
			s.mu.Lock()
			sessions := s.sessions
			s.mu.Unlock()
			if sessions != nil {
				sessions.Select(sessionID)
			}
		},
	}
	snap := captainui.Snapshot{}
	if service != nil {
		snap.Loaded = true
		s.captainInvalidate(win, service)
	}
	rosterData := s.captainRosterData(asstSvc)
	snap.Bots = rosterData.bots
	if selectedBot == "" && len(rosterData.bots) > 0 {
		selectedBot = rosterData.bots[0].ID
		s.mu.Lock()
		if s.captainBotID == "" {
			s.captainBotID = selectedBot
		}
		s.mu.Unlock()
	}
	for i := range rosterData.bots {
		if rosterData.bots[i].ID == selectedBot {
			bot := rosterData.bots[i]
			snap.Bot = &bot
		}
	}
	if snap.Bot != nil {
		itemsData := s.captainItemsData(asstSvc, snap.Bot.ID, st.OpenUID, st.OpenDispatch)
		snap.Items = itemsData.items
		snap.Detail = itemsData.detail
		snap.Executions = itemsData.executions
		snap.ExecDetail = itemsData.execDetail
		snap.Decisions = itemsData.decisions
	}
	if st.OpenUID != "" && snap.Detail == nil {
		// The open item disappeared (bridge cancellation); close the detail
		// rather than pinning an error.
		st.OpenUID = ""
	}
	if st.OpenDispatch != "" && snap.ExecDetail == nil {
		st.OpenDispatch = ""
		st.DiscardOpen = false
	}
	if snap.ExecDetail != nil {
		// The inspection is cached per service mutation epoch inside the
		// assistant service; this frame call is a cache hit after the first
		// fetch and a no-op while one is in flight.
		ins := asstSvc.CaptainWorkInspection(snap.ExecDetail.Execution.DispatchID, invalidate)
		if ins.Inspection != nil {
			snap.ExecDetail.Inspection = captainui.Inspection{
				TargetOid:     ins.Inspection.TargetOid,
				TargetBranch:  ins.Inspection.TargetBranch,
				TreeOid:       ins.Inspection.TreeOid,
				RepoClean:     ins.Inspection.RepoClean,
				WorktreeDirty: ins.Inspection.WorktreeDirty,
				AlreadyMerged: ins.Inspection.AlreadyMerged,
			}
		}
		snap.ExecDetail.Inspection.Loading = ins.Loading
		snap.ExecDetail.Inspection.Error = ins.Error
		if result := asstSvc.CaptainWorkActionResult(); result.DispatchID == snap.ExecDetail.Execution.DispatchID && result.Kind != "" {
			snap.ExecDetail.ActionError = result.Error
			snap.ExecDetail.ActionCode = result.ErrorCode
			if result.MergeOutcome != nil {
				snap.ExecDetail.ConflictFiles = result.MergeOutcome.ConflictFiles
				if result.MergeOutcome.Merged && !result.MergeOutcome.ItemAccepted && result.MergeOutcome.AcceptBlockedReason != "" {
					snap.ExecDetail.MergeNote = result.MergeOutcome.AcceptBlockedReason
				}
			}
		}
	}
	m.Snapshot = snap
	return m
}

// captainRosterKey identifies the bot-independent derivation (roster rows
// plus needs_you counts); captainItemsKey the bot-dependent one (item list
// and open detail). Splitting them keeps a bot switch from re-walking the
// roster and a roster sync from re-walking items.
type captainRosterKey struct {
	service   *captain.Service
	roster    *dshbotstore.Store
	version   uint64
	rosterRev uint64
}

type captainItemsKey struct {
	service      *captain.Service
	version      uint64
	bot          string
	openUID      string
	openDispatch string
}

// captainRosterDerived is the bot-independent half of the pane snapshot.
type captainRosterDerived struct {
	bots      []captainui.Bot
	teammates []sidebar.Teammate
}

// captainItemsDerived is the bot-dependent half: items for one bot and the
// open detail.
type captainItemsDerived struct {
	items      []captainui.Item
	detail     *captainui.Detail
	executions []captainui.Execution
	execDetail *captainui.ExecDetail
	decisions  []captainui.Decision
}

// captainRosterData assembles the roster bots with their needs_you counts,
// cached by (service, service version, roster, roster revision): unchanged
// frames reread the cached slices instead of walking service.List and the
// roster again. The roster read goes through the shared published version,
// never a fresh copy.
func (s *mainState) captainRosterData(asstSvc *assistantctl.Service) captainRosterDerived {
	service := asstSvc.CaptainService()
	roster := asstSvc.DshbotRoster()
	key := captainRosterKey{service: service, roster: roster}
	if service != nil {
		key.version = service.Version()
	}
	var rows []dshbotstore.Row
	if roster != nil {
		if pub := roster.Published(); pub != nil {
			key.rosterRev = pub.Rev
			rows = pub.Value.Rows
		}
	}
	s.mu.Lock()
	if s.captainRosterCacheValid && s.captainRosterCacheKey == key {
		cached := s.captainRosterCache
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	var out captainRosterDerived
	needsCount := map[string]int{}
	if service != nil {
		page := service.List(captain.ListFilter{Status: captain.StatusNeedsYou, Limit: captain.LimitListPageMax})
		for _, it := range page.Items {
			needsCount[it.OwnerBotID]++
		}
	}
	for _, row := range rows {
		if row.Kind != "bot" {
			continue
		}
		bot := captainui.Bot{
			ID: row.ID, Name: firstCaptainNonEmpty(row.Name, row.DisplayLabel, row.ID),
			Title: row.Title, SessionID: row.SessionID, Detail: row.Detail,
			NeedsYou: needsCount[row.ID],
		}
		out.bots = append(out.bots, bot)
		if !row.Hidden {
			out.teammates = append(out.teammates, sidebar.Teammate{
				BotID:     row.ID,
				SessionID: row.SessionID,
				Name:      bot.Name,
				Title:     row.Title,
				NeedsYou:  bot.NeedsYou,
			})
		}
	}

	s.mu.Lock()
	s.captainRosterCacheKey = key
	s.captainRosterCache = out
	s.captainRosterCacheValid = true
	s.captainCacheBuilds++
	s.mu.Unlock()
	return out
}

// captainItemsData assembles the item list for one bot plus the open detail,
// cached by (service, service version, bot, open uid).
func (s *mainState) captainItemsData(asstSvc *assistantctl.Service, botID, openUID, openDispatch string) captainItemsDerived {
	service := asstSvc.CaptainService()
	key := captainItemsKey{service: service, bot: botID, openUID: openUID, openDispatch: openDispatch}
	if service != nil {
		key.version = service.Version()
	}
	s.mu.Lock()
	if s.captainItemsCacheValid && s.captainItemsCacheKey == key {
		cached := s.captainItemsCache
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	var out captainItemsDerived
	if service != nil && botID != "" {
		page := service.List(captain.ListFilter{BotID: botID, Limit: captain.LimitListPageMax})
		out.items = make([]captainui.Item, 0, len(page.Items))
		for _, it := range page.Items {
			out.items = append(out.items, captainItemView(service, it))
		}
		if openUID != "" {
			if show, err := service.ShowItem(openUID, ""); err == nil {
				detail := &captainui.Detail{Item: captainItemView(service, show.Item)}
				for _, ev := range show.Events {
					detail.Events = append(detail.Events, captainEventView(ev))
				}
				out.detail = detail
			}
		}
		// Executions of this bot, newest first, with their item numbers
		// resolved through the already-loaded item list.
		numbers := map[string]int{}
		for _, it := range out.items {
			numbers[it.UID] = it.Number
		}
		work := service.ListWork(botID, false)
		for i := len(work) - 1; i >= 0; i-- {
			view := captainExecutionView(work[i], numbers)
			out.executions = append(out.executions, view)
		}
		for _, row := range service.ListDecisions(botID, "", 6) {
			out.decisions = append(out.decisions, captainui.Decision{
				Actor:      row.Actor,
				Decision:   row.Decision,
				Evidence:   row.Evidence,
				Notes:      row.Notes,
				ItemNumber: numbers[row.ItemUID],
				At:         row.Ts,
			})
		}
		if openDispatch != "" {
			if x, err := service.GetWork(openDispatch); err == nil {
				out.execDetail = &captainui.ExecDetail{Execution: captainExecutionView(x, numbers)}
			}
		}
	}

	s.mu.Lock()
	s.captainItemsCacheKey = key
	s.captainItemsCache = out
	s.captainItemsCacheValid = true
	s.captainCacheBuilds++
	s.mu.Unlock()
	return out
}

func firstCaptainNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// captainItemView projects one domain item; unresolved questions are read
// back out of the question event's ask payload.
func captainItemView(service *captain.Service, it captain.Item) captainui.Item {
	out := captainui.Item{
		UID: it.UID, Number: it.Number, Title: it.Title, Description: it.Description,
		DoneMeans: it.DoneMeans, Status: it.Status, OwnerBotID: it.OwnerBotID,
		AssigneeKind: it.AssigneeKind, WaitNote: it.WaitNote, CloseNote: it.CloseNote,
		WaitUntil: it.WaitUntil, SnoozedUntil: it.SnoozedUntil, Revision: it.Revision,
		CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt, ClosedAt: it.ClosedAt,
		Prerequisites: append([]string(nil), it.Prerequisites...),
	}
	for _, link := range it.Links {
		out.Links = append(out.Links, captainui.Link{Kind: link.Kind, Ref: link.Ref})
	}
	if it.Status == captain.StatusNeedsYou && it.QuestionEvent != 0 {
		if show, err := service.ShowItem(it.UID, ""); err == nil {
			for _, ev := range show.Events {
				if ev.ID == it.QuestionEvent {
					if ask, ok := ev.Data["ask"].(*captain.Ask); ok && ask != nil && len(ask.Questions) > 0 {
						view := &captainui.Ask{Prompt: ask.Questions[0].Prompt}
						for _, opt := range ask.Questions[0].Options {
							view.Options = append(view.Options, captainui.AskOption{Label: opt.Label, Detail: opt.Detail})
						}
						out.Ask = view
					}
				}
			}
		}
	}
	for _, prereq := range it.Prerequisites {
		if other, err := service.Get(prereq); err == nil && captain.IsOpenStatus(other.Status) {
			out.OpenPrerequisites = append(out.OpenPrerequisites, "#"+itoaCaptain(other.Number)+" "+other.Title)
		}
	}
	return out
}

func itoaCaptain(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// captainEventView flattens one domain event into the timeline's display
// text with the ui/captain catalog vocabulary.
func captainEventView(ev captain.Event) captainui.Event {
	out := captainui.Event{Kind: ev.Kind, Actor: ev.Actor.Kind, At: ev.CreatedAt}
	str := func(key string) string {
		if v, ok := ev.Data[key].(string); ok {
			return v
		}
		return ""
	}
	num := func(key string) int64 {
		switch v := ev.Data[key].(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case int:
			return int64(v)
		}
		return 0
	}
	statusLabel := func(status string) string {
		return i18n.T("captain.status." + status)
	}
	switch ev.Kind {
	case captain.EventMade:
		out.Text = i18n.T("captain.event.made")
	case captain.EventEdited:
		out.Text = i18n.T("captain.event.edited")
	case captain.EventStatus:
		to := firstCaptainNonEmpty(str("to"), str("status"))
		out.Text = strings.NewReplacer("{status}", statusLabel(to)).Replace(i18n.T("captain.event.status"))
		if to == captain.StatusCanceled {
			if reason := str("reason"); reason != "" {
				out.Text = strings.NewReplacer("{text}", reason).Replace(i18n.T("captain.event.canceled"))
			}
		}
	case captain.EventCommented:
		out.Text = str("text")
		if out.Text == "" {
			if ask, ok := ev.Data["ask"].(*captain.Ask); ok && ask != nil && len(ask.Questions) > 0 {
				out.Text = ask.Questions[0].Prompt
			}
		}
	case captain.EventLinked:
		out.Text = i18n.T("captain.event.linked")
	case captain.EventSnoozed:
		until := num("until")
		out.Text = strings.NewReplacer("{time}", time.UnixMilli(until).Local().Format("01-02 15:04")).Replace(i18n.T("captain.event.snoozed"))
	case captain.EventUnsnoozed:
		out.Text = i18n.T("captain.event.unsnoozed")
	case captain.EventReassigned:
		out.Text = i18n.T("captain.event.reassigned")
	}
	return out
}

// captainSurfaceAvailable reports whether the bots/captain surface has a live
// owner. The native backend's presence is the truest signal — once activated
// it owns the catalog in-process regardless of what the dead plugin-era flag
// says (config.go: dshbotEnabled is superseded and scheduled for retirement);
// in plugin mode the flag remains the gate. Real-machine verification found
// the native surface hidden behind the dead flag: users migrating with
// dshbotEnabled off imported everything and saw nothing.
func captainSurfaceAvailable(asstSvc *assistantctl.Service, cfgStore *config.Store) bool {
	if asstSvc == nil || cfgStore == nil {
		return false
	}
	if asstSvc.NativeBotsBackend() != nil {
		return true
	}
	return cfgStore.Get().DshbotEnabled
}

// buildCaptainTeammates reads the sidebar 大肥鱼队友 rows from the shared
// derivation cache. It returns nil when no live backend owns the bots surface
// or the roster has no bots, which hides the section.
func (s *mainState) buildCaptainTeammates(asstSvc *assistantctl.Service) []sidebar.Teammate {
	s.mu.Lock()
	cfgStore := s.cfgStore
	s.mu.Unlock()
	if !captainSurfaceAvailable(asstSvc, cfgStore) {
		return nil
	}
	rows := s.captainRosterData(asstSvc).teammates
	if len(rows) == 0 {
		return nil
	}
	return rows
}

// captainExecutionView projects one domain execution for the pane.
func captainExecutionView(x *captain.Execution, numbers map[string]int) captainui.Execution {
	view := captainui.Execution{
		DispatchID:       x.DispatchID,
		Title:            firstCaptainNonEmpty(x.Spec.Title, x.DispatchID),
		State:            x.State,
		ItemUID:          x.ItemUID,
		ItemNumber:       numbers[x.ItemUID],
		WorkerSessionID:  x.WorkerSessionID,
		CreatedAt:        x.CreatedAt,
		UpdatedAt:        x.UpdatedAt,
		Merged:           x.Merged != nil,
		Discarded:        x.Discarded,
		WorktreePath:     x.WorktreePath,
		Carrier:          x.Spec.Carrier,
		RemoteWT:         x.RemoteWT,
		PermissionPreset: x.PermissionPreset,
		PermissionNote:   x.PermissionNote,
		ParkedReason:     x.ParkedReason,
		ParkedDeadline:   x.ParkedDeadline,
	}
	if x.SSH != nil {
		view.SSHMachine = x.SSH.Name
		if view.SSHMachine == "" {
			view.SSHMachine = x.SSH.Username + "@" + x.SSH.Host
		}
		if view.Carrier == "" {
			view.Carrier = captain.CarrierSSH
		}
	}
	if x.Receipt != nil {
		view.SettledAt = x.Receipt.SettledAt
		view.Passed = x.Receipt.Passed
		view.Summary = x.Receipt.Summary
		view.Error = x.Receipt.Error
		view.VerifyStatus = x.Receipt.VerifyStatus
		view.VerifyTail = x.Receipt.VerifyTail
		if wt := x.Receipt.Worktree; wt != nil {
			view.Branch = wt.Branch
			view.BaseRef = firstCaptainNonEmpty(wt.BaseRef, x.Spec.BaseRef)
			view.DiffStat = wt.DiffStat
			view.Ahead = wt.Ahead
		}
	}
	if len(x.Spec.VerifyArgv) > 0 {
		view.VerifyCommand = captain.FormatVerifyCommand(x.Spec.VerifyArgv)
	}
	if view.BaseRef == "" {
		view.BaseRef = x.Spec.BaseRef
	}
	return view
}

// openCaptainItem opens the Captain pane on the owning bot with the item
// detail open — the target of the legacy import chips.
func (s *mainState) openCaptainItem(win *mygo.Window, botID, uid string) {
	s.mu.Lock()
	if botID != "" {
		s.captainBotID = botID
	}
	if s.captainUI != nil {
		s.captainUI.OpenUID = uid
	}
	s.filesPaneOpen = true
	s.rightPaneTab = "captain"
	s.mu.Unlock()
	if win != nil {
		win.Update(func() {})
	}
}

// teammateCreateEntry returns the sidebar create-bot entry only when the bots
// surface has a live owner; the nil result keeps the section hidden exactly as
// before, so plugin-mode users with dshbot off see no change.
func (s *mainState) teammateCreateEntry(asstSvc *assistantctl.Service) func() {
	s.mu.Lock()
	cfgStore := s.cfgStore
	s.mu.Unlock()
	if !captainSurfaceAvailable(asstSvc, cfgStore) {
		return nil
	}
	return s.openBotCreatePanel
}
