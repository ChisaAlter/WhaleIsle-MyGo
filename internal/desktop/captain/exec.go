package captain

import (
	"fmt"
	"strings"
)

// execCreate mirrors execCreateInTx (items-commands.js): validates add params,
// assigns the next item number, links prerequisites, appends made/linked and
// the initial needs_you question in one transaction.
func (tx *itemTx) execCreate(cmd Command) (Result, error) {
	if tx.actor.Kind == "bot" && cmd.OwnerBotID != "" && cmd.OwnerBotID != tx.actor.BotID {
		// Stricter than Wisle, which trusts the payload: a bot may only create
		// items it owns.
		return Result{}, fail(ErrCodeNotOwner, "bot "+tx.actor.BotID+" cannot create items owned by "+cmd.OwnerBotID)
	}
	ownerBotID, err := requireString(cmd.OwnerBotID, "ownerBotId", 128)
	if err != nil {
		return Result{}, err
	}
	if cmd.Title == nil {
		return Result{}, fail(ErrCodeInvalidArgument, "title is required")
	}
	title, err := requireString(*cmd.Title, "title", LimitTitle)
	if err != nil {
		return Result{}, err
	}
	var description, doneMeans string
	if cmd.Description != nil {
		if description, err = normalizeOptionalText(*cmd.Description, "description", LimitDescription); err != nil {
			return Result{}, err
		}
	}
	if cmd.DoneMeans != nil {
		if doneMeans, err = normalizeOptionalText(*cmd.DoneMeans, "doneMeans", LimitDoneMeans); err != nil {
			return Result{}, err
		}
	}
	status := StatusPlanned
	if cmd.Status != nil && *cmd.Status != "" {
		status = *cmd.Status
		if !validStatus(status) {
			return Result{}, fail(ErrCodeInvalidArgument, "invalid item status: "+status)
		}
		if IsClosedStatus(status) {
			return Result{}, fail(ErrCodeInvalidArgument, "cannot create an item directly in a closed status")
		}
	}
	assigneeKind := cmd.AssigneeKind
	if assigneeKind == "" {
		assigneeKind = AssigneeBot
	}
	if assigneeKind != AssigneeBot && assigneeKind != AssigneeOwner {
		return Result{}, fail(ErrCodeInvalidArgument, "invalid assigneeKind: "+assigneeKind)
	}
	links, err := validateLinks(cmd.Links)
	if err != nil {
		return Result{}, err
	}
	var waitNote string
	var waitUntil int64
	if status == StatusWaiting {
		if cmd.WaitNote != nil {
			if waitNote, err = normalizeOptionalText(*cmd.WaitNote, "waitNote", LimitNote); err != nil {
				return Result{}, err
			}
		}
		if cmd.WaitUntil != nil && *cmd.WaitUntil > 0 {
			waitUntil = *cmd.WaitUntil
		} else {
			waitUntil = tx.now + WaitDefault.Milliseconds()
		}
	} else if cmd.WaitNote != nil || cmd.WaitUntil != nil {
		return Result{}, fail(ErrCodeInvalidArgument, "waitNote and waitUntil can only be set when status is waiting")
	}
	if err := validateAsk(cmd.Ask); err != nil {
		return Result{}, err
	}
	if cmd.Ask != nil && status != StatusNeedsYou {
		return Result{}, fail(ErrCodeInvalidArgument, "ask can only be provided when status is needs_you")
	}

	item := &Item{
		UID:          newUID(),
		Number:       tx.service.nextNumber,
		OwnerBotID:   ownerBotID,
		Title:        title,
		Description:  description,
		DoneMeans:    doneMeans,
		Status:       status,
		AssigneeKind: assigneeKind,
		WaitNote:     waitNote,
		WaitUntil:    waitUntil,
		CreatedAt:    tx.now,
		UpdatedAt:    tx.now,
		Links:        links,
	}
	if tx.actor.Kind == "bot" {
		item.MadeByBotID = tx.actor.BotID
	}
	tx.service.nextNumber++
	if tx.staged == nil {
		tx.staged = map[string]*Item{}
	}
	tx.staged[item.UID] = item

	for _, prereqUID := range cmd.Prerequisites {
		if err := tx.addDependency(item, strings.TrimSpace(prereqUID)); err != nil {
			return Result{}, err
		}
	}

	made := tx.appendEvent(item, EventMade, map[string]any{"title": title, "status": status})
	events := []Event{made}
	if len(links) > 0 {
		events = append(events, tx.appendEvent(item, EventLinked, map[string]any{"links": links}))
	}
	if status == StatusNeedsYou && (cmd.Text != nil || cmd.Ask != nil) {
		data, err := questionData(cmd.Text, cmd.Ask)
		if err != nil {
			return Result{}, err
		}
		q := tx.appendEvent(item, EventCommented, data)
		item.QuestionEvent = q.ID
		events = append(events, q)
	}
	tx.stage(item)
	return Result{Item: item, Events: events}, nil
}

func questionData(text *string, ask *Ask) (map[string]any, error) {
	data := map[string]any{}
	if text != nil {
		t, err := normalizeOptionalText(*text, "text", LimitText)
		if err != nil {
			return nil, err
		}
		if t != "" {
			data["text"] = t
		}
	}
	if ask != nil {
		data["ask"] = ask
	}
	if len(data) == 0 {
		return nil, fail(ErrCodeInvalidArgument, "question requires text or ask")
	}
	return data, nil
}

// addDependency mirrors addDependencyInTx (items-reviews.js:93): unknown items
// are rejected and the prerequisite DAG stays acyclic.
func (tx *itemTx) addDependency(item *Item, prereqUID string) error {
	if prereqUID == "" {
		return fail(ErrCodeInvalidArgument, "prerequisite uid cannot be empty")
	}
	if prereqUID == item.UID {
		return fail(ErrCodeDependencyCycle, "item "+item.UID+" cannot depend on itself")
	}
	if _, err := tx.requireItem(prereqUID); err != nil {
		return err
	}
	for _, existing := range item.Prerequisites {
		if existing == prereqUID {
			return nil
		}
	}
	if tx.wouldCycle(item.UID, prereqUID) {
		return fail(ErrCodeDependencyCycle,
			"adding prerequisite "+prereqUID+" to "+item.UID+" would create a dependency cycle")
	}
	item.Prerequisites = append(item.Prerequisites, prereqUID)
	return nil
}

// wouldCycle walks the prerequisite graph upstream of prereqUID; adding
// item->prereq creates a cycle when item is already upstream of prereq.
func (tx *itemTx) wouldCycle(itemUID, prereqUID string) bool {
	seen := map[string]bool{}
	stack := []string{prereqUID}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if current == itemUID {
			return true
		}
		if seen[current] {
			continue
		}
		seen[current] = true
		var item *Item
		if staged, ok := tx.staged[current]; ok {
			item = staged
		} else if stored, ok := tx.service.items[current]; ok {
			item = stored
		}
		if item != nil {
			stack = append(stack, item.Prerequisites...)
		}
	}
	return false
}

// assertDependenciesSatisfied mirrors assertDependenciesSatisfied
// (items-reviews.js:126): every prerequisite must be done.
func (tx *itemTx) assertDependenciesSatisfied(item *Item) error {
	for _, prereqUID := range item.Prerequisites {
		prereq, err := tx.requireItem(prereqUID)
		if err != nil {
			return err
		}
		if prereq.Status != StatusDone {
			return fail(ErrCodeDependencyBlocked, fmt.Sprintf(
				"item %s is blocked by open prerequisite %s", item.UID, prereqUID))
		}
	}
	return nil
}
