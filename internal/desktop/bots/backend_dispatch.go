package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// DispatchBridged is the /desktop/bots control-plane entry. The calling bot
// is always the principal derived from the authenticated session id — never
// a payload field. Actions are read-mostly prompt/guard facts plus the
// memory tool writes; everything the bridge needs is assembled here so the
// JavaScript overlay stays rule-free.
//
// "catalog" is the one sessionless action: it is the bridge's cache feed, not
// bot-scoped data — the same exposure the vendored plugin gives every plugin
// through its in-process scope. Every other action requires the derived bot.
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
			Hidden       bool         `json:"hidden"`
		}
		entries := []entry{}
		for _, candidate := range b.svc.Items() {
			entries = append(entries, entry{
				Capabilities: candidate.Capabilities,
				Model:        candidate.Model,
				ID:           candidate.ID,
				Kind:         candidate.Kind,
				SessionID:    candidate.SessionID,
				Name:         candidate.Name,
				Title:        candidate.Title,
				Description:  candidate.Description,
				MemberBotIDs: candidate.MemberBotIDs,
				Hidden:       candidate.Hidden,
			})
		}
		return map[string]any{
			"revision": b.revision(),
			"items":    entries,
		}, nil
	}
	item, ok := b.svc.Item(botID)
	if !ok {
		return nil, fmt.Errorf("%w: bot %s", ErrNotFound, botID)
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

	case "notepad":
		// routine_notepad is a routine-runtime tool; the routine runtime is
		// phase 6c, so the bridge does not register the tool in 6b1 and this
		// action is unreachable. It exists so 6c only wires the overlay.
		return nil, deferred("routine notepad")
	}
	return nil, fmt.Errorf("bots: unknown action %q", action)
}
