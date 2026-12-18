package assistantctl

import (
	"context"
	"encoding/json"
	"errors"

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
