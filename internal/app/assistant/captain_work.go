package assistantctl

import (
	"context"
	"fmt"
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
// resent), and every interrupted execution with a tracked item gets the
// outcome comment so the owner sees what happened.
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
	for _, x := range service.InterruptActiveWork() {
		if x.ItemUID == "" {
			continue
		}
		text := fmt.Sprintf("Worker 执行中断：应用重启前执行未完成（dispatchId=%s）。执行未自动重发；如需继续请重新分派。", x.DispatchID)
		if _, err := service.Apply(captain.Command{
			Type:      captain.CmdComment,
			UID:       x.ItemUID,
			RequestID: x.DispatchID + "/interrupted",
			Text:      &text,
		}, captain.BotPrincipal(x.BotID)); err != nil {
			s.mu.Lock()
			s.captainWorkError = assistantFaultText("captain.work.interrupt", err)
			s.mu.Unlock()
		}
	}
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
	runner := captain.NewWorkRunner(ctx, service, captain.WorkerHost{Client: client}, userData, forbidden, func(err error) {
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
