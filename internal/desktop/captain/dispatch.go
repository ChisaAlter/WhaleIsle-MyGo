package captain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
)

// Dispatch is the control-plane entry the Host overlay will call in phase 2.
// The principal field is only a placeholder carry-through: the future Host
// bridge derives the bot principal from the session binding, never from
// payload-controlled fields, and owner-only commands (owner_accept, snooze,
// unsnooze, owner status changes) stay unreachable from Dispatch because the
// bridge never mints an owner principal.
func (s *Service) Dispatch(ctx context.Context, action string, payload json.RawMessage) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	if !json.Valid(payload) || payload[0] != '{' {
		return nil, fmt.Errorf("captain payload must be an object")
	}
	switch action {
	case "items/add", "items/set", "items/comment", "items/link", "items/cancel":
		var in struct {
			Principal Principal `json:"principal"`
			Command   Command   `json:"command"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if action == "items/cancel" {
			in.Command.Type = CmdCancel
		}
		if in.Command.Type == "" {
			in.Command.Type = map[string]string{
				"items/add":     CmdCreate,
				"items/set":     CmdUpdate,
				"items/comment": CmdComment,
				"items/link":    CmdLink,
			}[action]
		}
		if in.Principal.owner() {
			return nil, fail(ErrCodeNotOwner, "the control plane never acts as the owner")
		}
		switch in.Command.Type {
		case CmdCreate, CmdUpdate, CmdCancel, CmdComment, CmdLink:
		default:
			return nil, fail(ErrCodeInvalidArgument, "command type "+in.Command.Type+" is not reachable from the control plane")
		}
		return s.Apply(in.Command, in.Principal)
	case "items/list":
		var filter ListFilter
		if err := json.Unmarshal(payload, &filter); err != nil {
			return nil, err
		}
		return s.List(filter), nil
	case "items/show":
		var in struct {
			UID    string `json:"uid"`
			Cursor string `json:"cursor,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.ShowItem(in.UID, in.Cursor)
	}
	return nil, fmt.Errorf("captain: unknown action %q", action)
}
