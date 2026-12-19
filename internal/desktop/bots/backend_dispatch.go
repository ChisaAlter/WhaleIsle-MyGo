package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// SessionlessAction reports whether one bridge action is infrastructure the
// overlay polls outside any bot session — the catalog cache feed, the plan
// and drain polls, and the anonymous webhook forward. The install-server
// envelope admits exactly these without a session id; everything else keeps
// requiring one so a sessionless caller cannot reach bot-scoped data.
func SessionlessAction(action string) bool {
	switch action {
	case "catalog", "plan/next", "plan/settle", "drain/pending", "routine/trigger":
		return true
	}
	return false
}

// DispatchBridged is the /desktop/bots control-plane entry. The calling bot
// is always the principal derived from the authenticated session id — never
// a payload field. Actions are read-mostly prompt/guard facts plus the
// memory tool writes; everything the bridge needs is assembled here so the
// JavaScript overlay stays rule-free.
//
// The sessionless actions (SessionlessAction) carry no bot principal — the
// catalog is the bridge's cache feed, not bot-scoped data, the same exposure
// the vendored plugin gives every plugin through its in-process scope. Every
// other action requires the derived bot.
func (b *Backend) DispatchBridged(ctx context.Context, action, botID string, payload json.RawMessage) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if action == "catalog" {
		// The bridge's revision-keyed cache snapshot: exactly the fields the
		// prompt sections, model routing and guard need, nothing else.
		type entry struct {
			Capabilities Capabilities `json:"capabilities"`
			Model        Model        `json:"model"`
			ID           string       `json:"id"`
			Kind         string       `json:"kind"`
			SessionID    string       `json:"sessionId"`
			Name         string       `json:"name"`
			Title        string       `json:"title"`
			Description  string       `json:"description"`
			MemberBotIDs []string     `json:"memberBotIds,omitempty"`
			// Objective/intent fields feed the bridge's goal reconcile loop
			// (objective.js registerObjective); memoryReview gates the tick.
			Objective          string `json:"objective,omitempty"`
			ObjectiveMaxRounds int    `json:"objectiveMaxRounds,omitempty"`
			ObjectiveControl   string `json:"objectiveControl,omitempty"`
			MemoryReview       bool   `json:"memoryReview"`
			Hidden             bool   `json:"hidden"`
		}
		entries := []entry{}
		for _, candidate := range b.svc.Items() {
			entries = append(entries, entry{
				Capabilities:       candidate.Capabilities,
				Model:              candidate.Model,
				ID:                 candidate.ID,
				Kind:               candidate.Kind,
				SessionID:          candidate.SessionID,
				Name:               candidate.Name,
				Title:              candidate.Title,
				Description:        candidate.Description,
				MemberBotIDs:       candidate.MemberBotIDs,
				Objective:          candidate.Objective,
				ObjectiveMaxRounds: candidate.ObjectiveMaxRounds,
				ObjectiveControl:   candidate.ObjectiveControl,
				MemoryReview:       candidate.MemoryReview,
				Hidden:             candidate.Hidden,
			})
		}
		return map[string]any{
			"revision": b.revision(),
			"items":    entries,
		}, nil
	}
	if action == "plan/next" {
		// Sessionless execution scan (like drain/pending): the bridge's
		// plan poll is infrastructure, not bot-scoped data.
		executables, err := b.svc.PlanNext()
		if err != nil {
			return nil, err
		}
		if executables == nil {
			executables = []PlanExecutable{}
		}
		return map[string]any{"steps": executables}, nil
	}
	if action == "plan/settle" {
		// Sessionless settle report from the bridge executor. The reviewable
		// gate runs here: a completed member turn whose item is not in a
		// reviewable state cannot verify doneMeans and fails honestly.
		var in struct {
			PlanID  string `json:"planId"`
			StepID  string `json:"stepId"`
			Epoch   int    `json:"epoch"`
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		success := in.Success
		errorText := in.Error
		if success {
			if plan, ok := b.svc.RoomPlanByID(strings.TrimSpace(in.PlanID)); ok {
				for _, step := range plan.Steps {
					if step.ID != strings.TrimSpace(in.StepID) {
						continue
					}
					if reviewable, why := planStepReviewable(b.Captain, step.ItemUID); !reviewable {
						success = false
						errorText = "member turn completed but the step item is not reviewable: " + why
					}
				}
			}
		}
		plan, err := b.svc.SettlePlanStepOutcome(strings.TrimSpace(in.PlanID), strings.TrimSpace(in.StepID), in.Epoch, success, errorText)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "status": plan.Status}, nil
	}
	if action == "drain/pending" {

		// Sessionless like catalog: the drain poll lists seam-originated
		// wakes for every bot — the same in-process scope exposure the
		// plugin gives its own drain loop.
		return map[string]any{"rows": b.svc.DrainPending()}, nil
	}
	if action == "routine/trigger" {
		// Sessionless webhook forward: the hook endpoint is anonymous by
		// design (control-plane.js:797-807), so the token inside the payload
		// is the only credential — validated constant-time in WebhookTrigger.
		var in struct {
			RoutineID string `json:"routineId"`
			Token     string `json:"token"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		status, err := b.WebhookTrigger(strings.TrimSpace(in.RoutineID), in.Token)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": status}, nil
	}
	item, ok := b.svc.Item(botID)
	if !ok {
		return nil, wrapSentinel(ErrNotFound, "bot %s", botID)
	}
	switch action {
	case "persona":
		// The dshbot:persona section pieces. The bridge freezes the memory
		// snapshot per live agent (lib/index.js:560-566) and joins the parts
		// in the documented order: identity line, persona, Notes, About the
		// user.
		snapshot, err := b.memorySnapshotForPrompt(botID)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"botId":       botID,
			"displayName": BotDisplayName(&item, "Bot"),
			"persona":     PersonaText(b.svc.Items(), item.SessionID),
			"memory":      snapshot,
		}, nil

	case "teammates":
		return map[string]any{
			"text": BuildAgentDirectoryPrompt(b.svc.Items(), botID),
		}, nil

	case "capabilities":
		return map[string]any{
			"text": CapabilitiesSectionText(&item),
		}, nil

	case "guard/check":
		// tools.guard evaluation (capabilities.js:31-45), available for tests
		// and future async enforcement points. The runtime guard itself is
		// synchronous, so the bridge enforces from its catalog cache with the
		// same CapabilityDenial rule.
		var in struct {
			Name      string `json:"name"`
			SkillName string `json:"skillName"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, err
			}
		}
		deny := CapabilityDenial(item, strings.TrimSpace(in.Name), strings.TrimSpace(in.SkillName))
		return map[string]any{"deny": deny}, nil

	case "memory/apply":
		var in struct {
			Ops []MemoryOp `json:"ops"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if len(in.Ops) == 0 {
			return nil, errors.New("memory ops are required")
		}
		return b.ApplyMemoryTool(botID, in.Ops)

	case "inbox/section":
		// The dshbot:inbox section body (order 21), prefetched by the bridge
		// like the persona pieces because section text is synchronous.
		return map[string]any{"text": b.svc.InboxSectionText(botID)}, nil

	case "a2a/send":
		var in struct {
			TargetID string `json:"targetId"`
			Text     string `json:"text"`
			Priority bool   `json:"priority"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return b.svc.SendA2AMessage(botID, strings.TrimSpace(in.TargetID), in.Text, in.Priority)

	case "a2a/delegate":
		var in struct {
			TargetID        string   `json:"targetId"`
			Task            string   `json:"task"`
			Constraints     []string `json:"constraints"`
			SuccessCriteria string   `json:"successCriteria"`
			IdempotencyKey  string   `json:"idempotencyKey"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return b.svc.DelegateTask(botID, strings.TrimSpace(in.TargetID), in.Task, in.Constraints, in.SuccessCriteria, in.IdempotencyKey)

	case "a2a/update-task":
		var in struct {
			TaskID  string `json:"taskId"`
			Status  string `json:"status"`
			Summary string `json:"summary"`
			Error   string `json:"error"`
			Turn    int    `json:"turn"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return b.svc.UpdateTask(botID, strings.TrimSpace(in.TaskID), in.Status, in.Summary, in.Error, item.SessionID, in.Turn)

	case "a2a/list-tasks":
		var in struct {
			TaskID string `json:"taskId"`
			Status string `json:"status"`
			Limit  int    `json:"limit"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, err
			}
		}
		return b.svc.ListTasks(botID, strings.TrimSpace(in.TaskID), strings.TrimSpace(in.Status), in.Limit), nil

	case "a2a/notify-result":
		var in struct {
			TargetBotID string   `json:"targetBotId"`
			Keys        []string `json:"keys"`
			Accepted    bool     `json:"accepted"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		target := strings.TrimSpace(in.TargetBotID)
		if target == "" {
			return nil, invalid("target bot id")
		}
		if err := b.svc.NotifyWakeResult(target, in.Keys, in.Accepted, botID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "inbox/claim":
		var in struct {
			Turn int `json:"turn"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if in.Turn <= 0 {
			return nil, invalid("turn")
		}
		return b.svc.ClaimTurn(botID, item.SessionID, in.Turn)

	case "inbox/turn-end":
		var in struct {
			Turn          int    `json:"turn"`
			ReasonKind    string `json:"reasonKind"`
			ReasonMessage string `json:"reasonMessage"`
			Relay         bool   `json:"relay"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		result, err := b.svc.TurnEnd(botID, item.SessionID, in.Turn, in.ReasonKind, in.ReasonMessage)
		if err != nil {
			return nil, err
		}
		return result, nil

	case "drain/wake-done":
		var in struct {
			BotID    string `json:"botId"`
			Accepted bool   `json:"accepted"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		target := strings.TrimSpace(in.BotID)
		if target == "" {
			return nil, invalid("bot id")
		}
		if err := b.svc.DrainWakeDone(target, in.Accepted); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "activity/event":
		var in struct {
			Events []ActivityEventInput `json:"events"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		for _, event := range in.Events {
			if err := b.svc.RecordActivityEvent(botID, event); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true}, nil

	case "review/tick":
		var in struct {
			Every int `json:"every"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, err
			}
		}
		due, on, err := b.svc.ReviewTurnTick(botID, in.Every)
		if err != nil {
			return nil, err
		}
		return map[string]any{"due": due, "memoryReview": on}, nil

	case "review/cursor":
		home, err := b.memoryHome()
		if err != nil {
			return nil, err
		}
		exists, seq := ReadReviewCursor(home, botID)
		return map[string]any{"exists": exists, "seq": seq}, nil

	case "review/prompt-data":
		// Assembles the exact review prompt from Go-owned state; the bridge
		// only adds the excerpt it windowed with the cursor.
		var in struct {
			Excerpt string `json:"excerpt"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		home, err := b.memoryHome()
		if err != nil {
			return nil, err
		}
		tracks, err := b.svc.ReadMemory(home, botID)
		if err != nil {
			return nil, err
		}
		fresh, ok := b.svc.Item(botID)
		if !ok {
			return nil, wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		prompt := BuildReviewPrompt(ReviewPromptInput{
			BotMemory:  tracks["bot"].Text,
			UserMemory: tracks["user"].Text,
			WorkNotes:  fresh.WorkNotes,
			Excerpt:    in.Excerpt,
		})
		return map[string]any{
			"system": ReviewSystemPrompt,
			"prompt": prompt,
		}, nil

	case "review/apply":
		// Raw model ops in; sanitize (scanner + [auto] prefix + caps) and
		// apply through the memory service, then advance the cursor — the
		// exact ordering of memory-review.js runReview, including the
		// MEMORY_FULL cursor advance.
		var in struct {
			Ops         []ReviewOpInput `json:"ops"`
			ConsumedSeq int             `json:"consumedSeq"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		home, err := b.memoryHome()
		if err != nil {
			return nil, err
		}
		ops := SanitizeReviewOps(in.Ops)
		applied := 0
		memoryFull := false
		if len(ops) > 0 {
			result, err := b.svc.ApplyMemoryOps(home, botID, ops, nil, b.memoryLimits())
			if err != nil {
				if memErr, ok := err.(*MemoryError); ok && memErr.Code == "MEMORY_FULL" {
					memoryFull = true
				} else {
					return nil, err
				}
			} else {
				applied = result.Applied
			}
		}
		if in.ConsumedSeq >= 0 {
			if err := WriteReviewCursor(home, botID, in.ConsumedSeq); err != nil {
				return nil, err
			}
		}
		// Applied review notes count as consumed work: the ring clears once
		// the extractor saw it, matching the plugin's process-local ring
		// being freshest-only. The plugin never clears explicitly — entries
		// age out by cap; keep the same here (no clearing).
		return map[string]any{"applied": applied, "memoryFull": memoryFull}, nil

	case "objective/report":
		var in struct {
			Phase      string `json:"phase"`
			Activation string `json:"activation"`
			Rounds     int    `json:"rounds"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if err := b.svc.ReportObjectiveMirror(botID, ObjectiveMirror{
			Phase:      in.Phase,
			Activation: in.Activation,
			Rounds:     in.Rounds,
		}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "notepad":
		// routine_notepad tool backend (routine-notepad.js ops + the tool
		// semantics of index.js:465): read returns the text; add/replace/
		// remove apply one op. The routine must belong to the calling bot —
		// ownership is enforced here, never trusted to the payload.
		var in struct {
			RoutineID string `json:"routineId"`
			Action    string `json:"action"`
			Text      string `json:"text,omitempty"`
			Match     string `json:"match,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		routineID := strings.TrimSpace(in.RoutineID)
		routine, ok := b.svc.RoutineByID(routineID)
		if !ok || routine.BotID != botID {
			return nil, wrapSentinel(ErrNotFound, "routine_notepad requires a routine owned by this bot")
		}
		home, err := b.memoryHome()
		if err != nil {
			return nil, err
		}
		if in.Action == "read" {
			state, err := b.svc.ReadNotepad(home, routineID)
			if err != nil {
				return nil, err
			}
			detail := strings.TrimSpace(state.Text)
			if detail == "" {
				detail = "Notepad is empty."
			}
			return map[string]any{"ok": true, "detail": detail}, nil
		}
		if in.Action != "add" && in.Action != "replace" && in.Action != "remove" {
			return nil, invalid("notepad action")
		}
		result, err := b.svc.ApplyNotepadOps(home, routineID, []MemoryOp{{
			Op:    in.Action,
			Text:  in.Text,
			Match: in.Match,
		}}, "")
		if err != nil {
			return nil, err
		}
		used := 0
		for _, track := range result.Snapshot {
			used = len(track.Text)
		}
		detail := fmt.Sprintf("Notepad: %d/%d chars used.", used, RoutineNotepadMaxChars)
		if len(result.Skipped) > 0 {
			noun := "entries"
			if len(result.Skipped) == 1 {
				noun = "entry"
			}
			detail += fmt.Sprintf(" Skipped %d %s.", len(result.Skipped), noun)
		}
		return map[string]any{"ok": true, "detail": detail}, nil

	case "routine/settle":
		// The bridge forwards the session's recent turn-end summaries at
		// agent/status idle (control-plane.js settleRuns).
		var in struct {
			Ends []TurnEndSummary `json:"ends"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		settled, err := b.svc.SettleRuns(item.SessionID, in.Ends)
		if err != nil {
			return nil, err
		}
		return map[string]any{"settled": settled}, nil

	case "routine/agent-status":
		// Live status mirror for the scheduler's busy check — in-memory only.
		var in struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		b.NoteAgentStatus(item.SessionID, strings.TrimSpace(in.Status))
		return map[string]any{"ok": true}, nil

	case "room/dispatch":
		// The llm/stream interception decision (catalog.js roomDispatchChunks
		// + lib/index.js:509-548). The bridge renders the reply into stream
		// chunks verbatim.
		var in struct {
			Events []map[string]any `json:"events"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return b.svc.RoomDispatch(item.SessionID, in.Events)

	case "room/member-prepare":
		// ask_participant validation + composition. The member cwd is Host
		// state: resolved here from the bot's canonical home session through
		// the Host wire (group-member-runtime.js resolveGroupMemberCwd).
		var in struct {
			BotID       string           `json:"botId"`
			Instruction string           `json:"instruction"`
			ThreadID    string           `json:"threadId"`
			Protocol    *GroupProtocol   `json:"groupProtocol"`
			Events      []map[string]any `json:"events"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		prepare := b.svc.PrepareMemberTurn(item.SessionID, strings.TrimSpace(in.BotID), in.Instruction, strings.TrimSpace(in.ThreadID), in.Protocol, "", in.Events)
		if !prepare.OK {
			return prepare, nil
		}
		cwd := b.memberCwd(ctx, prepare.BotID)
		if cwd == "" {
			prepare.OK = false
			prepare.Error = fmt.Sprintf("Bot %s canonical Session has no cwd.", prepare.Name)
			return prepare, nil
		}
		prepare = b.svc.PrepareMemberTurn(item.SessionID, strings.TrimSpace(in.BotID), in.Instruction, strings.TrimSpace(in.ThreadID), in.Protocol, cwd, in.Events)
		return prepare, nil

	case "room/member-settle":
		var in MemberTurnSettle
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		in.RoomID = item.ID
		in.RoomSessionID = item.SessionID
		if err := b.svc.SettleMemberTurn(in); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "room/inflight-begin":
		var in RoomInFlight
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if err := b.svc.BeginInFlight(item.ID, in); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "room/inflight-end":
		var in struct {
			BotID string `json:"botId"`
			Epoch int    `json:"epoch"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if err := b.svc.EndInFlight(item.ID, strings.TrimSpace(in.BotID), in.Epoch); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "room/member-state":
		var in struct {
			BotID     string       `json:"botId"`
			Status    string       `json:"status"`
			SessionID string       `json:"sessionId"`
			ThreadID  string       `json:"threadId"`
			Error     *MemberError `json:"error"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if err := b.svc.SetMemberState(item.ID, strings.TrimSpace(in.BotID), strings.TrimSpace(in.Status), strings.TrimSpace(in.SessionID), strings.TrimSpace(in.ThreadID), in.Error); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "room/member-complete":
		// The member-session llm/stream gate (lib/index.js:511-514):
		// isRoomMemberTurnComplete over the member session's own events.
		var in struct {
			Events []map[string]any `json:"events"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		typed := make([]roomEvent, len(in.Events))
		for i, event := range in.Events {
			typed[i] = roomEvent(event)
		}
		return map[string]any{"complete": IsRoomMemberTurnComplete(typed)}, nil

	case "room/plan-submit":
		// room_plan_submit (room-agent sessions only). Validation is the
		// portable core of groups-plan-gate.js; the approval item lands in
		// the captain journal before the reply.
		if item.Kind != "room" {
			return nil, invalid("room/plan-submit requires a room session")
		}
		var in PlanSubmission
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return b.submitRoomPlan(item.ID, in)

	case "room/member-recovery":
		// Member-turn recovery classification (group-member-runtime.js
		// recoveryTail): the bridge folds the member session's events
		// through Go so the resend/wait/fail decision stays rule-owned.
		var in struct {
			Events       []map[string]any `json:"events"`
			PriorStopped bool             `json:"priorStopped"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		typed := make([]roomEvent, len(in.Events))
		for i, event := range in.Events {
			typed[i] = roomEvent(event)
		}
		return DirectMemberRecovery(typed, in.PriorStopped), nil

	case "routine/trigger":
		return nil, invalid("routine/trigger is sessionless and must not carry a bot principal")
	}
	return nil, fmt.Errorf("bots: unknown action %q", action)
}
