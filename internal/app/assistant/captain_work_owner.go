package assistantctl

// Owner actions on captain work executions: like the item owner writes, the
// merge/discard/stop actions serialize on the captain write busy flag and
// run their journal and git I/O off the UI thread. Inspect is a read-only
// fetch cached per service mutation epoch — the pane's frame loop calls it
// every frame and the first call after a version change fetches once.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"whaleisle/internal/desktop/captain"
)

// CaptainInspectView is the pane-visible state of one execution's
// merge-review facts.
type CaptainInspectView struct {
	Loading    bool
	Inspection *captain.WorkInspection
	Error      string
}

type captainInspectEntry struct {
	version    uint64
	inspection *captain.WorkInspection
	err        string
	inFlight   bool
}

// CaptainWorkInspection returns the cached inspection for dispatchID,
// fetching it off the calling thread when the cache is empty or stale for
// the service's mutation epoch. The fetch dedups per dispatch id: repeated
// frame calls while one fetch runs all observe the loading state.
func (s *Service) CaptainWorkInspection(dispatchID string, invalidate func()) CaptainInspectView {
	if s == nil {
		return CaptainInspectView{}
	}
	s.mu.Lock()
	service := s.captain
	if service == nil {
		s.mu.Unlock()
		return CaptainInspectView{}
	}
	version := service.Version()
	if s.captainInspect == nil {
		s.captainInspect = map[string]captainInspectEntry{}
	}
	entry, ok := s.captainInspect[dispatchID]
	if ok && entry.version == version && !entry.inFlight {
		out := CaptainInspectView{Inspection: entry.inspection, Error: entry.err}
		s.mu.Unlock()
		return out
	}
	if ok && entry.inFlight {
		s.mu.Unlock()
		return CaptainInspectView{Loading: true}
	}
	entry = captainInspectEntry{version: version, inFlight: true}
	s.captainInspect[dispatchID] = entry
	s.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		inspection, err := service.InspectWork(ctx, dispatchID)
		cancel()
		s.mu.Lock()
		stored := captainInspectEntry{version: version}
		if err != nil {
			stored.err = assistantFaultText("captain.work.inspect", err)
		} else {
			stored.inspection = inspection
		}
		s.captainInspect[dispatchID] = stored
		s.mu.Unlock()
		if invalidate != nil {
			invalidate()
		}
	}()
	return CaptainInspectView{Loading: true}
}

// CaptainWorkActionResult is the outcome of the last owner work action, for
// the pane's inline reporting: classified error plus the merge payload
// (conflict files, auto-accept block reason) when there is one.
type CaptainWorkActionResult struct {
	Kind         string
	DispatchID   string
	Error        string
	ErrorCode    string
	Conflict     bool
	MergeOutcome *captain.MergeOutcome
}

// CaptainWorkActionResult returns the latest action outcome.
func (s *Service) CaptainWorkActionResult() CaptainWorkActionResult {
	if s == nil {
		return CaptainWorkActionResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captainWorkResult
}

// runCaptainWorkAction serializes one owner work action on the captain write
// busy flag, mirroring ApplyCaptainOwner's threading contract.
func (s *Service) runCaptainWorkAction(kind, dispatchID string, invalidate func(), action func(service *captain.Service) error) {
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
	s.captainWorkResult = CaptainWorkActionResult{}
	s.mu.Unlock()
	if invalidate != nil {
		invalidate()
	}
	go func() {
		err := action(service)
		s.mu.Lock()
		s.captainWriteBusy = false
		if err != nil {
			result := CaptainWorkActionResult{Kind: kind, DispatchID: dispatchID}
			var coded *captain.Error
			if errors.As(err, &coded) {
				result.ErrorCode = coded.Code
				result.Conflict = coded.Code == captain.ErrCodePublishConflict
				result.Error = assistantFaultText("captain.work."+kind, fmt.Errorf("%s", coded.Message))
			} else {
				result.Error = assistantFaultText("captain.work."+kind, err)
			}
			s.captainWorkResult = result
		}
		s.mu.Unlock()
		if invalidate != nil {
			invalidate()
		}
	}()
}

// MergeCaptainWork runs the owner merge with the CAS expectations the pane
// read from its inspection.
func (s *Service) MergeCaptainWork(dispatchID, expectedTargetOid, expectedSourceTreeOid string, invalidate func()) {
	s.runCaptainWorkAction("merge", dispatchID, invalidate, func(service *captain.Service) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		outcome, err := service.MergeWork(ctx, dispatchID, expectedTargetOid, expectedSourceTreeOid)
		s.mu.Lock()
		result := s.captainWorkResult
		result.Kind = "merge"
		result.DispatchID = dispatchID
		result.MergeOutcome = outcome
		s.captainWorkResult = result
		s.mu.Unlock()
		return err
	})
}

// DiscardCaptainWork reclaims the execution's worktree and branch.
func (s *Service) DiscardCaptainWork(dispatchID string, invalidate func()) {
	s.runCaptainWorkAction("discard", dispatchID, invalidate, func(service *captain.Service) error {
		s.mu.Lock()
		userData := s.captainUserData
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return service.DiscardWork(ctx, userData, dispatchID)
	})
}

// StopCaptainWork cancels the Host turn when the execution is active and
// settles it canceled. The conditional settle inside the domain means a turn
// completing first simply wins — the owner's stop then no-ops.
func (s *Service) StopCaptainWork(dispatchID string, invalidate func()) {
	s.runCaptainWorkAction("stop", dispatchID, invalidate, func(service *captain.Service) error {
		x, needsHostCancel, err := service.StopWork(dispatchID)
		if err != nil || !needsHostCancel {
			return err
		}
		s.mu.Lock()
		client := s.captainWorkClient
		s.mu.Unlock()
		if client == nil || x.WorkerSessionID == "" {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// A cancel failure is not fatal: the execution is already settled
		// canceled, and the turn's late completion can no longer overwrite it.
		_ = captain.WorkerHost{Client: client}.StopWorker(ctx, x.WorkerSessionID)
		return nil
	})
}

// RefreshCaptainWorkInspection drops the cached inspection so the next frame
// fetches it again, then fetches immediately.
func (s *Service) RefreshCaptainWorkInspection(dispatchID string, invalidate func()) CaptainInspectView {
	if s == nil {
		return CaptainInspectView{}
	}
	s.mu.Lock()
	if s.captainInspect != nil {
		delete(s.captainInspect, dispatchID)
	}
	s.mu.Unlock()
	return s.CaptainWorkInspection(dispatchID, invalidate)
}
