package pluginrpc

import (
	"context"
	"encoding/json"

	"whaleisle/internal/desktop/botnotify"
)

// DshbotBackend is the seam between the assistant UI/application layer and
// whichever system owns the bot catalog: the vendored dshbot plugin over HTTP
// (*Client satisfies this interface unchanged) or the native Go core in
// internal/desktop/bots when NativeBotsEnabled is set. Methods outside the
// native phase-6b1 scope (A2A, tasks and objectives control, routines,
// rooms runtime, memory review) return a clear unavailability error from the
// native implementation until their phase lands; the read-only views of
// catalog-carried data (tasks, routines) are served natively from day one.
type DshbotBackend interface {
	DshbotActivity(ctx context.Context, payload map[string]any) (json.RawMessage, error)
	DshbotActivityTyped(ctx context.Context, ids []string) (DshbotActivityResult, error)
	DshbotBotCatalog(ctx context.Context) (DshbotBotCatalog, error)
	DshbotBotDeletePlan(ctx context.Context, id string) (DshbotBotDeletePlan, error)
	DshbotBotDeletionCatalog(ctx context.Context) (DshbotDeleteCatalog, error)
	DshbotCapabilities(ctx context.Context, id string) (DshbotCapabilityStatus, error)
	DshbotCatalog(ctx context.Context) (json.RawMessage, error)
	DshbotChangeContacts(ctx context.Context, cmd DshbotContactCommand) (DshbotContactResult, error)
	DshbotCommand(ctx context.Context, endpoint string, payload any, out any) error
	DshbotContacts(ctx context.Context) (DshbotContactCatalog, error)
	DshbotControlObjective(ctx context.Context, cmd DshbotObjectiveCommand) (DshbotObjectiveResult, error)
	DshbotControlRoutine(ctx context.Context, cmd DshbotRoutineCommand) (*DshbotRoutineView, error)
	DshbotControlTask(ctx context.Context, command DshbotTaskCommand) (DshbotTaskResult, error)
	DshbotCreateBot(ctx context.Context, cmd DshbotBotCreateCommand) (DshbotBotCreateResult, error)
	DshbotCreateRoom(ctx context.Context, cmd DshbotRoomCreateCommand) (DshbotRoomCreateResult, error)
	DshbotCreateRoutine(ctx context.Context, cmd DshbotRoutineCreateCommand) (DshbotRoutineCreateResult, error)
	DshbotDeleteBot(ctx context.Context, cmd DshbotBotDeleteCommand) (DshbotBotDeleteResult, error)
	DshbotDescribe(ctx context.Context) (json.RawMessage, error)
	DshbotDescribeBot(ctx context.Context, botID string) (json.RawMessage, error)
	DshbotDescribeTyped(ctx context.Context, botID string) (DshbotDescribeResult, error)
	DshbotDuplicateBot(ctx context.Context, cmd DshbotBotDuplicateCommand) (DshbotBotDuplicateResult, error)
	DshbotGroupRuntime(ctx context.Context, roomID string) (DshbotGroupRuntimeResult, error)
	DshbotMarkRead(ctx context.Context, marks []DshbotReadMark) (DshbotSettingsView, error)
	DshbotMemory(ctx context.Context, botID string) (DshbotMemoryResult, error)
	DshbotMissedRoutines(ctx context.Context) ([]string, error)
	DshbotNotificationSnapshot(ctx context.Context) (botnotify.Snapshot, error)
	DshbotObjective(ctx context.Context, id string) (DshbotObjectiveStatus, error)
	DshbotObtainRoutineTriggerToken(ctx context.Context) ([]byte, error)
	DshbotOpen(ctx context.Context, item DshbotCatalogItem, revision int, scratchCwd string) (string, error)
	DshbotReplaceMemory(ctx context.Context, cmd DshbotMemoryCommand) (DshbotMemoryReceipt, error)
	DshbotRoomCatalog(ctx context.Context) (DshbotRoomCatalog, error)
	DshbotRoomEdit(ctx context.Context, id string) (DshbotRoomEditStatus, error)
	DshbotRoomRuntime(ctx context.Context, id string) (DshbotRoomRuntime, error)
	DshbotRoutines(ctx context.Context, botID string) (*DshbotRoutineView, error)
	DshbotSaveAvatar(ctx context.Context, cmd DshbotAvatarCommand) (DshbotCapabilityReceipt, error)
	DshbotSaveCapabilities(ctx context.Context, cmd DshbotCapabilityCommand) (DshbotCapabilityReceipt, error)
	DshbotSaveMemoryReview(ctx context.Context, cmd DshbotMemoryReviewCommand) (DshbotCapabilityReceipt, error)
	DshbotSaveNotify(ctx context.Context, cmd DshbotNotifyCommand) (DshbotCapabilityReceipt, error)
	DshbotSaveObjectiveConfig(ctx context.Context, cmd DshbotObjectiveConfigCommand) (DshbotCapabilityReceipt, error)
	DshbotSaveRoomEdit(ctx context.Context, cmd DshbotRoomEditCommand) (DshbotRoomEditResult, error)
	DshbotSaveRoute(ctx context.Context, cmd DshbotRouteCommand) (DshbotCapabilityReceipt, error)
	DshbotSaveSenderPolicy(ctx context.Context, cmd DshbotSenderPolicyCommand) (DshbotCapabilityReceipt, error)
	DshbotSaveTextProfile(ctx context.Context, cmd DshbotTextProfileCommand) (DshbotCapabilityReceipt, error)
	DshbotSearchMemory(ctx context.Context, botID, query string) ([]MemorySearchHit, error)
	DshbotSenderPolicy(ctx context.Context, id string) (DshbotSenderPolicyStatus, error)
	DshbotSetVisibility(ctx context.Context, cmd DshbotVisibilityCommand) (DshbotVisibilityResult, error)
	DshbotTasks(ctx context.Context, botID string) (*DshbotTaskView, error)
}

// Compile-time proof that the HTTP client is a complete backend.
var _ DshbotBackend = (*Client)(nil)
