// recovery.go ports the member-turn recovery classification of
// vendor/dshbot/lib/group-member-runtime.js (recoveryTail at :679-808): a
// pure fold over the member session's event log deciding whether a fresh
// turn prompt may be sent. The bridge executes the decision; the rules live
// here so restart continuation never re-sends a prompt into a live
// interaction wait and never silently replays side effects.
package bots

import (
	"strings"
)

// Recovery kinds (group-member-runtime.js recoveryTail return).
const (
	RecoveryComplete        = "complete"
	RecoveryPending         = "pending"
	RecoveryInterrupted     = "interrupted"
	RecoveryUnknownExternal = "unknown-external"
)

// MemberRecoveryPending describes the one unresolved interactive tool call
// the open turn is waiting on (user question or approval).
type MemberRecoveryPending struct {
	Turn        int    `json:"turn"`
	Step        int    `json:"step"`
	CallID      string `json:"callId"`
	Kind        string `json:"kind"` // approval | question
	Interaction string `json:"interactionId,omitempty"`
}

// MemberRecovery is the classification of the member session tail.
type MemberRecovery struct {
	Kind             string                 `json:"kind"`
	Open             bool                   `json:"open"`
	Turn             int                    `json:"turn,omitempty"`
	Step             int                    `json:"step,omitempty"`
	LastTurn         int                    `json:"lastTurn"`
	UnresolvedCalls  []string               `json:"unresolvedCalls,omitempty"`
	Pending          *MemberRecoveryPending `json:"pending,omitempty"`
	UnknownAtLastEnd bool                   `json:"lastEndHadUnknownExternalOutcome,omitempty"`
}

func recoveryEventData(event roomEvent) map[string]any {
	data, _ := event["data"].(map[string]any)
	return data
}

func recoveryStringID(values ...any) string {
	for _, value := range values {
		if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func recoveryToolResultCallID(data map[string]any) string {
	message, _ := data["message"].(map[string]any)
	source, _ := message["source"].(map[string]any)
	return recoveryStringID(
		source["callId"], source["toolCallId"],
		message["toolCallId"], data["toolCallId"],
	)
}

// RecoverMemberTail is the exact port of recoveryTail. The fold resets all
// per-step tracking on turn/start, turn/end, step/start and step/end; a
// pending interaction exists only when the open step has exactly one
// unresolved tool call, that call carries an approval/question interaction
// whose terminal outcome is not "allowed-once", and no sibling tool call is
// unresolved.
func RecoverMemberTail(events []roomEvent) MemberRecovery {
	turn := -1
	step := -1
	lastTurn := 0
	blocks := map[string]bool{}
	calls := map[string]int{}
	results := map[string]bool{}
	type interaction struct {
		kind     string
		id       string
		callID   string
		terminal string
	}
	interactions := map[string]*interaction{}
	hadUnknownExternal := false
	lastEndHadUnknownExternal := false
	hadEnd := false

	for _, event := range events {
		typ, _ := event["type"].(string)
		data := recoveryEventData(event)
		num := func(key string) int {
			if f, ok := data[key].(float64); ok {
				return int(f)
			}
			return 0
		}
		switch typ {
		case "turn/start":
			turn = num("turn")
			lastTurn = turn
			step = -1
			blocks = map[string]bool{}
			calls = map[string]int{}
			results = map[string]bool{}
			interactions = map[string]*interaction{}
			hadUnknownExternal = false
			continue
		case "turn/end":
			hadEnd = true
			lastEndHadUnknownExternal = hadUnknownExternal
			turn = -1
			step = -1
			blocks = map[string]bool{}
			calls = map[string]int{}
			results = map[string]bool{}
			interactions = map[string]*interaction{}
			hadUnknownExternal = false
			continue
		case "step/start":
			step = num("step")
			blocks = map[string]bool{}
			calls = map[string]int{}
			results = map[string]bool{}
			interactions = map[string]*interaction{}
			continue
		case "step/end":
			step = -1
			blocks = map[string]bool{}
			calls = map[string]int{}
			results = map[string]bool{}
			interactions = map[string]*interaction{}
			continue
		}
		if turn < 0 || step < 0 {
			continue
		}
		switch typ {
		case "assistant/message":
			message, _ := data["message"].(map[string]any)
			content, _ := message["content"].([]any)
			for _, raw := range content {
				block, _ := raw.(map[string]any)
				if block == nil {
					continue
				}
				if blockType, _ := block["type"].(string); blockType == "tool-call" {
					if id, ok := block["id"].(string); ok && id != "" {
						blocks[id] = true
					}
				}
			}
		case "tool/call":
			callID := recoveryStringID(data["callId"], data["toolCallId"], data["id"])
			if callID != "" {
				seq := 0
				if f, ok := event["seq"].(float64); ok {
					seq = int(f)
				}
				calls[callID] = seq
			}
		case "tool/result":
			callID := recoveryToolResultCallID(data)
			if callID != "" {
				results[callID] = true
			}
			errMap, _ := data["error"].(map[string]any)
			if code, _ := errMap["code"].(string); code == "TOOL_OUTCOME_UNKNOWN" {
				hadUnknownExternal = true
			}
		case "approval/asked", "user-questions/asked":
			id := recoveryStringID(data["id"], data["requestId"])
			if id != "" {
				kind := "question"
				if typ == "approval/asked" {
					kind = "approval"
				}
				interactions[id] = &interaction{
					kind:   kind,
					id:     id,
					callID: recoveryStringID(data["callId"], data["toolCallId"]),
				}
			}
		case "approval/decided", "user-questions/answered":
			id := recoveryStringID(data["id"], data["requestId"])
			if inter, ok := interactions[id]; ok {
				if outcome, ok := data["outcome"].(string); ok && outcome != "" {
					inter.terminal = outcome
				} else {
					inter.terminal = "answered"
				}
			}
		}
	}

	open := turn >= 0
	unresolved := []string{}
	for callID := range calls {
		if !results[callID] {
			unresolved = append(unresolved, callID)
		}
	}
	var pending *MemberRecoveryPending
	if open && step >= 0 && len(unresolved) == 1 {
		callID := unresolved[0]
		var match *interaction
		for _, inter := range interactions {
			if inter.callID == callID {
				match = inter
				break
			}
		}
		if match != nil && blocks[callID] && match.terminal != "allowed-once" {
			siblingUnknown := false
			for blockID := range blocks {
				if blockID != callID && !results[blockID] {
					siblingUnknown = true
					break
				}
			}
			if !siblingUnknown {
				pending = &MemberRecoveryPending{
					Turn: turn, Step: step, CallID: callID,
					Kind: match.kind, Interaction: match.id,
				}
			}
		}
	}
	unknownExternal := open && len(unresolved) > 0 && pending == nil

	kind := RecoveryComplete
	switch {
	case !open:
		if hadEnd && lastEndHadUnknownExternal {
			kind = RecoveryUnknownExternal
		} else {
			kind = RecoveryComplete
		}
	case pending != nil:
		kind = RecoveryPending
	case unknownExternal:
		kind = RecoveryUnknownExternal
	default:
		kind = RecoveryInterrupted
	}
	out := MemberRecovery{
		Kind: kind, Open: open, LastTurn: lastTurn,
		UnresolvedCalls: unresolved, Pending: pending,
		UnknownAtLastEnd: lastEndHadUnknownExternal,
	}
	if turn >= 0 {
		out.Turn = turn
	}
	if step >= 0 {
		out.Step = step
	}
	return out
}

// MemberRecoveryDirective is the bridge-executed decision for one member
// turn dispatch (runGroupMemberTurn's recovery branch): proceed sends the
// prompt, wait skips it because the turn is still live in an interaction,
// fail refuses to replay side effects.
type MemberRecoveryDirective struct {
	Action   string          `json:"action"` // proceed | wait | fail
	Recovery MemberRecovery  `json:"recovery"`
	Code     string          `json:"code,omitempty"`
	Message  string          `json:"message,omitempty"`
}

// DirectMemberRecovery maps the classification to the execution decision,
// including the stopped-with-no-unresolved-calls upgrade (runGroupMemberTurn:
// a user stop can leave a bare turn/start with no side effects to replay).
func DirectMemberRecovery(events []roomEvent, priorStatusStopped bool) MemberRecoveryDirective {
	tail := RecoverMemberTail(events)
	if priorStatusStopped && tail.Kind == RecoveryInterrupted && len(tail.UnresolvedCalls) == 0 {
		tail.Kind = RecoveryComplete
	}
	switch tail.Kind {
	case RecoveryPending:
		return MemberRecoveryDirective{Action: "wait", Recovery: tail}
	case RecoveryUnknownExternal:
		return MemberRecoveryDirective{
			Action: "fail", Recovery: tail,
			Code:    "MEMBER_EXTERNAL_OUTCOME_UNKNOWN",
			Message: "An in-flight external tool outcome was not replayed.",
		}
	case RecoveryInterrupted:
		return MemberRecoveryDirective{
			Action: "fail", Recovery: tail,
			Code:    "MEMBER_TURN_INTERRUPTED",
			Message: "An interrupted member turn was not replayed.",
		}
	}
	return MemberRecoveryDirective{Action: "proceed", Recovery: tail}
}
