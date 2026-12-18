package captain

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Turn-end gate tests: obligation computation, presentation rule, frozen id
// set, intercept cap/deadline, LRU bound and scoping.

// gateFixture creates a bot item moved to needs_you with an ask at the
// service's current clock and returns the item plus the anchor time.
func gateFixture(t *testing.T, s *Service, botID string, withAsk bool) Item {
	t.Helper()
	status := StatusNeedsYou
	cmd := Command{
		OwnerBotID: botID,
		Title:      strptr("decide me"),
		Status:     &status,
		Text:       strptr("plain question text"),
	}
	if withAsk {
		cmd.Ask = &Ask{Questions: []AskQuestion{{
			Prompt:  "which approach?",
			Options: []AskOption{{Label: "alpha"}, {Label: "beta"}},
		}}}
	}
	return createItem(t, s, BotPrincipal(botID), cmd)
}

func TestTurnGateObligationForUnpresentedDecision(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	item := gateFixture(t, s, "bot-a", true)
	check := s.CheckTurnEnding("sess-1", 1, started, "wrapping up now", "bot-a")
	if len(check.Obligations) != 1 {
		t.Fatalf("obligations = %+v", check.Obligations)
	}
	ob := check.Obligations[0]
	if ob.ItemUID != item.UID || ob.Number != item.Number {
		t.Fatalf("obligation item = %+v", ob)
	}
	if ob.Question != "which approach?" {
		t.Fatalf("question = %q", ob.Question)
	}
	if len(ob.Options) != 2 || ob.Options[0] != "alpha" {
		t.Fatalf("options = %v", ob.Options)
	}
	if check.Intercepts != 1 {
		t.Fatalf("intercepts = %d", check.Intercepts)
	}
}

func TestTurnGatePresentedByNumberMention(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	gateFixture(t, s, "bot-a", true)
	texts := []string{
		"please decide #1 before I continue",
		"see #1.",
		"(#1)",
	}
	for _, text := range texts {
		check := s.CheckTurnEnding("sess-"+text, 1, started, text, "bot-a")
		if len(check.Obligations) != 0 {
			t.Fatalf("%q must count as presented: %+v", text, check.Obligations)
		}
	}
	// A longer digit run is not a mention of #1.
	check := s.CheckTurnEnding("sess-other", 1, started, "tracked in #12 and #100", "bot-a")
	if len(check.Obligations) != 1 {
		t.Fatalf("#12 must not present #1: %+v", check.Obligations)
	}
}

func TestTurnGateIgnoresOtherBotsAndOtherTurns(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	gateFixture(t, s, "bot-a", true)
	// bot-b's own check never sees bot-a's item.
	if check := s.CheckTurnEnding("sess-1", 1, started, "done", "bot-b"); len(check.Obligations) != 0 {
		t.Fatalf("other bot obligations = %+v", check.Obligations)
	}
	// The same bot in a turn that started after the transition sees nothing:
	// the blocking event did not happen during that turn.
	later := started + 60000
	if check := s.CheckTurnEnding("sess-1", 2, later, "done", "bot-a"); len(check.Obligations) != 0 {
		t.Fatalf("later-turn obligations = %+v", check.Obligations)
	}
}

func TestTurnGatePlainNeedsYouWithoutAskObligates(t *testing.T) {
	s := openTest(t)
	item := createItem(t, s, BotPrincipal("bot-a"), Command{})
	started := s.now().UnixMilli()
	status := StatusNeedsYou
	if _, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: &status}, BotPrincipal("bot-a")); err != nil {
		t.Fatal(err)
	}
	check := s.CheckTurnEnding("sess-1", 1, started, "done", "bot-a")
	if len(check.Obligations) != 1 {
		t.Fatalf("plain needs_you must obligate: %+v", check.Obligations)
	}
	if check.Obligations[0].Question != "" {
		t.Fatalf("no ask means no structured question: %q", check.Obligations[0].Question)
	}
}

func TestTurnGateCapFreezesAndExpires(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	gateFixture(t, s, "bot-a", true)
	// Three intercepts hit the hard cap.
	for round := 1; round <= MaxTurnStoppingIntercepts; round++ {
		check := s.CheckTurnEnding("sess-1", 1, started, "still nothing", "bot-a")
		if len(check.Obligations) != 1 {
			t.Fatalf("round %d obligations = %+v", round, check.Obligations)
		}
		if check.Intercepts != round {
			t.Fatalf("round %d intercepts = %d", round, check.Intercepts)
		}
		// A fresh obligation created mid-intercept must never join the frozen set.
		gateFixture(t, s, "bot-a", true)
	}
	if check := s.CheckTurnEnding("sess-1", 1, started, "still nothing", "bot-a"); !check.Capped || len(check.Obligations) != 0 {
		t.Fatalf("cap must end interception: %+v", check)
	}
}

func TestTurnGateDeadlineExpires(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	gateFixture(t, s, "bot-a", true)
	base := s.now()
	now := base
	s.now = func() time.Time { return now }
	if check := s.CheckTurnEnding("sess-1", 1, started, "nothing", "bot-a"); len(check.Obligations) != 1 {
		t.Fatalf("first check = %+v", check)
	}
	now = base.Add(time.Duration(TurnStoppingDeadlineMs+1) * time.Millisecond)
	check := s.CheckTurnEnding("sess-1", 1, started, "nothing", "bot-a")
	if !check.Capped || len(check.Obligations) != 0 {
		t.Fatalf("deadline must end interception: %+v", check)
	}
}

func TestTurnGateAnsweredDropsOutMidTurn(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	item := gateFixture(t, s, "bot-a", true)
	if check := s.CheckTurnEnding("sess-1", 1, started, "nothing", "bot-a"); len(check.Obligations) != 1 {
		t.Fatalf("first check = %+v", check)
	}
	// The owner answers between intercepts; the frozen set entry drops out.
	if _, err := s.Apply(Command{Type: CmdComment, UID: item.UID, Text: strptr("go with alpha")}, OwnerPrincipal()); err != nil {
		t.Fatal(err)
	}
	check := s.CheckTurnEnding("sess-1", 1, started, "nothing", "bot-a")
	if len(check.Obligations) != 0 {
		t.Fatalf("answered item must drop out: %+v", check.Obligations)
	}
	if check.Intercepts != 1 {
		t.Fatalf("a satisfied turn never spends further intercepts: %d", check.Intercepts)
	}
}

func TestTurnGateFailsOpenOnInvalidInput(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	gateFixture(t, s, "bot-a", true)
	if check := s.CheckTurnEnding("", 1, started, "nothing", "bot-a"); len(check.Obligations) != 0 {
		t.Fatalf("empty session must fail open")
	}
	if check := s.CheckTurnEnding("sess-1", 1, 0, "nothing", "bot-a"); len(check.Obligations) != 0 {
		t.Fatalf("missing turn start must fail open")
	}
	if check := s.CheckTurnEnding("sess-1", 1, started, "nothing", ""); len(check.Obligations) != 0 {
		t.Fatalf("empty bot must fail open")
	}
}

func TestTurnGateLRUBound(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	for i := 0; i < MaxTrackedTurns+20; i++ {
		s.CheckTurnEnding(fmt.Sprintf("sess-%d", i), 1, started, "", "bot-a")
	}
	s.mu.Lock()
	size := len(s.turnGates)
	s.mu.Unlock()
	if size > MaxTrackedTurns {
		t.Fatalf("tracked turns = %d, want <= %d", size, MaxTrackedTurns)
	}
}

func TestTurnGateTextTruncatedServerSide(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	gateFixture(t, s, "bot-a", true)
	huge := strings.Repeat("x", 20000) + " #1"
	// The dispatch action truncates to the final 16000 chars; the mention
	// sits at the very end so it survives truncation.
	payload := fmt.Sprintf(`{"sessionId":"s","turn":1,"turnStartedAt":%d,"text":%q}`, started, huge)
	out, err := s.DispatchBridged(t.Context(), "turn/check", BotPrincipal("bot-a"), []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	check := out.(TurnCheck)
	if len(check.Obligations) != 0 {
		t.Fatalf("mention at the truncation tail must count: %+v", check.Obligations)
	}
}

func TestTurnGateUnknownSessionNoState(t *testing.T) {
	s := openTest(t)
	check := s.CheckTurnEnding("never-seen", 9, s.now().UnixMilli(), "", "bot-a")
	if len(check.Obligations) != 0 || check.Intercepts != 0 {
		t.Fatalf("unknown session = %+v", check)
	}
}

func TestTurnGateDispatchRequiresBotPrincipal(t *testing.T) {
	s := openTest(t)
	_, err := s.Dispatch(t.Context(), "turn/check", []byte(`{"sessionId":"s","turn":1,"turnStartedAt":1}`))
	if errCode(err) != ErrCodeNotOwner {
		t.Fatalf("control-plane err = %v", err)
	}
}

func TestTurnGateFreezeAtFirstNonEmptyCheck(t *testing.T) {
	s := openTest(t)
	started := s.now().UnixMilli()
	// First check finds nothing and must not freeze the empty set: an
	// obligation created before the next dispatch of the same turn still gates.
	if check := s.CheckTurnEnding("sess-1", 1, started, "nothing yet", "bot-a"); len(check.Obligations) != 0 {
		t.Fatalf("empty check = %+v", check.Obligations)
	}
	gateFixture(t, s, "bot-a", true)
	check := s.CheckTurnEnding("sess-1", 1, started, "nothing yet", "bot-a")
	if len(check.Obligations) != 1 {
		t.Fatalf("late-created obligation must gate: %+v", check.Obligations)
	}
}
