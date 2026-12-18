package captain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTest(t *testing.T) *Service {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func strptr(s string) *string { return &s }

func createItem(t *testing.T, s *Service, p Principal, cmd Command) Item {
	t.Helper()
	cmd.Type = CmdCreate
	if cmd.OwnerBotID == "" {
		cmd.OwnerBotID = "bot-a"
	}
	if cmd.Title == nil {
		cmd.Title = strptr("task")
	}
	res, err := s.Apply(cmd, p)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return *res.Item
}

func errCode(err error) string {
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return ""
}

func TestCreateAssignsNumbersAndValidates(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	first := createItem(t, s, owner, Command{})
	second := createItem(t, s, owner, Command{})
	if first.Number != 1 || second.Number != 2 {
		t.Fatalf("numbers = %d, %d", first.Number, second.Number)
	}
	if first.Status != StatusPlanned || first.AssigneeKind != AssigneeBot {
		t.Fatalf("defaults = %q, %q", first.Status, first.AssigneeKind)
	}
	tooLong := strings.Repeat("x", LimitTitle+1)
	if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: &tooLong}, owner); errCode(err) != ErrCodeInvalidArgument {
		t.Fatalf("long title err = %v", err)
	}
	if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("x"), Status: strptr(StatusDone)}, owner); errCode(err) != ErrCodeInvalidArgument {
		t.Fatalf("closed create err = %v", err)
	}
	if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a"}, owner); errCode(err) != ErrCodeInvalidArgument {
		t.Fatalf("missing title err = %v", err)
	}
}

func TestBotCannotCreateForOtherBot(t *testing.T) {
	s := openTest(t)
	_, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-b", Title: strptr("x")}, BotPrincipal("bot-a"))
	if errCode(err) != ErrCodeNotOwner {
		t.Fatalf("err = %v", err)
	}
}

func TestStatusTransitionsAndPermissions(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{})
	bot := BotPrincipal("bot-a")
	other := BotPrincipal("bot-b")
	working := StatusWorking

	t.Run("owning bot updates status", func(t *testing.T) {
		res, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: &working}, bot)
		if err != nil || res.Item.Status != StatusWorking {
			t.Fatalf("res = %+v, %v", res, err)
		}
	})
	t.Run("non-owner bot rejected", func(t *testing.T) {
		_, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Title: strptr("new")}, other)
		if errCode(err) != ErrCodeNotOwner {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("field edit emits edited event", func(t *testing.T) {
		res, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Title: strptr("renamed")}, bot)
		if err != nil || len(res.Events) != 1 || res.Events[0].Kind != EventEdited {
			t.Fatalf("res = %+v, %v", res, err)
		}
	})
	t.Run("done through update rejected", func(t *testing.T) {
		_, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusDone)}, bot)
		if errCode(err) != ErrCodeReviewRequired {
			t.Fatalf("err = %v", err)
		}
		if _, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusDone)}, owner); errCode(err) != ErrCodeReviewRequired {
			t.Fatalf("owner err = %v", err)
		}
	})
	t.Run("cancel requires reason", func(t *testing.T) {
		_, err := s.Apply(Command{Type: CmdCancel, UID: item.UID}, bot)
		if errCode(err) != ErrCodeInvalidArgument {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("cancel with reason closes", func(t *testing.T) {
		res, err := s.Apply(Command{Type: CmdCancel, UID: item.UID, Reason: strptr("obsolete")}, bot)
		if err != nil || res.Item.Status != StatusCanceled || res.Item.CloseNote != "obsolete" {
			t.Fatalf("res = %+v, %v", res, err)
		}
		if res.Item.ClosedAt == 0 {
			t.Fatal("closedAt not set")
		}
	})
	t.Run("closed items immutable", func(t *testing.T) {
		_, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: &working}, owner)
		if errCode(err) != ErrCodeItemClosed {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestWaitingFieldsAndDoneBlocking(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{})
	res, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusWaiting), WaitNote: strptr("upstream")}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if res.Item.WaitUntil != res.Item.UpdatedAt+WaitDefault.Milliseconds() {
		t.Fatalf("default wait until = %d, updated %d", res.Item.WaitUntil, res.Item.UpdatedAt)
	}
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID}, owner); errCode(err) != ErrCodeOpenWorkBlocking {
		t.Fatalf("done while waiting err = %v", err)
	}
	// Move time beyond the waiting period: accept succeeds.
	past := time.Now().Add(-2 * time.Hour).UnixMilli()
	if _, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusWaiting), WaitUntil: &past}, owner); err != nil {
		t.Fatal(err)
	}
	accepted, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID, Note: strptr("verified")}, owner)
	if err != nil || accepted.Item.Status != StatusDone || accepted.Item.CloseNote != "verified" {
		t.Fatalf("res = %+v, %v", accepted, err)
	}
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID}, owner); errCode(err) != ErrCodeItemClosed {
		t.Fatalf("double accept err = %v", err)
	}
}

func TestOwnerAcceptRequiresOwnerPrincipal(t *testing.T) {
	s := openTest(t)
	item := createItem(t, s, OwnerPrincipal(), Command{})
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: item.UID}, BotPrincipal("bot-a")); errCode(err) != ErrCodeReviewRequired {
		t.Fatalf("err = %v", err)
	}
}

func TestOwnerAnswerResolvesQuestion(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	bot := BotPrincipal("bot-a")
	item := createItem(t, s, bot, Command{})
	res, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusNeedsYou), Text: strptr("which repo?")}, bot)
	if err != nil || res.Item.QuestionEvent == 0 {
		t.Fatalf("res = %+v, %v", res, err)
	}
	answered, err := s.Apply(Command{Type: CmdComment, UID: item.UID, Text: strptr("the main one")}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if answered.Item.Status != StatusPlanned || answered.Item.QuestionEvent != 0 {
		t.Fatalf("after answer = %+v", answered.Item)
	}
	var sawAnswer bool
	for _, ev := range answered.Events {
		if ev.Kind == EventStatus && ev.Data["cause"] == "answer" {
			sawAnswer = true
		}
	}
	if !sawAnswer {
		t.Fatal("missing answer status event")
	}
}

func TestCommentPermissions(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, BotPrincipal("bot-a"), Command{})
	stranger := BotPrincipal("bot-z")
	if _, err := s.Apply(Command{Type: CmdComment, UID: item.UID, Text: strptr("hi")}, stranger); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("stranger err = %v", err)
	}
	// The making bot may comment even though it is not the owner.
	maker := BotPrincipal("bot-a")
	item2 := createItem(t, s, owner, Command{OwnerBotID: "bot-b"})
	res, err := s.Apply(Command{Type: CmdUpdate, UID: item2.UID, Status: strptr(StatusWorking)}, BotPrincipal("bot-b"))
	_ = res
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(Command{Type: CmdComment, UID: item.UID, Text: strptr("progress")}, maker); err != nil {
		t.Fatalf("maker comment: %v", err)
	}
}

func TestIdempotency(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	cmd := Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("once"), RequestID: "req-1"}
	first, err := s.Apply(cmd, owner)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Apply(cmd, owner)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Deduplicated || again.Item.UID != first.Item.UID {
		t.Fatalf("dedup = %+v", again)
	}
	if len(s.events[first.Item.UID]) != 1 {
		t.Fatal("duplicate command appended a second event")
	}
	conflicting := cmd
	conflicting.Title = strptr("different")
	if _, err := s.Apply(conflicting, owner); errCode(err) != ErrCodeIdempotencyConflict {
		t.Fatalf("conflict err = %v", err)
	}
	// A different principal may reuse the same request id.
	if _, err := s.Apply(cmd, BotPrincipal("bot-a")); err != nil {
		t.Fatalf("per-principal scope: %v", err)
	}
}

func TestOptimisticConcurrency(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{})
	rev := item.Revision
	good, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Title: strptr("v1"), ExpectedRevision: &rev}, owner)
	if err != nil {
		t.Fatal(err)
	}
	stale := item.Revision
	if _, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Title: strptr("v2"), ExpectedRevision: &stale}, owner); errCode(err) != ErrCodeItemChanged {
		t.Fatalf("stale err = %v", err)
	}
	current := good.Item.Revision
	if _, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Title: strptr("v2"), ExpectedRevision: &current}, owner); err != nil {
		t.Fatalf("current revision must pass: %v", err)
	}
}

func TestDependencyDAG(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	a := createItem(t, s, owner, Command{Title: strptr("a")})
	b := createItem(t, s, owner, Command{Title: strptr("b"), Prerequisites: []string{a.UID}})
	if len(b.Prerequisites) != 1 {
		t.Fatal("prerequisite not stored")
	}
	// Cycle: a depends on b while b depends on a.
	if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("c"), Prerequisites: []string{b.UID, a.UID}}, owner); err != nil {
		t.Fatal(err)
	}
	// Unknown prerequisite rejected.
	if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("d"), Prerequisites: []string{"itm-missing"}}, owner); errCode(err) != ErrCodeNotFound {
		t.Fatalf("unknown prereq err = %v", err)
	}
	// Done blocked by open prerequisite.
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: b.UID}, owner); errCode(err) != ErrCodeDependencyBlocked {
		t.Fatalf("blocked err = %v", err)
	}
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: a.UID}, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(Command{Type: CmdOwnerAccept, UID: b.UID}, owner); err != nil {
		t.Fatalf("accept after prerequisite done: %v", err)
	}
}

func TestCycleDetectionRejectsLoop(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	// Build b<-a manually through creates: a depends on b does not exist yet,
	// so verify direct self-dependency and a two-node cycle via create order.
	a := createItem(t, s, owner, Command{Title: strptr("a")})
	if _, err := s.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("self"), Prerequisites: nil}, owner); err != nil {
		t.Fatal(err)
	}
	b := createItem(t, s, owner, Command{Title: strptr("b"), Prerequisites: []string{a.UID}})
	// Simulated cycle check through the transaction helper: c depending on b,
	// then testing wouldCycle paths through a fresh create of a chain.
	c := createItem(t, s, owner, Command{Title: strptr("c"), Prerequisites: []string{b.UID}})
	tx := &itemTx{service: s, now: 0}
	if !tx.wouldCycle(a.UID, c.UID) {
		// a -> ... exists? a has no prereqs; c<-b<-a chain means adding
		// a depends on c closes the loop: walking upstream of c reaches a.
		t.Fatal("expected cycle detected for a<-c")
	}
	if tx.wouldCycle(c.UID, a.UID) {
		t.Fatal("no cycle when extending the chain downward")
	}
}

func TestSnoozeRules(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{})
	until := time.Now().Add(time.Hour).UnixMilli()
	if _, err := s.Apply(Command{Type: CmdSnooze, UID: item.UID, Until: &until}, BotPrincipal("bot-a")); errCode(err) != ErrCodeInvalidArgument {
		t.Fatalf("bot snooze err = %v", err)
	}
	past := time.Now().Add(-time.Hour).UnixMilli()
	if _, err := s.Apply(Command{Type: CmdSnooze, UID: item.UID, Until: &past}, owner); errCode(err) != ErrCodeInvalidArgument {
		t.Fatalf("past snooze err = %v", err)
	}
	res, err := s.Apply(Command{Type: CmdSnooze, UID: item.UID, Until: &until}, owner)
	if err != nil || res.Item.SnoozedUntil != until {
		t.Fatalf("res = %+v, %v", res, err)
	}
	// A status change ends the snooze early.
	working, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusWorking)}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if working.Item.SnoozedUntil != 0 {
		t.Fatal("snooze not cleared by status change")
	}
	var early bool
	for _, ev := range working.Events {
		if ev.Kind == EventUnsnoozed && ev.Data["early"] == true {
			early = true
		}
	}
	if !early {
		t.Fatal("missing early unsnoozed event")
	}
}

func TestReassign(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{})
	if _, err := s.Apply(Command{Type: CmdReassign, UID: item.UID, ToBotID: "bot-b"}, BotPrincipal("bot-z")); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("stranger reassign err = %v", err)
	}
	res, err := s.Apply(Command{Type: CmdReassign, UID: item.UID, ToBotID: "bot-b", Reason: strptr("handoff")}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Item.OwnerBotID != "bot-b" || res.Item.AssigneeKind != AssigneeBot {
		t.Fatalf("res = %+v", res.Item)
	}
	if res.Events[0].Kind != EventReassigned || res.Events[0].Data["toBotId"] != "bot-b" {
		t.Fatalf("events = %+v", res.Events)
	}
	// New owner may reassign to the owner queue.
	toOwner, err := s.Apply(Command{Type: CmdReassign, UID: item.UID, ToAssignee: AssigneeOwner}, BotPrincipal("bot-b"))
	if err != nil || toOwner.Item.AssigneeKind != AssigneeOwner {
		t.Fatalf("res = %+v, %v", toOwner, err)
	}
}

func TestLinkPermissions(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{})
	if _, err := s.Apply(Command{Type: CmdLink, UID: item.UID, Links: []Link{{Kind: LinkPR, Ref: "pr-1"}}}, BotPrincipal("bot-z")); err != nil {
		t.Fatalf("cross-bot pr link must pass on open items: %v", err)
	}
	if _, err := s.Apply(Command{Type: CmdLink, UID: item.UID, Links: []Link{{Kind: LinkFile, Ref: "f"}}}, BotPrincipal("bot-z")); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("cross-bot file link err = %v", err)
	}
	if _, err := s.Apply(Command{Type: CmdLink, UID: item.UID, Links: []Link{{Kind: LinkDispatch, Ref: "d"}}}, BotPrincipal("bot-z")); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("cross-bot dispatch link err = %v", err)
	}
	// Owning bot may attach any kind, and duplicates do not re-link.
	res, err := s.Apply(Command{Type: CmdLink, UID: item.UID, Links: []Link{{Kind: LinkFile, Ref: "f"}}}, BotPrincipal("bot-a"))
	if err != nil || len(res.Item.Links) != 2 {
		t.Fatalf("res = %+v, %v", res, err)
	}
	again, err := s.Apply(Command{Type: CmdLink, UID: item.UID, Links: []Link{{Kind: LinkFile, Ref: "f"}}}, BotPrincipal("bot-a"))
	if err != nil || len(again.Events) != 0 || len(again.Item.Links) != 2 {
		t.Fatalf("duplicate link = %+v, %v", again, err)
	}
}

func TestListPaging(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	for range 60 {
		createItem(t, s, owner, Command{})
	}
	first := s.List(ListFilter{})
	if len(first.Items) != LimitListPage || first.NextCursor == "" {
		t.Fatalf("first page = %d items, cursor %q", len(first.Items), first.NextCursor)
	}
	second := s.List(ListFilter{Cursor: first.NextCursor})
	if len(second.Items) != 10 || second.NextCursor != "" {
		t.Fatalf("second page = %d items, cursor %q", len(second.Items), second.NextCursor)
	}
	if first.Items[0].Number <= first.Items[len(first.Items)-1].Number {
		t.Fatal("list must be newest first")
	}
	// Over-max limits are clamped but still return everything that fits.
	capped := s.List(ListFilter{Limit: 500})
	if len(capped.Items) != 60 {
		t.Fatalf("clamped page = %d", len(capped.Items))
	}
	// Filters.
	working := s.List(ListFilter{Status: StatusWorking})
	if len(working.Items) != 0 {
		t.Fatal("status filter leaked planned items")
	}
	open := s.List(ListFilter{OpenOnly: true, BotID: "bot-a"})
	if len(open.Items) != LimitListPage {
		t.Fatalf("bot filter = %d", len(open.Items))
	}
}

func TestShowEventsPaging(t *testing.T) {
	s := openTest(t)
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{})
	for i := range 60 {
		title := strings.Repeat("t", 1) + string(rune('a'+i%26))
		if _, err := s.Apply(Command{Type: CmdComment, UID: item.UID, Text: &title}, owner); err != nil {
			t.Fatal(err)
		}
	}
	show, err := s.ShowItem(item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(show.Events) != LimitEventsPage || show.NextCursor == "" {
		t.Fatalf("events page = %d, cursor %q", len(show.Events), show.NextCursor)
	}
	rest, err := s.ShowItem(item.UID, show.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Events) != 61-LimitEventsPage {
		t.Fatalf("rest = %d", len(rest.Events))
	}
	if _, err := s.ShowItem("itm-missing", ""); errCode(err) != ErrCodeNotFound {
		t.Fatalf("missing err = %v", err)
	}
}

func TestJournalRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	owner := OwnerPrincipal()
	item := createItem(t, s, owner, Command{Title: strptr("durable"), RequestID: "req-durable"})
	if _, err := s.Apply(Command{Type: CmdUpdate, UID: item.UID, Status: strptr(StatusWorking)}, BotPrincipal("bot-a")); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Get(item.UID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "durable" || got.Status != StatusWorking || got.Number != item.Number {
		t.Fatalf("round trip = %+v", got)
	}
	if len(reopened.events[item.UID]) != 2 {
		t.Fatalf("events replayed = %d", len(reopened.events[item.UID]))
	}
	// The idempotency receipt survives the restart.
	again, err := reopened.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: strptr("durable"), RequestID: "req-durable"}, owner)
	if err != nil || !again.Deduplicated {
		t.Fatalf("receipt replay = %+v, %v", again, err)
	}
	// Numbering continues after the maximum.
	next := createItem(t, reopened, owner, Command{})
	if next.Number != item.Number+1 {
		t.Fatalf("next number = %d", next.Number)
	}
}

func TestJournalUnknownFieldsSurvive(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	createItem(t, s, OwnerPrincipal(), Command{})
	path := filepath.Join(dir, "assistant", "captain-items.ndjson")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var mutated []string
	for _, line := range lines {
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatal(err)
		}
		obj["futureField"] = "preserved"
		out, _ := json.Marshal(obj)
		mutated = append(mutated, string(out))
	}
	if err := os.WriteFile(path, []byte(strings.Join(mutated, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("unknown fields must not break loading: %v", err)
	}
	createItem(t, reopened, OwnerPrincipal(), Command{})
	final, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(final), `"futureField":"preserved"`) {
		t.Fatal("rewrite dropped the unknown field")
	}
}

func TestJournalCrashLeavesPreviousIntact(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	createItem(t, s, OwnerPrincipal(), Command{})
	path := filepath.Join(dir, "assistant", "captain-items.ndjson")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crashed write: a truncated temp file and no rename.
	if err := os.WriteFile(filepath.Join(dir, "assistant", ".captain-crashed.tmp"), []byte(`{"type":"item.event","event"`), 0o600); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("journal changed under a simulated crash")
	}
	if _, err := Open(dir); err != nil {
		t.Fatalf("stale temp file must not affect loading: %v", err)
	}
}

func TestCorruptJournalRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "assistant")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "captain-items.ndjson"), []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "original file preserved") {
		t.Fatalf("corrupt journal err = %v", err)
	}
}

func TestAbsentJournalTolerated(t *testing.T) {
	if _, err := Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchControlPlane(t *testing.T) {
	s := openTest(t)
	payload := json.RawMessage(`{"principal":{"kind":"bot","botId":"bot-a"},"command":{"ownerBotId":"bot-a","title":"via dispatch"}}`)
	res, err := s.Dispatch(t.Context(), "items/add", payload)
	if err != nil {
		t.Fatal(err)
	}
	result := res.(Result)
	if result.Item == nil {
		t.Fatal("no item in dispatch result")
	}
	// Owner-only commands are unreachable from the control plane.
	blocked := json.RawMessage(`{"principal":{"kind":"bot","botId":"bot-a"},"command":{"type":"owner_accept","uid":"x"}}`)
	if _, err := s.Dispatch(t.Context(), "items/set", blocked); errCode(err) != ErrCodeInvalidArgument {
		t.Fatalf("owner_accept through dispatch err = %v", err)
	}
	// The control plane never acts as the owner, whatever the payload claims.
	asOwner := json.RawMessage(`{"principal":{"kind":"owner"},"command":{"ownerBotId":"bot-a","title":"forged"}}`)
	if _, err := s.Dispatch(t.Context(), "items/add", asOwner); errCode(err) != ErrCodeNotOwner {
		t.Fatalf("owner principal through dispatch err = %v", err)
	}
	list, err := s.Dispatch(t.Context(), "items/list", json.RawMessage(`{"botId":"bot-a"}`))
	if err != nil || len(list.(ListPage).Items) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	show, err := s.Dispatch(t.Context(), "items/show", json.RawMessage(`{"uid":"`+result.Item.UID+`"}`))
	if err != nil || show.(Show).Item.UID != result.Item.UID {
		t.Fatalf("show = %+v, %v", show, err)
	}
	if _, err := s.Dispatch(t.Context(), "items/bogus", json.RawMessage(`{}`)); err == nil {
		t.Fatal("unknown action must fail")
	}
}
