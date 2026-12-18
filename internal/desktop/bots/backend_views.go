package bots

import (
	"context"
	"encoding/json"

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

// DshbotActivityTyped: activity/attention derivation is runtime evidence
// (session inspection) that lands with 6b2; until then the entries are
// honest empty rows so roster polling neither errors nor fabricates
// attention state.
func (b *Backend) DshbotActivityTyped(ctx context.Context, ids []string) (dshapi.DshbotActivityResult, error) {
	out := dshapi.DshbotActivityResult{}
	for _, item := range b.svc.Items() {
		out.Entries = append(out.Entries, dshapi.DshbotActivityEntry{
			ReadInitialized: item.ReadInitialized,
			LastSeenSeq:     item.LastSeenSeq,
			BotID:           item.ID,
			SessionID:       item.SessionID,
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

// DshbotNotificationSnapshot: the notification runtime is 6b2; the quiet
// empty snapshot keeps the panel truthful.
func (b *Backend) DshbotNotificationSnapshot(ctx context.Context) (botnotify.Snapshot, error) {
	return botnotify.Snapshot{}, nil
}

// ---- deferred surface --------------------------------------------------------

func (b *Backend) DshbotControlObjective(ctx context.Context, cmd dshapi.DshbotObjectiveCommand) (dshapi.DshbotObjectiveResult, error) {
	return dshapi.DshbotObjectiveResult{}, deferred("objective control")
}

func (b *Backend) DshbotObjective(ctx context.Context, id string) (dshapi.DshbotObjectiveStatus, error) {
	return dshapi.DshbotObjectiveStatus{}, deferred("objective status")
}

func (b *Backend) DshbotControlTask(ctx context.Context, command dshapi.DshbotTaskCommand) (dshapi.DshbotTaskResult, error) {
	return dshapi.DshbotTaskResult{}, deferred("task control")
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
