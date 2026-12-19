package captain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Command types accepted by Apply.
const (
	CmdCreate      = "create"
	CmdUpdate      = "update"
	CmdCancel      = "cancel"
	CmdComment     = "comment"
	CmdLink        = "link"
	CmdOwnerAccept = "owner_accept"
	CmdSnooze      = "snooze"
	CmdUnsnooze    = "unsnooze"
	CmdReassign    = "reassign"
)

// Command is one mutation. Optional pointer fields distinguish absent from
// cleared; an empty non-nil string clears a nullable text field.
type Command struct {
	Type             string `json:"type"`
	UID              string `json:"uid,omitempty"`
	RequestID        string `json:"requestId,omitempty"`
	ExpectedRevision *int   `json:"expectedRevision,omitempty"`

	// create
	OwnerBotID    string   `json:"ownerBotId,omitempty"`
	Title         *string  `json:"title,omitempty"`
	Description   *string  `json:"description,omitempty"`
	DoneMeans     *string  `json:"doneMeans,omitempty"`
	Status        *string  `json:"status,omitempty"`
	AssigneeKind  string   `json:"assigneeKind,omitempty"`
	Prerequisites []string `json:"prerequisites,omitempty"`

	// update / cancel / comment
	Reason    *string `json:"reason,omitempty"`
	Note      *string `json:"note,omitempty"`
	Text      *string `json:"text,omitempty"`
	Ask       *Ask    `json:"ask,omitempty"`
	WaitNote  *string `json:"waitNote,omitempty"`
	WaitUntil *int64  `json:"waitUntil,omitempty"`

	// link
	Links []Link `json:"links,omitempty"`

	// snooze
	Until *int64 `json:"until,omitempty"`

	// reassign
	ToBotID    string `json:"toBotId,omitempty"`
	ToAssignee string `json:"toAssigneeKind,omitempty"`
}

// Result is the public outcome of one applied command.
type Result struct {
	Item         *Item   `json:"item,omitempty"`
	Events       []Event `json:"events,omitempty"`
	Deduplicated bool    `json:"deduplicated,omitempty"`
}

// Apply is the single write entry for all work-item mutations, mirroring
// Wisle's applyItemCommand: the principal is authenticated by the caller and
// never read from the command payload.
func (s *Service) Apply(cmd Command, p Principal) (Result, error) {
	if !p.valid() {
		return Result{}, fail(ErrCodeNotOwner, "an authenticated owner or bot principal is required")
	}
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()

	digest := ""
	if cmd.RequestID != "" {
		if len(cmd.RequestID) > LimitRequestID {
			return Result{}, fail(ErrCodeInvalidArgument, "requestId exceeds 128 characters")
		}
		digest = commandDigest(cmd)
		key := p.key() + "\x00" + cmd.RequestID
		if existing, ok := s.receipts[key]; ok {
			if existing.Digest != digest {
				return Result{}, fail(ErrCodeIdempotencyConflict,
					fmt.Sprintf("command requestId %s already committed with different arguments", cmd.RequestID))
			}
			var stored Result
			if err := json.Unmarshal(existing.Result, &stored); err != nil {
				return Result{}, fail(ErrCodeItemsUnavailable, "stored idempotency receipt is unreadable")
			}
			stored.Deduplicated = true
			return stored, nil
		}
	}

	// Owner decisions journal in the same transaction as the action they
	// record, so the pre-mutation item snapshot is captured before execute.
	var pre *Item
	if p.owner() && cmd.UID != "" {
		if existing, ok := s.items[strings.TrimSpace(cmd.UID)]; ok {
			clone := *existing
			pre = &clone
		}
	}

	tx := &itemTx{service: s, now: s.now().UnixMilli(), actor: p}
	result, err := tx.execute(cmd)
	if err != nil {
		return Result{}, err
	}
	if len(tx.records) == 0 && cmd.RequestID == "" {
		return result, nil
	}

	decisionRows := ownerDecisionRowsLocked(s, cmd, p, pre, result, tx.now)
	records := append([]record(nil), tx.records...)
	for _, row := range decisionRows {
		records = append(records, decisionRecord(row))
	}
	var receipt *storedReceipt
	if cmd.RequestID != "" {
		resultJSON, err := json.Marshal(result)
		if err != nil {
			return Result{}, err
		}
		receipt = &storedReceipt{
			Principal: p.key(), RequestID: cmd.RequestID, Digest: digest, Result: resultJSON,
		}
		records = append(records, record{Type: "receipt", Receipt: receipt})
	}
	if err := s.commit(records...); err != nil {
		return Result{}, err
	}
	tx.publish()
	if receipt != nil {
		s.receipts[receipt.Principal+"\x00"+receipt.RequestID] = *receipt
	}
	for _, row := range decisionRows {
		s.storeDecisionLocked(row)
	}
	s.version.Add(1)
	s.notifySubsLocked()
	return result, nil
}

func commandDigest(cmd Command) string {
	// ExpectedRevision is a concurrency precondition, not command identity:
	// retries after a conflict must still match the original receipt.
	cmd.ExpectedRevision = nil
	raw, err := json.Marshal(cmd)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// itemTx accumulates one transaction's events and the staged item mutations.
// Nothing is visible until publish, which runs only after the journal commit.
type itemTx struct {
	service *Service
	now     int64
	actor   Principal

	records []record
	staged  map[string]*Item
	events  map[string][]Event
}

func (tx *itemTx) execute(cmd Command) (Result, error) {
	switch cmd.Type {
	case CmdCreate:
		return tx.execCreate(cmd)
	case CmdUpdate:
		return tx.execUpdate(cmd, false)
	case CmdCancel:
		cancel := StatusCanceled
		cmd.Status = &cancel
		return tx.execUpdate(cmd, true)
	case CmdComment:
		return tx.execComment(cmd)
	case CmdLink:
		return tx.execLink(cmd)
	case CmdOwnerAccept:
		return tx.execOwnerAccept(cmd)
	case CmdSnooze:
		return tx.execSnooze(cmd, true)
	case CmdUnsnooze:
		return tx.execSnooze(cmd, false)
	case CmdReassign:
		return tx.execReassign(cmd)
	}
	return Result{}, fail(ErrCodeInvalidArgument, "unknown item command type: "+cmd.Type)
}

func (tx *itemTx) requireItem(uid string) (*Item, error) {
	if staged, ok := tx.staged[uid]; ok {
		return staged, nil
	}
	item, ok := tx.service.items[uid]
	if !ok {
		return nil, fail(ErrCodeNotFound, "item "+uid+" was not found")
	}
	clone := *item
	clone.Links = append([]Link(nil), item.Links...)
	clone.Prerequisites = append([]string(nil), item.Prerequisites...)
	if tx.staged == nil {
		tx.staged = map[string]*Item{}
	}
	tx.staged[uid] = &clone
	return &clone, nil
}

func (tx *itemTx) appendEvent(item *Item, kind string, data map[string]any) Event {
	ev := Event{
		ID:        len(tx.service.events[item.UID]) + len(tx.events[item.UID]) + 1,
		ItemUID:   item.UID,
		Kind:      kind,
		Actor:     tx.actor,
		Data:      data,
		CreatedAt: tx.now,
	}
	if tx.events == nil {
		tx.events = map[string][]Event{}
	}
	tx.events[item.UID] = append(tx.events[item.UID], ev)
	return ev
}

// stage records the item snapshot after mutation; every event of the
// transaction carries the final snapshot, which keeps replay exact.
func (tx *itemTx) stage(item *Item) {
	item.Revision++
	item.UpdatedAt = tx.now
	for _, ev := range tx.events[item.UID] {
		snapshot := *item
		e := ev
		tx.records = append(tx.records, record{Type: "item.event", Event: &e, Item: &snapshot})
	}
	tx.events[item.UID] = nil
}

func (tx *itemTx) publish() {
	for uid, item := range tx.staged {
		tx.service.items[uid] = item
		found := false
		for _, existing := range tx.service.order {
			if existing == uid {
				found = true
				break
			}
		}
		if !found {
			tx.service.order = append(tx.service.order, uid)
		}
	}
	for _, rec := range tx.records {
		if rec.Event != nil {
			tx.service.events[rec.Event.ItemUID] = append(tx.service.events[rec.Event.ItemUID], *rec.Event)
		}
	}
}

func (tx *itemTx) checkRevision(cmd Command, item *Item) error {
	if cmd.ExpectedRevision != nil && *cmd.ExpectedRevision != item.Revision {
		return fail(ErrCodeItemChanged, fmt.Sprintf(
			"item %s changed: expected revision %d, current revision %d", item.UID, *cmd.ExpectedRevision, item.Revision))
	}
	return nil
}

// --- permission helpers, mirroring items-helpers.js ---

// assertCanBotWrite mirrors assertCanBotWrite (items-helpers.js:127).
func assertCanBotWrite(actor Principal, item *Item) error {
	if actor.Kind == "bot" && actor.BotID != item.OwnerBotID {
		return fail(ErrCodeNotOwner, "bot "+actor.BotID+" does not own item "+item.UID)
	}
	return nil
}

// assertCanBotComment mirrors assertCanBotComment (items-helpers.js:134).
func assertCanBotComment(actor Principal, item *Item, hasAsk bool) error {
	if actor.Kind != "bot" {
		return nil
	}
	if actor.BotID == item.OwnerBotID {
		return nil
	}
	if !hasAsk && item.MadeByBotID != "" && item.MadeByBotID == actor.BotID {
		return nil
	}
	return fail(ErrCodeNotOwner, "bot "+actor.BotID+" cannot comment on item "+item.UID)
}

// --- validation helpers, mirroring items-validation.js ---

func requireString(value, field string, maxLen int) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fail(ErrCodeInvalidArgument, field+" cannot be empty")
	}
	if len(trimmed) > maxLen {
		return "", fail(ErrCodeInvalidArgument, fmt.Sprintf("%s exceeds %d characters", field, maxLen))
	}
	return trimmed, nil
}

func normalizeOptionalText(value string, field string, maxLen int) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > maxLen {
		return "", fail(ErrCodeInvalidArgument, fmt.Sprintf("%s exceeds %d characters", field, maxLen))
	}
	return trimmed, nil
}

func validateLinks(links []Link) ([]Link, error) {
	if len(links) > LimitLinks {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("links exceed %d entries", LimitLinks))
	}
	out := make([]Link, 0, len(links))
	for _, link := range links {
		switch link.Kind {
		case LinkDispatch, LinkPR, LinkURL, LinkFile, LinkPlan, LinkLegacyProject, LinkSupersedes:
		default:
			return nil, fail(ErrCodeInvalidArgument, "invalid link kind: "+link.Kind)
		}
		ref, err := requireString(link.Ref, "link ref", 2000)
		if err != nil {
			return nil, err
		}
		out = append(out, Link{Kind: link.Kind, Ref: ref})
	}
	return out, nil
}

func validateAsk(ask *Ask) error {
	if ask == nil {
		return nil
	}
	if len(ask.Questions) == 0 || len(ask.Questions) > LimitAskQuestions {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("ask requires 1..%d questions", LimitAskQuestions))
	}
	for _, q := range ask.Questions {
		if strings.TrimSpace(q.Prompt) == "" || len(q.Prompt) > LimitAskPrompt {
			return fail(ErrCodeInvalidArgument, fmt.Sprintf("ask prompt must be 1..%d characters", LimitAskPrompt))
		}
		if len(q.Options) > LimitAskOptions {
			return fail(ErrCodeInvalidArgument, fmt.Sprintf("ask options exceed %d", LimitAskOptions))
		}
		for _, opt := range q.Options {
			if strings.TrimSpace(opt.Label) == "" || len(opt.Label) > LimitAskOptionLabel {
				return fail(ErrCodeInvalidArgument, fmt.Sprintf("ask option label must be 1..%d characters", LimitAskOptionLabel))
			}
			if len(opt.Detail) > LimitAskOptionDetail {
				return fail(ErrCodeInvalidArgument, fmt.Sprintf("ask option detail exceeds %d characters", LimitAskOptionDetail))
			}
		}
	}
	return nil
}

func newUID() string {
	return "itm-" + rand.Text()
}
