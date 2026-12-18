package assistantctl

import (
	"crypto/rand"
	"errors"
	"fmt"

	"whaleisle/internal/desktop/captain"
)

// Captain owner writes from the native UI run through here, mirroring the
// proactive panel's mutate: journal I/O stays off the UI thread, one write at
// a time owns the busy flag, and completion invalidates the window through
// the injected callback. The principal is always the owner — the Host bridge
// path (DispatchBridged) derives bot principals instead.

// CaptainWriteState is the panel-visible state of the latest owner write.
type CaptainWriteState struct {
	Busy     bool
	Error    string
	Conflict bool
}

// CaptainWriteState returns the current write state.
func (s *Service) CaptainWriteState() CaptainWriteState {
	if s == nil {
		return CaptainWriteState{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return CaptainWriteState{Busy: s.captainWriteBusy, Error: s.captainWriteError, Conflict: s.captainWriteConflict}
}

// ApplyCaptainOwner applies one owner-principal command off the calling
// thread. A fresh request ID is generated per call so Host retries never
// collide with UI actions; invalidate runs after the write lands either way.
// Concurrent calls while busy are dropped — the UI disables its mutation
// buttons on the busy flag.
func (s *Service) ApplyCaptainOwner(cmd captain.Command, invalidate func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.captainWriteBusy || s.captain == nil {
		s.mu.Unlock()
		return
	}
	service := s.captain
	s.captainWriteBusy = true
	s.captainWriteError = ""
	s.captainWriteConflict = false
	s.mu.Unlock()
	if invalidate != nil {
		invalidate()
	}
	go func() {
		if cmd.RequestID == "" {
			cmd.RequestID = "ui-" + rand.Text()
		}
		_, err := service.Apply(cmd, captain.OwnerPrincipal())
		s.mu.Lock()
		s.captainWriteBusy = false
		if err != nil {
			var coded *captain.Error
			if errors.As(err, &coded) {
				s.captainWriteConflict = coded.Code == captain.ErrCodeItemChanged
				s.captainWriteError = assistantFaultText("captain.write", fmt.Errorf("%s", coded.Message))
			} else {
				s.captainWriteError = assistantFaultText("captain.write", err)
			}
		}
		s.mu.Unlock()
		if invalidate != nil {
			invalidate()
		}
	}()
}

// CaptainOwnerCommand convenience builders keep the command assembly next to
// the write path so cmd/whaleisle only forwards the user's intent.

// CaptainAcceptCommand builds an owner_accept with optimistic concurrency.
func CaptainAcceptCommand(uid string, revision int) captain.Command {
	rev := revision
	return captain.Command{Type: captain.CmdOwnerAccept, UID: uid, ExpectedRevision: &rev}
}

// CaptainSnoozeCommand builds a snooze until the unix-milli timestamp.
func CaptainSnoozeCommand(uid string, revision int, until int64) captain.Command {
	rev := revision
	return captain.Command{Type: captain.CmdSnooze, UID: uid, ExpectedRevision: &rev, Until: &until}
}

// CaptainReassignCommand builds a reassignment to another bot.
func CaptainReassignCommand(uid string, revision int, toBotID string) captain.Command {
	rev := revision
	return captain.Command{Type: captain.CmdReassign, UID: uid, ExpectedRevision: &rev, ToBotID: toBotID, ToAssignee: captain.AssigneeBot}
}

// CaptainCancelCommand builds a reasoned cancellation.
func CaptainCancelCommand(uid string, revision int, reason string) captain.Command {
	rev := revision
	return captain.Command{Type: captain.CmdCancel, UID: uid, ExpectedRevision: &rev, Reason: &reason}
}

// CaptainCommentCommand builds an owner comment; on a needs_you item the
// service resolves the structured question with it (phase-1 rule).
func CaptainCommentCommand(uid string, revision int, text string) captain.Command {
	rev := revision
	return captain.Command{Type: captain.CmdComment, UID: uid, ExpectedRevision: &rev, Text: &text}
}
