package captain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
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
	case "work/start":
		// The async execution entry: validates, reserves the row idempotently
		// and returns immediately; the lifecycle runner picks the row up.
		var in struct {
			Principal  Principal `json:"principal"`
			Title      string    `json:"title"`
			Prompt     string    `json:"prompt"`
			Cwd        string    `json:"cwd"`
			Into       string    `json:"into"`
			BaseRef    string    `json:"baseRef"`
			Branch     string    `json:"branchName"`
			ItemUID    string    `json:"itemUid"`
			DoneMeans  string    `json:"doneMeans"`
			VerifyArgv []string  `json:"verifyArgv"`
			Machine    string    `json:"machine"`
			RequestID  string    `json:"requestId"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if in.Principal.owner() {
			return nil, fail(ErrCodeNotOwner, "the control plane never acts as the owner")
		}
		if in.Principal.Kind != "bot" || in.Principal.BotID == "" {
			return nil, fail(ErrCodeNotOwner, "work executions require a bot principal")
		}
		spec := Spec{
			Title: in.Title, Prompt: in.Prompt, Cwd: in.Cwd, Into: in.Into,
			BaseRef: in.BaseRef, BranchName: in.Branch, DoneMeans: in.DoneMeans,
			VerifyArgv: in.VerifyArgv,
		}
		switch in.Machine {
		case "", "local":
			spec.Carrier = CarrierLocal
		case "ssh":
			spec.Carrier = CarrierSSH
		default:
			return nil, fail(ErrCodeInvalidArgument, "machine must be local or ssh")
		}
		return s.SubmitWork(spec, in.ItemUID, in.RequestID, in.Principal.BotID)
	case "work/list":
		var in struct {
			BotID    string `json:"botId"`
			OpenOnly bool   `json:"openOnly"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.ListWork(in.BotID, in.OpenOnly), nil
	case "work/status":
		var in struct {
			DispatchID string `json:"dispatchId"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.DispatchID) == "" {
			return nil, fail(ErrCodeInvalidArgument, "dispatchId is required")
		}
		return s.GetWork(in.DispatchID)
	case "turn/check":
		// The turn-end obligation gate. The bridge listener passes the Host
		// turn identity and the turn's assistant text; obligations come back
		// for one steered intercept. Read-only for the journal: only the
		// in-memory interception budget mutates.
		var in struct {
			Principal     Principal `json:"principal"`
			SessionID     string    `json:"sessionId"`
			Turn          int64     `json:"turn"`
			TurnStartedAt int64     `json:"turnStartedAt"`
			Text          string    `json:"text"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if in.Principal.owner() {
			return nil, fail(ErrCodeNotOwner, "the control plane never acts as the owner")
		}
		if in.Principal.Kind != "bot" || in.Principal.BotID == "" {
			return nil, fail(ErrCodeNotOwner, "turn checks require a bot principal")
		}
		const limitTurnText = 16000
		if len(in.Text) > limitTurnText {
			in.Text = in.Text[len(in.Text)-limitTurnText:]
		}
		return s.CheckTurnEnding(in.SessionID, in.Turn, in.TurnStartedAt, in.Text, in.Principal.BotID), nil
	case "decisions/read":
		// Bots read their own ledger only; a payload botId is never honored —
		// the derived principal is the scope.
		var in struct {
			Principal Principal `json:"principal"`
			ItemUID   string    `json:"itemUid"`
			Limit     int       `json:"limit"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		if in.Principal.owner() {
			return nil, fail(ErrCodeNotOwner, "the control plane never acts as the owner")
		}
		if in.Principal.Kind != "bot" || in.Principal.BotID == "" {
			return nil, fail(ErrCodeNotOwner, "decision reads require a bot principal")
		}
		uid := strings.TrimSpace(in.ItemUID)
		return map[string]any{
			"botId":     in.Principal.BotID,
			"decisions": s.ListDecisions(in.Principal.BotID, uid, in.Limit),
		}, nil
	}
	return nil, fmt.Errorf("captain: unknown action %q", action)
}

// DispatchBridged is the Host bridge entry: the caller has already derived the
// bot principal from the authenticated session binding, and any principal in
// the payload is a forgery attempt that is stripped, never honored. Owner
// principals are refused outright, so owner-only commands stay unreachable.
func (s *Service) DispatchBridged(ctx context.Context, action string, p Principal, payload json.RawMessage) (any, error) {
	if p.owner() || p.Kind != "bot" || p.BotID == "" {
		return nil, fail(ErrCodeNotOwner, "the bridge only acts as a bot derived from the session binding")
	}
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("captain payload must be an object")
	}
	delete(fields, "principal")
	principalJSON, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	fields["principal"] = principalJSON
	s.resolveBridgeRefs(action, fields, p)
	merged, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	return s.Dispatch(ctx, action, merged)
}

// resolveBridgeRefs applies the bridge-only conveniences of the tool schema:
// `mine` on list becomes the caller's bot id, and `#number` references resolve
// to uids (mirroring resolveItemUid in bot-tools-items.js).
func (s *Service) resolveBridgeRefs(action string, fields map[string]json.RawMessage, p Principal) {
	if action == "items/list" || action == "work/list" {
		mine := false
		if raw, ok := fields["mine"]; ok {
			_ = json.Unmarshal(raw, &mine)
			delete(fields, "mine")
		}
		if mine {
			if raw, err := json.Marshal(p.BotID); err == nil {
				fields["botId"] = raw
			}
		}
	}
	resolve := func(raw json.RawMessage) json.RawMessage {
		var ref string
		if err := json.Unmarshal(raw, &ref); err != nil {
			return raw
		}
		trimmed := strings.TrimSpace(ref)
		num := strings.TrimPrefix(trimmed, "#")
		if n, err := strconv.Atoi(num); err == nil && num != "" {
			if uid := s.UIDByNumber(n); uid != "" {
				if out, err := json.Marshal(uid); err == nil {
					return out
				}
			}
		}
		return raw
	}
	if raw, ok := fields["uid"]; ok {
		fields["uid"] = resolve(raw)
	}
	if raw, ok := fields["itemUid"]; ok {
		fields["itemUid"] = resolve(raw)
	}
	raw, ok := fields["command"]
	if !ok {
		return
	}
	var command map[string]json.RawMessage
	if err := json.Unmarshal(raw, &command); err != nil || command == nil {
		return
	}
	if uidRaw, ok := command["uid"]; ok {
		command["uid"] = resolve(uidRaw)
	}
	if prereqRaw, ok := command["prerequisites"]; ok {
		var prereqs []json.RawMessage
		if err := json.Unmarshal(prereqRaw, &prereqs); err == nil {
			for i := range prereqs {
				prereqs[i] = resolve(prereqs[i])
			}
			if out, err := json.Marshal(prereqs); err == nil {
				command["prerequisites"] = out
			}
		}
	}
	if out, err := json.Marshal(command); err == nil {
		fields["command"] = out
	}
}
