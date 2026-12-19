package captain

// Atomic settlement: the execution transition and its item outcome (dispatch
// link, outcome comment, needs_you on failure) commit as ONE journal
// transaction. A crash anywhere before the commit leaves both untouched; a
// crash after leaves both durable. This replaces the phase-3a split write,
// where the execution could settle while the item outcome was lost or raced
// observers.

import (
	"encoding/json"
	"fmt"
)

// ItemOutcome describes the item-side writes that accompany a settlement.
// Comment is the pre-formatted outcome text (FormatWorkerOutcomeComment);
// NeedsYou moves the item to needs_you (failure settlements).
type ItemOutcome struct {
	Comment  string
	NeedsYou bool
	// RequestSuffix keys the idempotency receipts: the settle path uses
	// "outcome", the restart-interrupt path "interrupted".
	RequestSuffix string
}

// SettleWorkOutcome is SettleWork plus the item outcome in one journal
// transaction, mirroring settleExecution + recordWorkerItemOutcome as the
// single atomic write execution-engine.js's design implies. Conditional on
// (epoch, expected states): a stale settle is a no-op returning the current
// row and writes nothing — the winning settle carries its own outcome.
// A missing item never blocks the settlement itself.
func (s *Service) SettleWorkOutcome(dispatchID string, epoch int, expected []string, state string, receipt *Receipt, outcome *ItemOutcome) (*Execution, error) {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return nil, fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	matched := x.AttemptEpoch == epoch
	if matched {
		matched = false
		for _, want := range expected {
			if x.State == want {
				matched = true
				break
			}
		}
	}
	if !matched {
		dup := *x
		return &dup, nil
	}
	if receipt != nil && receipt.SettledAt == 0 {
		receipt.SettledAt = s.now().UnixMilli()
	}
	updated := *x
	updated.State = state
	updated.Receipt = receipt
	updated.UpdatedAt = s.now().UnixMilli()
	records := []record{{Type: "execution", Execution: &updated}}
	itemRecords, receiptRecords, tx := s.outcomeRecordsLocked(x, outcome, true)
	records = append(records, itemRecords...)
	records = append(records, receiptRecords...)
	// Settlement decision (maybeAppendSettlementDecision): same atomic commit
	// as the transition, and like Wisle only when the execution tracks an item.
	var decisionRow *Decision
	if x.ItemUID != "" {
		row := settlementDecisionRow(x, state, receipt, s.now().UnixMilli())
		decisionRow = &row
		records = append(records, decisionRecord(row))
	}
	if err := s.commit(records...); err != nil {
		return nil, err
	}
	if tx != nil {
		tx.publish()
	}
	s.storeReceiptsLocked(receiptRecords)
	if decisionRow != nil {
		s.storeDecisionLocked(*decisionRow)
	}
	s.executions[dispatchID] = &updated
	s.version.Add(1)
	s.notifySubsLocked()
	dup := updated
	return &dup, nil
}

// outcomeRecordsLocked runs the item outcome writes through the item command
// machinery inside the caller's transaction, returning the accumulated
// journal records and the transaction for post-commit publishing. The bot
// principal of the dispatching bot authors every write, exactly like the
// split path did. Writes stop at the first failing command — settlement
// evidence must never be hostage to a cosmetic comment — but whatever ran
// stays inside the same atomic commit, so the journal never tears.
func (s *Service) outcomeRecordsLocked(x *Execution, outcome *ItemOutcome, withLink bool) (itemRecords, receiptRecords []record, tx *itemTx) {
	if outcome == nil || x.ItemUID == "" {
		return nil, nil, nil
	}
	if _, exists := s.items[x.ItemUID]; !exists {
		return nil, nil, nil
	}
	suffix := outcome.RequestSuffix
	if suffix == "" {
		suffix = "outcome"
	}
	principal := BotPrincipal(x.BotID)
	tx = &itemTx{service: s, now: s.now().UnixMilli(), actor: principal}
	run := func(cmd Command) error {
		if err := s.checkReceiptLocked(principal, cmd); err != nil {
			if err == errOutcomeDeduplicated {
				// Replay of an already-committed write: skip it but keep the
				// sequence going so a partially-written legacy outcome completes.
				return nil
			}
			return err
		}
		result, err := tx.execute(cmd)
		if err != nil {
			return err
		}
		if cmd.RequestID != "" {
			sr, err := buildReceiptLocked(principal, cmd, result)
			if err != nil {
				return err
			}
			receiptRecords = append(receiptRecords, record{Type: "receipt", Receipt: sr})
		}
		return nil
	}
	if withLink {
		if err := run(Command{
			Type:      CmdLink,
			UID:       x.ItemUID,
			RequestID: x.DispatchID + "/link",
			Links:     []Link{{Kind: LinkDispatch, Ref: x.DispatchID}},
		}); err != nil {
			return tx.records, receiptRecords, tx
		}
	}
	if outcome.Comment != "" {
		text := outcome.Comment
		if err := run(Command{
			Type:      CmdComment,
			UID:       x.ItemUID,
			RequestID: x.DispatchID + "/" + suffix,
			Text:      &text,
		}); err != nil {
			return tx.records, receiptRecords, tx
		}
	}
	if outcome.NeedsYou {
		status := StatusNeedsYou
		if err := run(Command{
			Type:      CmdUpdate,
			UID:       x.ItemUID,
			RequestID: x.DispatchID + "/needs-you",
			Status:    &status,
		}); err != nil {
			return tx.records, receiptRecords, tx
		}
	}
	return tx.records, receiptRecords, tx
}

// checkReceiptLocked mirrors Apply's idempotency replay: a matching receipt
// makes the command a no-op (reported as errOutcomeDeduplicated), a digest
// mismatch is a conflict.
func (s *Service) checkReceiptLocked(p Principal, cmd Command) error {
	if cmd.RequestID == "" {
		return nil
	}
	key := p.key() + "\x00" + cmd.RequestID
	if existing, ok := s.receipts[key]; ok {
		if existing.Digest == commandDigest(cmd) {
			return errOutcomeDeduplicated
		}
		return fail(ErrCodeIdempotencyConflict,
			fmt.Sprintf("command requestId %s already committed with different arguments", cmd.RequestID))
	}
	return nil
}

var errOutcomeDeduplicated = fail(ErrCodeInvalidArgument, "deduplicated")

func buildReceiptLocked(p Principal, cmd Command, result Result) (*storedReceipt, error) {
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return &storedReceipt{
		Principal: p.key(), RequestID: cmd.RequestID, Digest: commandDigest(cmd), Result: resultJSON,
	}, nil
}

func (s *Service) storeReceiptsLocked(receiptRecords []record) {
	for _, rec := range receiptRecords {
		if rec.Receipt != nil {
			s.receipts[rec.Receipt.Principal+"\x00"+rec.Receipt.RequestID] = *rec.Receipt
		}
	}
}
