package bots

import (
	"context"
	"encoding/json"
	"fmt"

	dshapi "whaleisle/internal/dsh/api"
)

// Memory endpoints of the native backend: same files, same format, same caps
// as the plugin (memory.js). Writes flow through the active-gated service;
// the gate flips only after a successful first-enable import.

func memoryTrackOf(state MemoryTrackState) dshapi.DshbotMemoryTrack {
	return dshapi.DshbotMemoryTrack{
		Entries:  append([]string(nil), state.Entries...),
		Text:     state.Text,
		Revision: state.Revision,
	}
}

// DshbotMemory reads both tracks (memory/get).
func (b *Backend) DshbotMemory(ctx context.Context, botID string) (dshapi.DshbotMemoryResult, error) {
	if _, err := b.findItem(botID); err != nil {
		return dshapi.DshbotMemoryResult{}, err
	}
	home, err := b.memoryHome()
	if err != nil {
		return dshapi.DshbotMemoryResult{}, err
	}
	tracks, err := b.svc.ReadMemory(home, botID)
	if err != nil {
		return dshapi.DshbotMemoryResult{}, err
	}
	limits := b.memoryLimits()
	return dshapi.DshbotMemoryResult{
		BotID:  botID,
		Bot:    memoryTrackOf(tracks["bot"]),
		User:   memoryTrackOf(tracks["user"]),
		Limits: dshapi.DshbotMemoryLimits{Bot: limits["bot"], User: limits["user"]},
	}, nil
}

// DshbotReplaceMemory is the editor write (memory/replace): whole-track CAS
// replacement with the catalog revision echo the receipt shape carries.
func (b *Backend) DshbotReplaceMemory(ctx context.Context, cmd dshapi.DshbotMemoryCommand) (dshapi.DshbotMemoryReceipt, error) {
	item, err := b.findItem(cmd.BotID)
	if err != nil {
		return dshapi.DshbotMemoryReceipt{}, err
	}
	if cmd.SessionID != "" && cmd.SessionID != item.SessionID {
		return dshapi.DshbotMemoryReceipt{}, fmt.Errorf("bot canonical identity differs; refresh the roster")
	}
	track := cmd.Track
	if track != "user" {
		track = "bot"
	}
	home, err := b.memoryHome()
	if err != nil {
		return dshapi.DshbotMemoryReceipt{}, err
	}
	limits := b.memoryLimits()
	if cmd.Limit > 0 {
		limits = map[string]int{"bot": limits["bot"], "user": limits["user"], track: cmd.Limit}
	}
	state, err := b.svc.WriteMemoryTrack(home, cmd.BotID, track, cmd.Text, cmd.MemoryRevision, limits)
	if err != nil {
		return dshapi.DshbotMemoryReceipt{}, err
	}
	return dshapi.DshbotMemoryReceipt{
		BotID:             cmd.BotID,
		Track:             track,
		MemoryRevision:    state.Revision,
		DshbotMemoryTrack: memoryTrackOf(state),
		View:              b.svc.SettingsView(),
	}, nil
}

// DshbotSearchMemory is the native substring search — the plugin's
// memory/search endpoint never existed in the carried version, so this is the
// first-class implementation of what the desktop already fell back to.
func (b *Backend) DshbotSearchMemory(ctx context.Context, botID, query string) ([]dshapi.MemorySearchHit, error) {
	if _, err := b.findItem(botID); err != nil {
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
	hits := SearchMemory(tracks, query)
	out := make([]dshapi.MemorySearchHit, 0, len(hits))
	for _, hit := range hits {
		out = append(out, dshapi.MemorySearchHit{Track: hit.Track, Text: hit.Text})
	}
	return out, nil
}

// memorySnapshotForPrompt serves the bridge's persona section: the frozen
// dual-track snapshot with per-entry sanitization (memory.js
// readMemorySnapshot).
func (b *Backend) memorySnapshotForPrompt(botID string) (SanitizedMemorySnapshot, error) {
	home, err := b.memoryHome()
	if err != nil {
		// lib/index.js:557: a missing DSH_HOME degrades to an empty snapshot,
		// never blocks the persona.
		return SanitizedMemorySnapshot{}, nil
	}
	return ReadMemorySnapshot(home, botID)
}

// ApplyMemoryTool is the bridge tool entry: the memory/remember agent tools
// forward here. The bot is always the derived principal, never a payload
// field. Result detail strings mirror the plugin's tool render
// (lib/index.js:375-385).
func (b *Backend) ApplyMemoryTool(botID string, ops []MemoryOp) (map[string]any, error) {
	item, err := b.findItem(botID)
	if err != nil {
		return nil, err
	}
	if item.Kind == "room" {
		return nil, fmt.Errorf("memory is only available in a 1:1 bot session")
	}
	home, err := b.memoryHome()
	if err != nil {
		return nil, err
	}
	limits := b.memoryLimits()
	result, err := b.svc.ApplyMemoryOps(home, botID, ops, nil, limits)
	if err != nil {
		return nil, err
	}
	track := "bot"
	if len(ops) > 0 && ops[0].Track == "user" {
		track = "user"
	}
	snapshot := result.Snapshot[track]
	label := "Notes"
	if track == "user" {
		label = "User memory"
	}
	used := len(snapshot.Text)
	skipped := ""
	if len(result.Skipped) > 0 {
		noun := "entries"
		if len(result.Skipped) == 1 {
			noun = "entry"
		}
		skipped = fmt.Sprintf(" Skipped %d duplicate %s.", len(result.Skipped), noun)
	}
	return map[string]any{
		"ok":     true,
		"detail": fmt.Sprintf("%s: %d/%d chars used.%s", label, used, limits[track], skipped),
	}, nil
}

// encodeJSON is a small helper for the raw view endpoints.
func encodeJSON(value any, out any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
