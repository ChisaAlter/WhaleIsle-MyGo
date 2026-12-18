package captain

// Turn-end obligation gate, the native port of Wisle's
// vendor/dsh-whale/lib/bots/turn-stopping-gate.js narrowed to the
// needs-you-decision obligation kind. The Host bridge calls CheckTurnEnding
// from its agent/turn-stopping listener with the turn's assistant text; the
// obligations it returns are steered back into the turn as one structured
// message. All gate state is in-memory: turn identity dies with the process,
// so nothing here journals.

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Gate constants, mirroring turn-stopping-gate.js.
const (
	MaxTurnStoppingIntercepts = 3
	TurnStoppingDeadlineMs    = 15000
	MaxTrackedTurns           = 256
)

// TurnObligation is one unpresented blocking decision the bot must surface
// before its turn may end.
type TurnObligation struct {
	ItemUID  string   `json:"itemUid"`
	Number   int      `json:"number"`
	Title    string   `json:"title"`
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// TurnCheck is the gate verdict for one agent/turn-stopping dispatch.
type TurnCheck struct {
	Obligations []TurnObligation `json:"obligations,omitempty"`
	Intercepts  int              `json:"intercepts"`
	Capped      bool             `json:"capped,omitempty"`
}

// turnGateState is the per-(session, turn) interception budget. The frozen id
// set is fixed at the first intercept so obligations created mid-intercept
// never extend the budget (turn-stopping-gate.js selectRemainingFrozenObligations).
type turnGateState struct {
	intercepts int
	firstAt    int64
	frozen     map[string]bool
}

// CheckTurnEnding evaluates the needs-you obligations of one bot session's
// ending turn. sessionID keys the interception budget with turnID; text is
// the turn's assistant text (truncated bridge-side); turnStartedAt is the
// wall-clock ms of the turn/start session event, anchoring "during this
// turn": an item obligates only when the event that opened its blocking
// question (or moved it to needs_you) happened inside this turn. An invalid
// turnStartedAt fails open — a broken input must never loop a turn.
//
// "Presented" is exactly this simple: the turn's assistant text contains the
// item reference `#<number>` (not followed by another digit).
func (s *Service) CheckTurnEnding(sessionID string, turnID int64, turnStartedAt int64, text string, botID string) TurnCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sessionID == "" || botID == "" || turnStartedAt <= 0 {
		return TurnCheck{}
	}
	key := sessionID + "\x00" + strconv.FormatInt(turnID, 10)
	state := s.turnStateLocked(key)
	now := s.now().UnixMilli()
	if state.intercepts >= MaxTurnStoppingIntercepts ||
		(state.firstAt != 0 && now-state.firstAt > TurnStoppingDeadlineMs) {
		return TurnCheck{Intercepts: state.intercepts, Capped: true}
	}
	candidates := s.openNeedsYouLocked(botID, turnStartedAt)
	if state.frozen == nil {
		// The freeze happens at the first non-empty check, exactly like
		// selectRemainingFrozenObligations: a turn whose early checks find
		// nothing can still obligate on obligations created before the next
		// turn-stopping dispatch; once frozen, mid-intercept creations never
		// extend the budget.
		if len(candidates) == 0 {
			return TurnCheck{Intercepts: state.intercepts}
		}
		state.frozen = map[string]bool{}
		for uid := range candidates {
			state.frozen[uid] = true
		}
	}
	var obligations []TurnObligation
	for uid := range state.frozen {
		item, ok := candidates[uid]
		if !ok {
			continue
		}
		if presentedInText(text, item.Number) {
			continue
		}
		obligations = append(obligations, obligationForLocked(s, item))
	}
	if len(obligations) == 0 {
		return TurnCheck{Intercepts: state.intercepts}
	}
	if state.firstAt == 0 {
		state.firstAt = now
	}
	state.intercepts++
	return TurnCheck{Obligations: obligations, Intercepts: state.intercepts}
}

// turnStateLocked returns the per-turn budget state, LRU-bounded at
// MAX_TRACKED_TURNS entries exactly like the Wisle gate.
func (s *Service) turnStateLocked(key string) *turnGateState {
	if s.turnGates == nil {
		s.turnGates = map[string]*turnGateState{}
	}
	if state, ok := s.turnGates[key]; ok {
		// Refresh LRU position.
		delete(s.turnGates, key)
		s.turnGates[key] = state
		return state
	}
	if len(s.turnGates) >= MaxTrackedTurns {
		for oldest := range s.turnGates {
			delete(s.turnGates, oldest)
			break
		}
	}
	state := &turnGateState{}
	s.turnGates[key] = state
	return state
}

// openNeedsYouLocked indexes the bot's items currently blocked on the owner
// whose blocking event happened at or after turnStartedAt. The anchor event
// is the open question event when one exists, else the latest status event
// that moved the item to needs_you — mirroring "moved to needs_you (or
// created with an ask) during this turn".
func (s *Service) openNeedsYouLocked(botID string, turnStartedAt int64) map[string]*Item {
	out := map[string]*Item{}
	for _, uid := range s.order {
		item := s.items[uid]
		if item == nil || item.OwnerBotID != botID || item.Status != StatusNeedsYou {
			continue
		}
		anchor := int64(0)
		if item.QuestionEvent != 0 {
			for _, ev := range s.events[uid] {
				if ev.ID == item.QuestionEvent {
					anchor = ev.CreatedAt
					break
				}
			}
		} else {
			for i := len(s.events[uid]) - 1; i >= 0; i-- {
				ev := s.events[uid][i]
				if ev.Kind != EventStatus {
					continue
				}
				if to, _ := ev.Data["to"].(string); to == StatusNeedsYou {
					anchor = ev.CreatedAt
					break
				}
			}
		}
		if anchor == 0 || anchor < turnStartedAt {
			continue
		}
		out[uid] = item
	}
	return out
}

// obligationForLocked renders one item's obligation with its question and
// option labels for the steered guidance.
func obligationForLocked(s *Service, item *Item) TurnObligation {
	obligation := TurnObligation{
		ItemUID: item.UID,
		Number:  item.Number,
		Title:   item.Title,
	}
	if item.QuestionEvent == 0 {
		return obligation
	}
	for _, ev := range s.events[item.UID] {
		if ev.ID != item.QuestionEvent {
			continue
		}
		if ask, ok := ev.Data["ask"]; ok {
			// The ask reaches here either as the in-memory *Ask or the replayed
			// JSON shape; round-tripping normalizes both.
			if raw, err := json.Marshal(ask); err == nil {
				var structured Ask
				if json.Unmarshal(raw, &structured) == nil {
					var prompts []string
					for _, q := range structured.Questions {
						prompts = append(prompts, q.Prompt)
						for _, opt := range q.Options {
							obligation.Options = append(obligation.Options, opt.Label)
						}
					}
					obligation.Question = strings.Join(prompts, " / ")
				}
			}
		}
		if obligation.Question == "" {
			obligation.Question, _ = ev.Data["text"].(string)
		}
		break
	}
	return obligation
}

// presentedInText is the whole presentation rule: `#<number>` appears in the
// turn's assistant text, not glued to a longer digit run.
func presentedInText(text string, number int) bool {
	if text == "" || number <= 0 {
		return false
	}
	pattern := regexp.MustCompile(`#` + strconv.Itoa(number) + `([^0-9]|$)`)
	return pattern.MatchString(text)
}

// TurnGateReset clears in-memory interception budgets; tests use it to
// isolate scenarios. Production state is ephemeral by design.
func (s *Service) TurnGateReset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turnGates = map[string]*turnGateState{}
}
