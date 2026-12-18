package captain

import (
	"fmt"
	"strings"
)

// execUpdate mirrors execUpdateInTx (items-commands.js): field edits plus one
// status transition, closed items immutable, cancel requires a reason, done is
// unreachable here because leaf tasks require owner acceptance.
func (tx *itemTx) execUpdate(cmd Command, isCancel bool) (Result, error) {
	uid := strings.TrimSpace(cmd.UID)
	if uid == "" {
		return Result{}, fail(ErrCodeInvalidArgument, "uid is required")
	}
	item, err := tx.requireItem(uid)
	if err != nil {
		return Result{}, err
	}
	if err := assertCanBotWrite(tx.actor, item); err != nil {
		return Result{}, err
	}
	if item.Closed() {
		return Result{}, fail(ErrCodeItemClosed, "item "+uid+" is closed and terminal status is immutable")
	}
	if err := tx.checkRevision(cmd, item); err != nil {
		return Result{}, err
	}

	hasStatus := cmd.Status != nil && *cmd.Status != ""
	var status string
	if hasStatus {
		status = *cmd.Status
		if !validStatus(status) {
			return Result{}, fail(ErrCodeInvalidArgument, "invalid item status: "+status)
		}
		if status == StatusDone {
			return Result{}, fail(ErrCodeReviewRequired,
				"work items require owner acceptance (owner_accept) before entering done")
		}
	}
	var reason, note string
	if cmd.Reason != nil {
		if reason, err = normalizeOptionalText(*cmd.Reason, "reason", LimitNote); err != nil {
			return Result{}, err
		}
	}
	if cmd.Note != nil {
		if note, err = normalizeOptionalText(*cmd.Note, "note", LimitNote); err != nil {
			return Result{}, err
		}
	}
	if hasStatus && status == StatusCanceled && reason == "" {
		return Result{}, fail(ErrCodeInvalidArgument, "canceling an item requires a non-empty reason")
	}
	if reason != "" && (!hasStatus || status != StatusCanceled) {
		return Result{}, fail(ErrCodeInvalidArgument, "reason can only be set when status is canceled")
	}
	if cmd.Ask != nil && (!hasStatus || status != StatusNeedsYou) {
		return Result{}, fail(ErrCodeInvalidArgument, "ask can only be provided when setting status to needs_you")
	}
	if err := validateAsk(cmd.Ask); err != nil {
		return Result{}, err
	}
	if cmd.Text != nil && !hasStatus {
		return Result{}, fail(ErrCodeInvalidArgument, "comment on set requires a status change")
	}

	edits := map[string]any{}
	if cmd.Title != nil {
		title, err := requireString(*cmd.Title, "title", LimitTitle)
		if err != nil {
			return Result{}, err
		}
		if title != item.Title {
			edits["title"] = title
		}
	}
	if cmd.Description != nil {
		description, err := normalizeOptionalText(*cmd.Description, "description", LimitDescription)
		if err != nil {
			return Result{}, err
		}
		if description != item.Description {
			edits["description"] = description
		}
	}
	if cmd.DoneMeans != nil {
		doneMeans, err := normalizeOptionalText(*cmd.DoneMeans, "doneMeans", LimitDoneMeans)
		if err != nil {
			return Result{}, err
		}
		if doneMeans != item.DoneMeans {
			edits["doneMeans"] = doneMeans
		}
	}
	if item.Status == StatusWaiting && (!hasStatus || status == StatusWaiting) {
		if cmd.WaitNote != nil {
			waitNote, err := normalizeOptionalText(*cmd.WaitNote, "waitNote", LimitNote)
			if err != nil {
				return Result{}, err
			}
			if waitNote != item.WaitNote {
				edits["waitNote"] = waitNote
			}
		}
		if cmd.WaitUntil != nil {
			var waitUntil int64
			if *cmd.WaitUntil > 0 {
				waitUntil = *cmd.WaitUntil
			}
			if waitUntil != item.WaitUntil {
				edits["waitUntil"] = waitUntil
			}
		}
	} else if !hasStatus && ((cmd.WaitNote != nil && strings.TrimSpace(*cmd.WaitNote) != "") || (cmd.WaitUntil != nil && *cmd.WaitUntil != 0)) {
		return Result{}, fail(ErrCodeInvalidArgument, "waitNote and waitUntil can only be set when status is waiting")
	}

	var events []Event
	if len(edits) > 0 {
		if v, ok := edits["title"]; ok {
			item.Title = v.(string)
		}
		if v, ok := edits["description"]; ok {
			item.Description = v.(string)
		}
		if v, ok := edits["doneMeans"]; ok {
			item.DoneMeans = v.(string)
		}
		if v, ok := edits["waitNote"]; ok {
			item.WaitNote = v.(string)
		}
		if v, ok := edits["waitUntil"]; ok {
			item.WaitUntil = v.(int64)
		}
		events = append(events, tx.appendEvent(item, EventEdited, map[string]any{"fields": edits}))
	}

	if hasStatus && status != item.Status {
		events = append(events, tx.applyStatusTransition(item, status, reason, note, cmd)...)
	}
	if hasStatus && (cmd.Text != nil || cmd.Ask != nil) {
		qevents, err := tx.applySetCommentOrQuestion(item, status, cmd)
		if err != nil {
			return Result{}, err
		}
		events = append(events, qevents...)
	}
	if len(events) == 0 {
		return Result{Item: item}, nil
	}
	tx.stage(item)
	return Result{Item: item, Events: events}, nil
}

// applyStatusTransition mirrors applyStatusTransition (items-helpers.js:373).
func (tx *itemTx) applyStatusTransition(item *Item, status, reason, note string, cmd Command) []Event {
	data := map[string]any{"from": item.Status, "to": status}
	if reason != "" {
		data["reason"] = reason
	}
	if note != "" {
		data["note"] = note
	}
	if status == StatusWaiting {
		waitNote := ""
		if cmd.WaitNote != nil {
			waitNote, _ = normalizeOptionalText(*cmd.WaitNote, "waitNote", LimitNote)
		}
		waitUntil := tx.now + WaitDefault.Milliseconds()
		if cmd.WaitUntil != nil && *cmd.WaitUntil > 0 {
			waitUntil = *cmd.WaitUntil
		}
		item.WaitNote = waitNote
		item.WaitUntil = waitUntil
		if waitNote != "" {
			data["waitNote"] = waitNote
		}
		data["waitUntil"] = waitUntil
	} else {
		item.WaitNote = ""
		item.WaitUntil = 0
	}
	ev := tx.appendEvent(item, EventStatus, data)
	item.Status = status
	if status != StatusNeedsYou {
		item.QuestionEvent = 0
	}
	if IsClosedStatus(status) {
		item.ClosedAt = tx.now
		if status == StatusCanceled {
			item.CloseNote = reason
		} else {
			item.CloseNote = note
		}
	} else {
		item.ClosedAt = 0
		item.CloseNote = ""
	}
	events := []Event{ev}
	if item.SnoozedUntil != 0 {
		events = append(events, tx.endSnooze(item, "status")...)
	}
	return events
}

// endSnooze mirrors endSnooze (items-helpers.js:189): an active snooze ends
// with an unsnoozed event flagged early when it expires in the future.
func (tx *itemTx) endSnooze(item *Item, cause string) []Event {
	if item.SnoozedUntil == 0 {
		return nil
	}
	data := map[string]any{"previousUntil": item.SnoozedUntil, "cause": cause}
	if item.SnoozedUntil > tx.now {
		data["early"] = true
	}
	ev := tx.appendEvent(item, EventUnsnoozed, data)
	item.SnoozedUntil = 0
	return []Event{ev}
}

// applySetCommentOrQuestion mirrors applySetCommentOrQuestion
// (items-helpers.js:410).
func (tx *itemTx) applySetCommentOrQuestion(item *Item, status string, cmd Command) ([]Event, error) {
	data, err := questionData(cmd.Text, cmd.Ask)
	if err != nil {
		return nil, err
	}
	ev := tx.appendEvent(item, EventCommented, data)
	if status == StatusNeedsYou {
		item.QuestionEvent = ev.ID
	}
	return []Event{ev}, nil
}

// execComment mirrors execCommentInTx: bots comment on items they own or made;
// ask comments require needs_you; an owner answer resolves the question.
func (tx *itemTx) execComment(cmd Command) (Result, error) {
	uid := strings.TrimSpace(cmd.UID)
	if uid == "" {
		return Result{}, fail(ErrCodeInvalidArgument, "uid is required")
	}
	item, err := tx.requireItem(uid)
	if err != nil {
		return Result{}, err
	}
	if err := tx.checkRevision(cmd, item); err != nil {
		return Result{}, err
	}
	if err := validateAsk(cmd.Ask); err != nil {
		return Result{}, err
	}
	if err := assertCanBotComment(tx.actor, item, cmd.Ask != nil); err != nil {
		return Result{}, err
	}
	if cmd.Ask != nil && item.Status != StatusNeedsYou {
		return Result{}, fail(ErrCodeInvalidArgument, "ask comment requires item status to be needs_you")
	}
	data, err := questionData(cmd.Text, cmd.Ask)
	if err != nil {
		return Result{}, err
	}
	var events []Event
	ev := tx.appendEvent(item, EventCommented, data)
	events = append(events, ev)
	if cmd.Ask != nil {
		item.QuestionEvent = ev.ID
		events = append(events, tx.endSnooze(item, "new_question")...)
	} else if tx.actor.owner() && item.Status == StatusNeedsYou && item.QuestionEvent != 0 {
		// Owner answering an open question returns the item to planned,
		// mirroring resolveOwnerAnswerRef + the answer transition.
		item.Status = StatusPlanned
		item.QuestionEvent = 0
		events = append(events, tx.appendEvent(item, EventStatus,
			map[string]any{"from": StatusNeedsYou, "to": StatusPlanned, "cause": "answer"}))
		events = append(events, tx.endSnooze(item, "answer")...)
	}
	tx.stage(item)
	return Result{Item: item, Events: events}, nil
}

// execLink mirrors execLinkInTx with assertBotItemAttach: non-owner bots may
// only attach dispatch/pr/url links to open items. Phase 1 has no dispatch
// registry, so cross-bot dispatch links are always refused (stricter).
func (tx *itemTx) execLink(cmd Command) (Result, error) {
	uid := strings.TrimSpace(cmd.UID)
	if uid == "" {
		return Result{}, fail(ErrCodeInvalidArgument, "uid is required")
	}
	links, err := validateLinks(cmd.Links)
	if err != nil {
		return Result{}, err
	}
	if len(links) == 0 {
		return Result{}, fail(ErrCodeInvalidArgument, "at least one link is required")
	}
	item, err := tx.requireItem(uid)
	if err != nil {
		return Result{}, err
	}
	if err := tx.checkRevision(cmd, item); err != nil {
		return Result{}, err
	}
	if tx.actor.Kind == "bot" && tx.actor.BotID != item.OwnerBotID {
		if item.Closed() {
			return Result{}, fail(ErrCodeItemClosed, "cannot attach links to closed item "+uid)
		}
		for _, link := range links {
			switch link.Kind {
			case LinkPR, LinkURL:
			case LinkDispatch:
				// Phase 3a relaxed the phase-1 blanket refusal: the dispatch
				// registry now exists, so a bot may attach exactly the
				// dispatches it started.
				x, ok := tx.service.executions[link.Ref]
				if !ok || x.BotID != tx.actor.BotID {
					return Result{}, fail(ErrCodeNotOwner,
						"bot "+tx.actor.BotID+" can only attach dispatches it started")
				}
			default:
				return Result{}, fail(ErrCodeNotOwner,
					"bot "+tx.actor.BotID+" cannot attach "+link.Kind+" links to item "+uid)
			}
		}
	}
	var added []Link
	existing := map[string]bool{}
	for _, link := range item.Links {
		existing[link.Kind+"\x00"+link.Ref] = true
	}
	for _, link := range links {
		if existing[link.Kind+"\x00"+link.Ref] {
			continue
		}
		existing[link.Kind+"\x00"+link.Ref] = true
		item.Links = append(item.Links, link)
		added = append(added, link)
	}
	if len(added) == 0 {
		return Result{Item: item}, nil
	}
	ev := tx.appendEvent(item, EventLinked, map[string]any{"links": added})
	tx.stage(item)
	return Result{Item: item, Events: []Event{ev}}, nil
}

// execOwnerAccept closes an item as done on the owner's acceptance. Bots
// cannot reach done in phase 1 because the review pipeline is not ported yet
// (stricter than Wisle, which routes bots through submit_for_review).
func (tx *itemTx) execOwnerAccept(cmd Command) (Result, error) {
	if !tx.actor.owner() {
		return Result{}, fail(ErrCodeReviewRequired, "owner_accept requires the owner principal")
	}
	uid := strings.TrimSpace(cmd.UID)
	if uid == "" {
		return Result{}, fail(ErrCodeInvalidArgument, "uid is required")
	}
	item, err := tx.requireItem(uid)
	if err != nil {
		return Result{}, err
	}
	if item.Closed() {
		return Result{}, fail(ErrCodeItemClosed, "item "+uid+" is already closed")
	}
	if err := tx.checkRevision(cmd, item); err != nil {
		return Result{}, err
	}
	if err := tx.assertDependenciesSatisfied(item); err != nil {
		return Result{}, err
	}
	if item.Status == StatusWaiting && item.WaitUntil > tx.now {
		return Result{}, fail(ErrCodeOpenWorkBlocking, fmt.Sprintf(
			"cannot mark item %s as done while its waiting period is still active", uid))
	}
	var note string
	if cmd.Note != nil {
		if note, err = normalizeOptionalText(*cmd.Note, "note", LimitNote); err != nil {
			return Result{}, err
		}
	}
	events := tx.applyStatusTransition(item, StatusDone, "", note, Command{})
	tx.stage(item)
	return Result{Item: item, Events: events}, nil
}

// execSnooze mirrors execOwnerSnoozeInTx / applyOwnerSnoozeTarget: owner-only,
// open items, at most 366 days ahead.
func (tx *itemTx) execSnooze(cmd Command, snooze bool) (Result, error) {
	if !tx.actor.owner() {
		return Result{}, fail(ErrCodeInvalidArgument, "snooze requires the owner principal")
	}
	uid := strings.TrimSpace(cmd.UID)
	if uid == "" {
		return Result{}, fail(ErrCodeInvalidArgument, "uid is required")
	}
	item, err := tx.requireItem(uid)
	if err != nil {
		return Result{}, err
	}
	if item.Closed() {
		return Result{}, fail(ErrCodeItemClosed, "cannot snooze closed item "+uid)
	}
	if err := tx.checkRevision(cmd, item); err != nil {
		return Result{}, err
	}
	var events []Event
	if snooze {
		if cmd.Until == nil || *cmd.Until <= tx.now || *cmd.Until > tx.now+MaxSnooze.Milliseconds() {
			return Result{}, fail(ErrCodeInvalidArgument, "snooze until must be between now and 366 days ahead")
		}
		item.SnoozedUntil = *cmd.Until
		events = append(events, tx.appendEvent(item, EventSnoozed, map[string]any{"until": *cmd.Until}))
	} else {
		if item.SnoozedUntil == 0 {
			return Result{Item: item}, nil
		}
		events = append(events, tx.endSnooze(item, "unsnooze")...)
	}
	tx.stage(item)
	return Result{Item: item, Events: events}, nil
}

// execReassign mirrors reassignItem (items-reassign.js): the item stays open,
// the owning bot or the owner may reassign, target is another bot or owner.
func (tx *itemTx) execReassign(cmd Command) (Result, error) {
	uid := strings.TrimSpace(cmd.UID)
	if uid == "" {
		return Result{}, fail(ErrCodeInvalidArgument, "uid is required")
	}
	item, err := tx.requireItem(uid)
	if err != nil {
		return Result{}, err
	}
	if err := assertCanBotWrite(tx.actor, item); err != nil {
		return Result{}, err
	}
	if item.Closed() {
		return Result{}, fail(ErrCodeItemClosed, "cannot reassign closed item "+uid)
	}
	if err := tx.checkRevision(cmd, item); err != nil {
		return Result{}, err
	}
	target := cmd.ToAssignee
	if target == "" {
		if cmd.ToBotID != "" {
			target = AssigneeBot
		} else {
			target = AssigneeOwner
		}
	}
	if target != AssigneeBot && target != AssigneeOwner {
		return Result{}, fail(ErrCodeInvalidArgument, "invalid assigneeKind: "+target)
	}
	nextBotID := item.OwnerBotID
	if target == AssigneeBot {
		if nextBotID, err = requireString(cmd.ToBotID, "toBotId", 128); err != nil {
			return Result{}, err
		}
	}
	var reason string
	if cmd.Reason != nil {
		if reason, err = normalizeOptionalText(*cmd.Reason, "reason", LimitNote); err != nil {
			return Result{}, err
		}
	}
	data := map[string]any{
		"fromBotId":        item.OwnerBotID,
		"fromAssigneeKind": item.AssigneeKind,
		"toBotId":          nextBotID,
		"assigneeKind":     target,
	}
	if reason != "" {
		data["reason"] = reason
	}
	item.OwnerBotID = nextBotID
	item.AssigneeKind = target
	events := []Event{tx.appendEvent(item, EventReassigned, data)}
	events = append(events, tx.endSnooze(item, "reassigned")...)
	tx.stage(item)
	return Result{Item: item, Events: events}, nil
}
