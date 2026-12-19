package captain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// Field limits for execution specs, mirroring bot-tools-work.js tool
// validation and execution-engine.js normalization.
const (
	LimitWorkTitle    = 200
	LimitWorkPrompt   = 20000
	LimitWorkCwd      = 1000
	LimitWorkBranch   = 200
	LimitVerifyArgs   = 64 // MAX_VERIFY_ARGS in verify-command.mjs
	LimitVerifyArgLen = 1000
)

// specDigest is the idempotency fingerprint: a sha256 over the spec's
// canonical JSON, mirroring specDigest computation in execution-engine.js.
func specDigest(spec Spec) string {
	normalized := Spec{
		Title:      strings.TrimSpace(spec.Title),
		Prompt:     spec.Prompt,
		Cwd:        filepath.Clean(spec.Cwd),
		Into:       spec.Into,
		BaseRef:    strings.TrimSpace(spec.BaseRef),
		BranchName: strings.TrimSpace(spec.BranchName),
		DoneMeans:  spec.DoneMeans,
		VerifyArgv: append([]string(nil), spec.VerifyArgv...),
		Carrier:    spec.Carrier,
	}
	raw, _ := json.Marshal(normalized)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// validateWorkSpec enforces the shared rules before admission, mirroring
// execution-engine.js normalizeSpec plus bot-tools-work.js argument checks.
func validateWorkSpec(spec *Spec) error {
	spec.Title = strings.TrimSpace(spec.Title)
	if spec.Title == "" || len(spec.Title) > LimitWorkTitle {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("title is required and must be at most %d characters", LimitWorkTitle))
	}
	if strings.TrimSpace(spec.Prompt) == "" || len(spec.Prompt) > LimitWorkPrompt {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("prompt is required and must be at most %d characters", LimitWorkPrompt))
	}
	spec.Cwd = strings.TrimSpace(spec.Cwd)
	if spec.Cwd == "" || len(spec.Cwd) > LimitWorkCwd {
		return fail(ErrCodeInvalidArgument, "cwd is required")
	}
	if spec.Into == "" {
		spec.Into = IntoNewWorktree
	}
	if spec.Into != IntoNewWorktree && spec.Into != IntoSameFolder {
		return fail(ErrCodeInvalidArgument, "into must be new-worktree or same-folder")
	}
	// same-folder forbids isolation-only knobs, mirroring the worktree-runner
	// refusal to rebase or rename the owner's checkout.
	if spec.Into == IntoSameFolder && (spec.BaseRef != "" || spec.BranchName != "") {
		return fail(ErrCodeInvalidArgument, "same-folder executions must not set baseRef or branchName")
	}
	if len(spec.BranchName) > LimitWorkBranch {
		return fail(ErrCodeInvalidArgument, "branchName is too long")
	}
	if len(spec.VerifyArgv) > LimitVerifyArgs {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("verifyArgv accepts at most %d arguments", LimitVerifyArgs))
	}
	for _, arg := range spec.VerifyArgv {
		if len(arg) > LimitVerifyArgLen {
			return fail(ErrCodeInvalidArgument, "verifyArgv arguments are too long")
		}
	}
	if len(spec.VerifyArgv) > 0 {
		if err := ValidateVerifyArgv(spec.VerifyArgv); err != nil {
			return err
		}
	}
	if spec.Carrier == "" {
		spec.Carrier = CarrierLocal
	}
	if spec.Carrier != CarrierLocal && spec.Carrier != CarrierSSH {
		return fail(ErrCodeInvalidArgument, "carrier must be local or ssh")
	}
	return nil
}

// workReceiptKey namespaces execution idempotency receipts so a bot reusing
// one requestId across items and work cannot collide.
func workReceiptKey(botID, requestID string) string {
	return "work/" + botID + "\x00" + requestID
}

// SubmitWork reserves one execution, mirroring submitExecution +
// reserveExecutionAtomic: validation first, then idempotent replay by
// (bot, requestId) or dispatchId, then the queued row. Admission is a queue,
// not a refusal — over-cap executions wait for the runner to start them FIFO.
func (s *Service) SubmitWork(spec Spec, itemUID, requestID string, botID string) (*Execution, error) {
	if strings.TrimSpace(botID) == "" {
		return nil, fail(ErrCodeNotOwner, "an authenticated bot principal is required")
	}
	if err := validateWorkSpec(&spec); err != nil {
		return nil, err
	}
	// ssh executions resolve their machine binding once at submit: the
	// journaled facts are the deterministic record every later step uses.
	var sshMachine *SSHMachine
	if spec.Carrier == CarrierSSH {
		var err error
		sshMachine, err = validateSSHSpec(&spec)
		if err != nil {
			return nil, err
		}
	}
	if requestID != "" && len(requestID) > LimitRequestID {
		return nil, fail(ErrCodeInvalidArgument, "requestId exceeds 128 characters")
	}
	itemUID = strings.TrimSpace(itemUID)

	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()

	digest := specDigest(spec)
	if requestID != "" {
		if existing, ok := s.receipts[workReceiptKey(botID, requestID)]; ok {
			if existing.Digest != digest {
				return nil, fail(ErrCodeIdempotencyConflict,
					fmt.Sprintf("requestId %s is already bound to a different execution spec", requestID))
			}
			var stored Execution
			if err := json.Unmarshal(existing.Result, &stored); err != nil {
				return nil, fail(ErrCodeItemsUnavailable, "stored execution receipt is unreadable")
			}
			if current, ok := s.executions[stored.DispatchID]; ok {
				dup := *current
				return &dup, nil
			}
			return &stored, nil
		}
	}
	if itemUID != "" {
		item, err := s.resolveItemLocked(itemUID)
		if err != nil {
			return nil, err
		}
		itemUID = item.UID
	}

	x := &Execution{
		DispatchID:   "wd-" + rand.Text(),
		BotID:        botID,
		ItemUID:      itemUID,
		RequestID:    requestID,
		SpecDigest:   digest,
		Spec:         spec,
		State:        WorkQueued,
		AttemptEpoch: 0,
		CreatedAt:    s.now().UnixMilli(),
		SSH:          sshMachine,
	}
	x.UpdatedAt = x.CreatedAt

	records := []record{{Type: "execution", Execution: x}}
	if requestID != "" {
		resultJSON, err := json.Marshal(x)
		if err != nil {
			return nil, err
		}
		records = append(records, record{Type: "receipt", Receipt: &storedReceipt{
			Principal: "work/" + botID, RequestID: requestID, Digest: digest, Result: resultJSON,
		}})
	}
	if err := s.commit(records...); err != nil {
		return nil, err
	}
	s.executions[x.DispatchID] = x
	s.execOrder = append(s.execOrder, x.DispatchID)
	if requestID != "" {
		s.receipts[workReceiptKey(botID, requestID)] = *records[len(records)-1].Receipt
	}
	s.version.Add(1)
	s.notifySubsLocked()
	dup := *x
	return &dup, nil
}

// resolveItemLocked accepts a uid or a #number reference, mirroring the
// item-resolution convenience the bridge applies.
func (s *Service) resolveItemLocked(ref string) (*Item, error) {
	if item, ok := s.items[ref]; ok {
		return item, nil
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(ref), "#")
	for _, uid := range s.order {
		if item := s.items[uid]; fmt.Sprintf("%d", item.Number) == trimmed {
			return item, nil
		}
	}
	return nil, fail(ErrCodeNotFound, fmt.Sprintf("work item %s was not found", ref))
}
