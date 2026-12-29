package captain

import (
	"fmt"
)

// Parking (execution-parking.js): a transport-class failure moves the
// execution to parked with a reason and a deadline instead of failing it;
// resume re-enters the lifecycle without resending anything, and expiry
// settles failed with park_deadline_exceeded, releasing the slot and writing
// the item outcome atomically.

// ParkWork moves one execution to parked, conditional on (epoch, expected
// states). The deadline is fixed at the first park; later re-parks (a failed
// resume keeps the original deadline, mirroring deliverResume's re-park).
// A stale park is a no-op returning the current row.
func (s *Service) ParkWork(dispatchID string, epoch int, expected []string, reason, step string) (*Execution, error) {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return nil, fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	matched := x.AttemptEpoch == epoch
	if matched {
		matched = false
		for _, want := range expected {
			if x.State == want {
				matched = true
				break
			}
		}
	}
	if !matched {
		dup := *x
		return &dup, nil
	}
	now := s.now().UnixMilli()
	updated := *x
	updated.ParkedFrom = x.State
	updated.State = WorkParked
	updated.ParkedReason = reason
	updated.ParkedStep = step
	if updated.ParkedDeadline == 0 {
		updated.ParkedDeadline = now + ParkDeadlineMs
	}
	updated.UpdatedAt = now
	if err := s.commit(record{Type: "execution", Execution: &updated}); err != nil {
		return nil, err
	}
	s.executions[dispatchID] = &updated
	s.version.Add(1)
	s.notifySubsLocked()
	dup := updated
	return &dup, nil
}

// ResumeWork moves a parked execution back to running so its lifecycle
// re-enters at the parked step, conditional on (epoch, parked). The parking
// fields clear; the deadline is forgotten with them because a settled or
// re-parked row always writes fresh ones.
func (s *Service) ResumeWork(dispatchID string, epoch int) (*Execution, bool, error) {
	defer s.maybeCompact()
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.executions[dispatchID]
	if !ok {
		return nil, false, fail(ErrCodeNotFound, fmt.Sprintf("execution %s was not found", dispatchID))
	}
	if x.AttemptEpoch != epoch || x.State != WorkParked {
		dup := *x
		return &dup, false, nil
	}
	updated := *x
	updated.State = x.ParkedFrom
	if updated.State == "" || updated.State == WorkParked {
		updated.State = WorkRunning
	}
	updated.ParkedReason = ""
	updated.ParkedStep = ""
	updated.ParkedFrom = ""
	updated.ParkedDeadline = 0
	updated.UpdatedAt = s.now().UnixMilli()
	if err := s.commit(record{Type: "execution", Execution: &updated}); err != nil {
		return nil, false, err
	}
	s.executions[dispatchID] = &updated
	s.version.Add(1)
	s.notifySubsLocked()
	dup := updated
	return &dup, true, nil
}

// ListParkedWork returns every parked execution, oldest first (the reaper's
// scan, listParkedExecutions in execution-parking.js).
func (s *Service) ListParkedWork() []*Execution {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*Execution{}
	for _, id := range s.execOrder {
		if x := s.executions[id]; x.State == WorkParked {
			dup := *x
			out = append(out, &dup)
		}
	}
	return out
}
