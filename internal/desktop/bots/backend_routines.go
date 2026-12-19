package bots

import (
	"context"
	"crypto/subtle"
	"fmt"
	"strings"
	"sync"

	"whaleisle/internal/desktop/pluginrpc"
	dshapi "whaleisle/internal/dsh/api"
)

// backend_routines.go implements the native routine seam: the owner/editor
// write path (create/control/trigger-token/missed) plus the run pipeline the
// app-layer scheduler and the webhook both funnel into. Watch execution lives
// in the app scheduler; everything here is synchronous journal work.
//
// Busy-check deviation (documented in the phase report): the plugin read the
// in-process agent status; the native backend mirrors agent/status through
// the bridge into an in-memory map, equally fresh in practice.

// agentStatusMirror is the bridge-forwarded live agent status, in-memory
// only — ephemeral by nature, never journaled.
type agentStatusMirror struct {
	mu     sync.Mutex
	status map[string]string
}

func (m *agentStatusMirror) set(sessionID, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status == nil {
		m.status = map[string]string{}
	}
	m.status[sessionID] = status
}

func (m *agentStatusMirror) get(sessionID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status[sessionID]
}

// SessionAgentStatus is the last bridge-reported status for the session
// (empty when never reported — treated as not busy).
func (b *Backend) SessionAgentStatus(sessionID string) string {
	return b.agentStatus.get(sessionID)
}

// NoteAgentStatus records one bridge-forwarded agent/status event.
func (b *Backend) NoteAgentStatus(sessionID, status string) {
	b.agentStatus.set(sessionID, status)
}

// RunRoutineNow is the single run pipeline (control-plane.js runRoutine):
// busy/occupied checks, watch already executed by the caller, notepad read
// here from the service-owned files, then the atomic queue mutation.
func (b *Backend) RunRoutineNow(id string, force bool, watch WatchOutcome) (RoutineRunResult, error) {
	routine, ok := b.svc.RoutineByID(id)
	if !ok {
		return RoutineRunResult{}, wrapSentinel(ErrNotFound, "Routine not found.")
	}
	target, targetOK := b.svc.Item(routine.BotID)
	if targetOK && b.agentStatus.get(target.SessionID) == "running" {
		if force {
			return RoutineRunResult{}, fmt.Errorf("Bot is busy. Wait until the current turn finishes.")
		}
		return RoutineRunResult{Skipped: "busy", Routine: routine}, nil
	}
	notepad := ""
	if home, err := b.memoryHome(); err == nil && home != "" {
		if state, err := b.svc.ReadNotepad(home, id); err == nil {
			notepad = SanitizeMemoryForPrompt(state.Text)
		}
	}
	return b.svc.QueueRoutineRun(id, force, watch, notepad)
}

// routineSaveInput maps the wire edit/advanced patch onto the domain input.
func routineSaveInput(cmd pluginrpc.DshbotRoutineCommand) RoutineSaveInput {
	edit := cmd.Edit
	advanced := cmd.Advanced
	input := RoutineSaveInput{
		ID:             cmd.ID,
		BotID:          cmd.BotID,
		Name:           strings.TrimSpace(edit.Name),
		Prompt:         strings.TrimSpace(edit.Prompt),
		Schedule:       strings.TrimSpace(edit.Schedule),
		HasSchedule:    true,
		Timezone:       strings.TrimSpace(edit.Timezone),
		MaxRuns:        edit.MaxRuns,
		HasMaxRuns:     true,
		Enabled:        edit.Enabled,
		ContextFrom:    advanced.ContextFrom,
		HasContextFrom: advanced.ContextSet,
		// The plugin's default for a missing silentAllowed is true
		// (control-plane.js:381-383).
		SilentAllowed:    advanced.SilentAllowed || !advanced.SilentSet,
		HasSilentAllowed: true,
	}
	if advanced.WatchSet {
		input.HasWatch = true
		if advanced.Watch != nil {
			input.Watch = &RoutineWatch{
				Kind:      advanced.Watch.Kind,
				Value:     advanced.Watch.Value,
				TimeoutMs: advanced.Watch.TimeoutMS,
			}
		}
	}
	return input
}

// DshbotCreateRoutine implements routine/save creation natively. The result
// carries the created id directly — unlike the plugin receipt dance, the
// in-process owner knows it synchronously.
func (b *Backend) DshbotCreateRoutine(ctx context.Context, cmd pluginrpc.DshbotRoutineCreateCommand) (pluginrpc.DshbotRoutineCreateResult, error) {
	var out pluginrpc.DshbotRoutineCreateResult
	if cmd.BotID == "" || cmd.SessionID == "" || cmd.RequestID == "" || cmd.Revision < 0 {
		out.Rejected = true
		return out, fmt.Errorf("refresh and review the selected Bot before creating")
	}
	if err := pluginrpc.ValidateDshbotRoutineEdit(cmd.Edit); err != nil {
		out.Rejected = true
		return out, err
	}
	advanced := cmd.Advanced
	if !advanced.ContextSet {
		advanced.ContextFrom = []string{}
		advanced.ContextSet = true
	}
	if !advanced.SilentSet {
		advanced.SilentAllowed = true
		advanced.SilentSet = true
	}
	if !advanced.WatchSet {
		advanced.Watch = nil
		advanced.WatchSet = true
	}
	if err := pluginrpc.ValidateDshbotRoutineAdvanced(advanced); err != nil {
		out.Rejected = true
		return out, err
	}
	saved, err := b.svc.SaveRoutine(routineSaveInput(pluginrpc.DshbotRoutineCommand{
		BotID:    cmd.BotID,
		Edit:     cmd.Edit,
		Advanced: advanced,
	}))
	if err != nil {
		out.Rejected = true
		return out, err
	}
	out.ID = saved.ID
	view, err := b.DshbotRoutines(ctx, cmd.BotID)
	if err != nil {
		return out, err
	}
	out.View = view
	return out, nil
}

// DshbotControlRoutine implements save/toggle/run/delete natively. run is
// queued through the wake handoff — control returns before execution like
// the plugin (which answered before the turn completed, too).
func (b *Backend) DshbotControlRoutine(ctx context.Context, cmd pluginrpc.DshbotRoutineCommand) (*dshapi.DshbotRoutineView, error) {
	if strings.TrimSpace(cmd.ID) == "" || strings.TrimSpace(cmd.BotID) == "" || cmd.Revision < 0 {
		return nil, fmt.Errorf("refresh and select an existing routine first")
	}
	switch cmd.Action {
	case "save":
		if err := pluginrpc.ValidateDshbotRoutineEdit(cmd.Edit); err != nil {
			return nil, err
		}
		if err := pluginrpc.ValidateDshbotRoutineAdvanced(cmd.Advanced); err != nil {
			return nil, err
		}
		input := routineSaveInput(cmd)
		if _, err := b.svc.SaveRoutine(input); err != nil {
			return nil, err
		}
	case "toggle":
		if _, err := b.svc.ToggleRoutine(cmd.ID); err != nil {
			return nil, err
		}
	case "delete":
		if _, err := b.svc.DeleteRoutine(cmd.ID); err != nil {
			return nil, err
		}
		if home, err := b.memoryHome(); err == nil && home != "" {
			// Best-effort like the plugin (control-plane.js:424-428): notepad
			// removal failure never blocks the delete.
			_ = b.svc.DeleteNotepad(home, cmd.ID)
		}
	case "run":
		routine, ok := b.svc.RoutineByID(cmd.ID)
		if !ok {
			return nil, wrapSentinel(ErrNotFound, "Routine not found.")
		}
		if b.svc.RoutineOccupied(routine) {
			return nil, fmt.Errorf("Previous scheduled run is still pending or running.")
		}
		if _, err := b.RunRoutineNow(cmd.ID, true, WatchOutcome{}); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported routine operation")
	}
	return b.DshbotRoutines(ctx, cmd.BotID)
}

// DshbotMissedRoutines implements routine/missed from the journaled rows.
func (b *Backend) DshbotMissedRoutinesNative() []string {
	return b.svc.MissedRoutineIDs(b.svc.nowMs())
}

// WebhookTrigger validates the hook token in constant time and force-runs the
// routine (control-plane.js:797-807). The error strings are deliberately
// generic; the HTTP mapping lives in the bridge.
func (b *Backend) WebhookTrigger(routineID, providedToken string) (int, error) {
	if strings.TrimSpace(providedToken) == "" {
		return 401, nil
	}
	expected, err := b.svc.ObtainTriggerToken()
	if err != nil || expected == "" {
		return 403, nil
	}
	if len(providedToken) != len(expected) ||
		subtle.ConstantTimeCompare([]byte(providedToken), []byte(expected)) != 1 {
		return 403, nil
	}
	if _, ok := b.svc.RoutineByID(routineID); !ok {
		return 404, nil
	}
	if _, err := b.RunRoutineNow(routineID, true, WatchOutcome{}); err != nil {
		return 409, err
	}
	return 202, nil
}
