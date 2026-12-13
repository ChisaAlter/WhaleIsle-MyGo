package pluginrpc

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"whaleisle/internal/store/storelocale"
)

// Contract: WhaleIsle@e9f584be vendor/dshbot/lib/control-plane.js:346-430,
// 638-695. Routines live in describe.view.value, not the generic Scheduler.
// bot/trigger-token lives in a separate explicitly confirmed get-or-create helper;
// ordinary describe and routine controls never request it.

func (c *Client) DshbotRoutines(ctx context.Context, botID string) (*DshbotRoutineView, error) {
	if strings.TrimSpace(botID) == "" {
		return nil, fmt.Errorf("select a Bot first")
	}
	var result struct {
		View *DshbotRoutineView `json:"view"`
	}
	if err := c.Call(ctx, "dshbot", "describe", map[string]any{"botId": botID}, &result); err != nil {
		return nil, err
	}
	if _, ok := result.View.Bot(botID); !ok {
		return nil, fmt.Errorf("select an available individual Bot; rooms do not own routines")
	}
	return result.View, nil
}
func (c *Client) DshbotMissedRoutines(ctx context.Context) ([]string, error) {
	var result struct {
		IDs []string `json:"ids"`
	}
	err := c.Call(ctx, "dshbot", "routine/missed", map[string]any{}, &result)
	return result.IDs, err
}

// Base fields are edited together. Advanced fields have independent presence
// flags: untouched contextFrom/watch/silentAllowed and runtime fields are omitted.

var routineDurationPattern = regexp.MustCompile(`(?i)^(every\s+)?(\d+)([mhd])$`)

func normalizedRoutineSchedule(value string) string {
	value = strings.TrimSpace(value)
	if m := routineDurationPattern.FindStringSubmatch(value); m != nil {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			return value
		}
		prefix := ""
		if m[1] != "" {
			prefix = "every "
		}
		return prefix + strconv.Itoa(n) + strings.ToLower(m[3])
	}
	return value
}
func ValidateDshbotRoutineEdit(e DshbotRoutineEdit) error {
	for _, f := range []struct {
		name, value string
		limit       int
	}{{"name", e.Name, 120}, {"prompt", e.Prompt, 8000}} {
		if strings.TrimSpace(f.value) == "" || len(utf16.Encode([]rune(f.value))) > f.limit {
			return storelocale.Authored(fmt.Sprintf("%s is required and must be at most %d UTF-16 units", f.name, f.limit))
		}
	}
	if strings.TrimSpace(e.Schedule) == "" || strings.TrimSpace(e.Timezone) == "" {
		return storelocale.Authored("schedule and timezone are required; Host validates the original schedule syntax")
	}
	if len(utf16.Encode([]rune(strings.TrimSpace(e.Schedule)))) > 200 || strings.ContainsRune(e.Schedule, '\x00') {
		return storelocale.Authored("schedule must be at most 200 UTF-16 units and contain no NUL")
	}
	if e.MaxRuns < 0 || e.MaxRuns > 100000 {
		return storelocale.Authored("run limit must be 0–100000 (0 means unlimited)")
	}
	return nil
}
func (c *Client) DshbotControlRoutine(ctx context.Context, cmd DshbotRoutineCommand) (*DshbotRoutineView, error) {
	if strings.TrimSpace(cmd.ID) == "" || strings.TrimSpace(cmd.BotID) == "" || cmd.Revision < 0 {
		return nil, fmt.Errorf("refresh and select an existing routine first")
	}
	payload := map[string]any{"id": cmd.ID, "revision": cmd.Revision}
	switch cmd.Action {
	case "save":
		if err := ValidateDshbotRoutineEdit(cmd.Edit); err != nil {
			return nil, err
		}
		if err := ValidateDshbotRoutineAdvanced(cmd.Advanced); err != nil {
			return nil, err
		}
		applyRoutineAdvancedPayload(payload, cmd.Advanced)
		payload["botId"] = cmd.BotID
		payload["name"] = strings.TrimSpace(cmd.Edit.Name)
		payload["prompt"] = strings.TrimSpace(cmd.Edit.Prompt)
		payload["schedule"] = strings.TrimSpace(cmd.Edit.Schedule)
		payload["timezone"] = strings.TrimSpace(cmd.Edit.Timezone)
		payload["maxRuns"] = cmd.Edit.MaxRuns
		payload["enabled"] = cmd.Edit.Enabled
	case "toggle", "run", "delete":
	default:
		return nil, fmt.Errorf("unsupported routine operation")
	}
	var result struct {
		View *DshbotRoutineView `json:"view"`
	}
	// No automatic retry: run and toggle are not idempotent.
	if err := c.Call(ctx, "dshbot", "routine/"+cmd.Action, payload, &result); err != nil {
		return nil, err
	}
	if err := ValidateDshbotRoutineReceipt(cmd, result.View); err != nil {
		return nil, err
	}
	return result.View, nil
}
func ValidateDshbotRoutineReceipt(cmd DshbotRoutineCommand, v *DshbotRoutineView) error {
	if _, ok := v.Bot(cmd.BotID); !ok || v.Revision < cmd.Revision {
		return fmt.Errorf("Host returned no matching Bot catalog; refresh before continuing")
	}
	if cmd.Action != "run" && v.Revision <= cmd.Revision {
		return fmt.Errorf("Host did not return a newer catalog revision")
	}
	if cmd.Action == "delete" {
		for _, r := range v.Value.Routines {
			if r.ID == cmd.ID {
				return fmt.Errorf("Host did not confirm routine deletion")
			}
		}
		return nil
	}
	r, ok := v.Routine(cmd.ID, cmd.BotID)
	if !ok {
		return fmt.Errorf("Host returned no matching routine; refresh before continuing")
	}
	if cmd.Action == "toggle" && r.Enabled == cmd.EnabledBefore {
		return fmt.Errorf("Host did not confirm the requested enabled state")
	}
	if cmd.Action == "save" && (r.Name != strings.TrimSpace(cmd.Edit.Name) || r.Prompt != strings.TrimSpace(cmd.Edit.Prompt) || r.Enabled != cmd.Edit.Enabled || r.MaxRuns != cmd.Edit.MaxRuns || r.Schedule != normalizedRoutineSchedule(cmd.Edit.Schedule) || r.Timezone != strings.TrimSpace(cmd.Edit.Timezone)) {
		return fmt.Errorf("Host returned different saved fields; refresh before continuing")
	}
	if cmd.Action == "save" {
		return validateRoutineAdvancedReceipt(cmd.Advanced, r)
	}
	return nil
}
