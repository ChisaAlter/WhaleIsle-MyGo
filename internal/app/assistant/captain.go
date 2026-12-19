package assistantctl

import (
	"context"
	"encoding/json"
	"errors"

	"whaleisle/internal/desktop/bots"
	"whaleisle/internal/desktop/captain"
)

// OpenCaptain opens the durable Captain work-item storage under userData. It
// runs inside the deferred cold-store phase so cold start never blocks on it,
// mirroring OpenProactive.
func (s *Service) OpenCaptain(userData string) {
	if s == nil {
		return
	}
	service, err := captain.Open(userData)
	s.AttachCaptain(service, err)
	s.mu.Lock()
	s.captainUserData = userData
	s.mu.Unlock()
	s.OpenCaptainWork()
}

// AttachCaptain attaches the Captain work-item service and optional open error.
func (s *Service) AttachCaptain(service *captain.Service, loadErr error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.captain = service
	if loadErr != nil {
		s.captainLoadError = assistantFaultText("captain.open", loadErr)
	} else {
		s.captainLoadError = ""
	}
	s.mu.Unlock()
}

// CaptainService returns the attached Captain work-item service (may be nil).
func (s *Service) CaptainService() *captain.Service {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captain
}

// DispatchCaptain routes control-plane Captain requests to the service. The
// Host overlay of phase 2 will reach this through the install control server.
func (s *Service) DispatchCaptain(ctx context.Context, action string, payload json.RawMessage) (any, error) {
	if s == nil {
		return nil, errors.New("captain work-item storage is not available")
	}
	s.mu.Lock()
	service, loadErr := s.captain, s.captainLoadError
	s.mu.Unlock()
	if service == nil {
		if loadErr == "" {
			loadErr = "captain work-item storage is not available"
		}
		return nil, errors.New(loadErr)
	}
	return service.Dispatch(ctx, action, payload)
}

// DispatchCaptainFromHost is the Host bridge entry behind /desktop/captain.
// The bot principal is derived here from the calling Host session id through
// the cached dshbot catalog roster — the only authoritative session→bot
// mapping available to Go — never from payload-controlled fields. Unknown or
// unmapped sessions are refused; the bridge can never act as the owner.
func (s *Service) DispatchCaptainFromHost(ctx context.Context, action, sessionID string, payload json.RawMessage) (any, error) {
	if s == nil {
		return nil, errors.New("captain work-item storage is not available")
	}
	s.mu.Lock()
	service, loadErr := s.captain, s.captainLoadError
	roster := s.dshbotRoster
	s.mu.Unlock()
	if service == nil {
		if loadErr == "" {
			loadErr = "captain work-item storage is not available"
		}
		return nil, errors.New(loadErr)
	}
	botID := ""
	if backend := s.NativeBotsBackend(); backend != nil {
		// Native catalog ownership: the dshbot roster mirror never updates
		// because the plugin is not mounted, so the bots service is the only
		// authoritative session→bot mapping.
		if item, ok := backend.Service().ItemBySession(sessionID); ok && item.Kind != "room" {
			botID = item.ID
		} else if _, memberBotID, decoded := bots.GroupMemberSessionIdentity(sessionID); decoded && memberBotID != "" {
			// Group member sessions carry no catalog item; the executing
			// member IS a catalog bot (needed so plan-step member turns can
			// update their work items through bot_items_*).
			if _, found := backend.Service().Item(memberBotID); found {
				botID = memberBotID
			}
		}
	} else if roster != nil {
		botID = roster.BotIDForSession(sessionID)
	}
	var value any
	var err error
	if botID == "" {
		err = captain.NewError(captain.ErrCodeItemsUnavailable, "this session is not a registered bot")
	} else {
		// turn/check keys the interception budget by session, so the authentic
		// envelope session id is injected here — a payload-controlled value
		// could otherwise fragment the budget.
		if action == "turn/check" {
			payload = injectSessionID(payload, sessionID)
		}
		value, err = service.DispatchBridged(ctx, action, captain.BotPrincipal(botID), payload)
	}
	if err != nil {
		// The install control plane flattens errors to strings; keep the domain
		// code machine-visible for the overlay and the model.
		var coded *captain.Error
		if errors.As(err, &coded) && coded.Code != "" {
			return nil, errors.New(coded.Code + ": " + coded.Message)
		}
		return nil, err
	}
	return value, nil
}

// injectSessionID rewrites the payload object with the authentic session id,
// preserving every other field. Malformed payloads pass through unchanged;
// the domain validation rejects them downstream.
func injectSessionID(payload json.RawMessage, sessionID string) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil || fields == nil {
		return payload
	}
	raw, err := json.Marshal(sessionID)
	if err != nil {
		return payload
	}
	fields["sessionId"] = raw
	out, err := json.Marshal(fields)
	if err != nil {
		return payload
	}
	return out
}
