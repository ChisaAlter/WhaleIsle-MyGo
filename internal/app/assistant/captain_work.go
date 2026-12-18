package assistantctl

import (
	"context"
	"os"

	"whaleisle/internal/desktop/captain"
	"whaleisle/internal/dsh"
)

// Captain work executions: the app-layer lifecycle owner. The runner binds
// to the connected Host exactly like the proactive runner — losing the Host
// cancels observation, and restart recovery interrupts unfinished turns
// without resending them.

// OpenCaptainWork runs the restart-recovery pass once the durable store is
// attached: running/verifying rows become interrupted (the turns are never
// resent). The interruption and its owner-visible item comment commit in one
// journal transaction inside the service, so there is nothing left to write
// here.
func (s *Service) OpenCaptainWork() {
	if s == nil {
		return
	}
	s.mu.Lock()
	service := s.captain
	s.mu.Unlock()
	if service == nil {
		return
	}
	service.InterruptActiveWork()
}

// BindCaptainWorkRunner attaches a Host-scoped captain work runner (or closes
// the previous runner when client is nil), mirroring BindProactiveRunner.
func (s *Service) BindCaptainWorkRunner(ctx context.Context, client *dsh.Client) {
	if s == nil {
		return
	}
	host := s.safeHost()
	dshHome := host.DshHome()
	s.mu.Lock()
	previous := s.captainWorkRunner
	s.captainWorkRunner = nil
	s.captainWorkClient = client
	service := s.captain
	userData := s.captainUserData
	s.mu.Unlock()
	if previous != nil {
		previous.Close()
	}
	if client == nil || service == nil || userData == "" {
		return
	}
	home, _ := os.UserHomeDir()
	forbidden := []string{home, dshHome, userData}
	runner := captain.NewWorkRunner(ctx, service, captain.WorkerHost{Client: client}, userData, forbidden, dshHome, func(err error) {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		s.captainWorkError = assistantFaultText("captain.work.runner", err)
		s.mu.Unlock()
	})
	s.mu.Lock()
	if s.captain == service && ctx.Err() == nil {
		s.captainWorkRunner = runner
		runner = nil
	}
	s.mu.Unlock()
	if runner != nil {
		runner.Close()
	}
}

// StopCaptainWorkRunner closes any active Host-bound captain work runner.
func (s *Service) StopCaptainWorkRunner() {
	s.BindCaptainWorkRunner(context.Background(), nil)
}

// CaptainWorkError surfaces the last runner fault for diagnostics.
func (s *Service) CaptainWorkError() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captainWorkError
}
