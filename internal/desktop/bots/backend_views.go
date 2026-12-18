package bots

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"whaleisle/internal/desktop/botnotify"
	"whaleisle/internal/desktop/pluginrpc"
	dshapi "whaleisle/internal/dsh/api"
)

// Read-only catalog views and the deferred surface of the native backend.
// Task and routine listings are catalog data the native owner already holds;
// their runtimes (control operations, scheduling, objectives, rooms, memory
// review, A2A) land in later phases and fail loudly until then.

func catalogItemsWire(items []Item) []dshapi.DshbotCatalogItem {
	out := make([]dshapi.DshbotCatalogItem, 0, len(items))
	for i := range items {
		out = append(out, catalogItemOf(&items[i]))
	}
	return out
}

// DshbotTasks is the read-only task listing (data view; control is 6b2).
func (b *Backend) DshbotTasks(ctx context.Context, botID string) (*dshapi.DshbotTaskView, error) {
	view := &dshapi.DshbotTaskView{NS: "dsh-bot", Revision: b.revision()}
	view.Value.Items = catalogItemsWire(b.svc.Items())
	for _, task := range b.svc.Tasks() {
		var wire dshapi.DshbotTask
		if err := encodeJSON(task, &wire); err != nil {
			continue
		}
		view.Value.Tasks = append(view.Value.Tasks, wire)
	}
	return view, nil
}

// DshbotRoutines is the read-only routine listing (data view; writes and the
// runtime are 6c).
func (b *Backend) DshbotRoutines(ctx context.Context, botID string) (*dshapi.DshbotRoutineView, error) {
	view := &dshapi.DshbotRoutineView{NS: "dsh-bot", Revision: b.revision()}
	view.Value.Items = catalogItemsWire(b.svc.Items())
	for _, routine := range b.svc.Routines() {
		var wire dshapi.DshbotRoutine
		if err := encodeJSON(routine, &wire); err != nil {
			continue
		}
		view.Value.Routines = append(view.Value.Routines, wire)
	}
	return view, nil
}

// DshbotMissedRoutines: nothing runs routines natively in 6b1, so nothing can
// be missed. The honest empty answer keeps the missed-routine banner quiet
// instead of erroring on every poll.
func (b *Backend) DshbotMissedRoutines(ctx context.Context) ([]string, error) {
	return []string{}, nil
}

// DshbotActivityTyped serves bot/activity from the journaled activity mirror
// the bridge feeds (profile-ops.js activityFor): seq units stay the Host
// session event seqs so lastSeenSeq comparisons are unchanged.
func (b *Backend) DshbotActivityTyped(ctx context.Context, ids []string) (dshapi.DshbotActivityResult, error) {
	if len(ids) == 0 {
		for _, item := range b.svc.Items() {
			ids = append(ids, item.ID)
		}
	}
	out := dshapi.DshbotActivityResult{}
	for _, row := range b.svc.ActivityRows(ids) {
		goal := json.RawMessage("null")
		if row.Goal != nil {
			if encoded, err := json.Marshal(row.Goal); err == nil {
				goal = encoded
			}
		}
		lastRun := json.RawMessage("null")
		if row.LastRun != nil {
			if encoded, err := json.Marshal(row.LastRun); err == nil {
				lastRun = encoded
			}
		}
		out.Entries = append(out.Entries, dshapi.DshbotActivityEntry{
			ReadInitialized:        row.ReadInitialized,
			LastSeenSeq:            row.LastSeenSeq,
			NotificationShapeKnown: true,
			Goal:                   goal,
			LastRun:                lastRun,
			BotID:                  row.BotID,
			SessionID:              row.SessionID,
			Preview:                row.Preview,
			Attention:              row.Attention,
			ActivityAt:             row.ActivityAt,
			ActivitySeq:            row.ActivitySeq,
		})
	}
	return out, nil
}

func (b *Backend) DshbotActivity(ctx context.Context, payload map[string]any) (json.RawMessage, error) {
	result, err := b.DshbotActivityTyped(ctx, nil)
	if err != nil {
		return nil, err
	}
	return marshalJSON(result)
}

// DshbotNotificationSnapshot derives the notification rows from the native
// catalog and activity mirror — the same derivation the pluginrpc client
// performs over the HTTP payload (dshbot_notification.go), sourced here
// without the wire round trip.
func (b *Backend) DshbotNotificationSnapshot(ctx context.Context) (botnotify.Snapshot, error) {
	var out botnotify.Snapshot
	items := b.svc.Items()
	out.Revision = b.revision()
	if len(items) > botnotify.MaxBots {
		return out, fmt.Errorf("Bot notification catalog exceeds the Host limit")
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.ID == "" || item.SessionID == "" {
			return out, fmt.Errorf("Bot notification profile identity unavailable")
		}
		ids = append(ids, item.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	rowsByID := map[string]ActivityRow{}
	for _, row := range b.svc.ActivityRows(ids) {
		rowsByID[row.BotID] = row
	}
	for _, item := range items {
		row, ok := rowsByID[item.ID]
		if !ok {
			return out, fmt.Errorf("Bot notification activity is incomplete")
		}
		out.Contacts = append(out.Contacts, botnotify.ContactActivity{
			ID:              item.ID,
			SessionID:       item.SessionID,
			ActivityAt:      row.ActivityAt,
			Attention:       row.Attention,
			Preview:         row.Preview,
			ReadInitialized: row.ReadInitialized,
			ActivitySeq:     row.ActivitySeq,
			LastSeenSeq:     row.LastSeenSeq,
		})
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = item.ID
		}
		if item.Kind != "room" && strings.TrimSpace(item.Title) != "" {
			name = strings.TrimSpace(item.Title)
		}
		notifyRow := botnotify.Row{
			ID:          item.ID,
			SessionID:   item.SessionID,
			Name:        name,
			Notify:      item.Notify,
			Hidden:      item.Hidden,
			Kind:        item.Kind,
			Attention:   row.Attention,
			ActivitySeq: row.ActivitySeq,
		}
		if row.Goal != nil {
			notifyRow.GoalPhase = row.Goal.Phase
		}
		if row.LastRun != nil {
			notifyRow.Run = botnotify.Run{
				RoutineID: row.LastRun.RoutineID,
				RunID:     row.LastRun.RunID,
				Name:      row.LastRun.Name,
				Status:    row.LastRun.Status,
				Silent:    row.LastRun.Silent,
				EndedAt:   row.LastRun.EndedAt,
			}
		}
		out.Rows = append(out.Rows, notifyRow)
	}
	return out, nil
}

// ---- deferred surface --------------------------------------------------------

// objectiveStatusOf builds the seam status from the catalog config plus the
// bridge-reported goal mirror. GoalKnown is true when the mirror holds a
// goal view or the bot genuinely has none (the mirror is authoritative for
// "no goal" only once the bridge reported; before that it is honestly
// unknown — same uncertainty the HTTP path has for a cold agent).
func (b *Backend) objectiveStatusOf(item *Item) dshapi.DshbotObjectiveStatus {
	status := dshapi.DshbotObjectiveStatus{Revision: b.revision()}
	status.Bot.DshbotCatalogItem = catalogItemOf(item)
	status.Bot.Objective = item.Objective
	status.Bot.ObjectiveMaxRounds = item.ObjectiveMaxRounds
	status.GoalKnown = true
	if item.ObjectiveMirror.Phase != "" {
		status.Goal = &dshapi.DshbotObjectiveGoal{
			Phase:         item.ObjectiveMirror.Phase,
			Activation:    item.ObjectiveMirror.Activation,
			RoundsStarted: item.ObjectiveMirror.Rounds,
			MaxGoalRounds: item.ObjectiveMaxRounds,
		}
	}
	return status
}

// DshbotControlObjective records the user's control intent. The live Host
// goal reconciles asynchronously through the bridge's objective loop
// (objective.js): start requires objective text, pause marks the intent,
// clear wipes config + mirror with the revision check.
func (b *Backend) DshbotControlObjective(ctx context.Context, cmd dshapi.DshbotObjectiveCommand) (dshapi.DshbotObjectiveResult, error) {
	var out dshapi.DshbotObjectiveResult
	if err := pluginrpc.ValidateDshbotObjectiveCommand(cmd); err != nil {
		return out, err
	}
	id := cmd.Expected.Bot.ID
	out.Attempted = true
	var err error
	switch cmd.Action {
	case "start":
		err = b.svc.ObjectiveControlStart(id)
	case "pause":
		err = b.svc.ObjectiveControlPause(id)
	case "clear":
		err = b.svc.ObjectiveControlClear(id, cmd.Expected.Revision)
	}
	if err != nil {
		return out, err
	}
	item, ok := b.svc.Item(id)
	if !ok {
		return out, wrapSentinel(ErrNotFound, "bot %s", id)
	}
	out.Status = b.objectiveStatusOf(&item)
	return out, nil
}

func (b *Backend) DshbotObjective(ctx context.Context, id string) (dshapi.DshbotObjectiveStatus, error) {
	item, ok := b.svc.Item(id)
	if !ok || item.Kind == "room" {
		return dshapi.DshbotObjectiveStatus{}, wrapSentinel(ErrNotFound, "bot %s", id)
	}
	return b.objectiveStatusOf(&item), nil
}

// DshbotControlTask runs the user task commands natively. Wakes are
// asynchronous through the bridge drain poll, so WakeAccepted is honestly
// false with the wake still outstanding — unlike the plugin, which awaited
// the in-process wake before answering.
func (b *Backend) DshbotControlTask(ctx context.Context, command dshapi.DshbotTaskCommand) (dshapi.DshbotTaskResult, error) {
	var out dshapi.DshbotTaskResult
	switch command.Action {
	case "pause", "resume", "cancel":
		task, wake, err := b.svc.ControlTask(command.Action, command.TaskID)
		if err != nil {
			return out, err
		}
		out.TaskID = task.ID
		out.WakeAccepted = false
		if wake == nil {
			out.WakeError = ""
		}
	case "retry":
		task, existing, _, err := b.svc.RetryTask(command.TaskID, command.RequestID)
		if err != nil {
			return out, err
		}
		out.TaskID = task.ID
		out.OriginalTaskID = command.TaskID
		out.Created = !existing
		out.Idempotent = existing
		if existing {
			out.WakeAccepted = task.Status == TaskDelivered
		}
	default:
		return out, fmt.Errorf("unknown task control %q", command.Action)
	}
	view, err := b.DshbotTasks(ctx, command.BotID)
	if err != nil {
		return out, err
	}
	out.View = view
	return out, nil
}

func (b *Backend) DshbotCreateRoutine(ctx context.Context, cmd pluginrpc.DshbotRoutineCreateCommand) (pluginrpc.DshbotRoutineCreateResult, error) {
	return pluginrpc.DshbotRoutineCreateResult{}, deferred("routine creation")
}

func (b *Backend) DshbotControlRoutine(ctx context.Context, cmd dshapi.DshbotRoutineCommand) (*dshapi.DshbotRoutineView, error) {
	return nil, deferred("routine control")
}

func (b *Backend) DshbotCreateRoom(ctx context.Context, cmd dshapi.DshbotRoomCreateCommand) (dshapi.DshbotRoomCreateResult, error) {
	return dshapi.DshbotRoomCreateResult{}, deferred("room creation")
}

func (b *Backend) DshbotRoomEdit(ctx context.Context, id string) (dshapi.DshbotRoomEditStatus, error) {
	return dshapi.DshbotRoomEditStatus{}, deferred("room edit")
}

func (b *Backend) DshbotSaveRoomEdit(ctx context.Context, cmd dshapi.DshbotRoomEditCommand) (dshapi.DshbotRoomEditResult, error) {
	return dshapi.DshbotRoomEditResult{}, deferred("room edit")
}

func (b *Backend) DshbotRoomRuntime(ctx context.Context, id string) (dshapi.DshbotRoomRuntime, error) {
	return dshapi.DshbotRoomRuntime{}, deferred("room runtime")
}

func (b *Backend) DshbotGroupRuntime(ctx context.Context, roomID string) (dshapi.DshbotGroupRuntimeResult, error) {
	return dshapi.DshbotGroupRuntimeResult{}, deferred("room runtime")
}

func (b *Backend) DshbotCommand(ctx context.Context, endpoint string, payload any, out any) error {
	return deferred("generic endpoint " + endpoint)
}
