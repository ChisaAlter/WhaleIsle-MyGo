package session

import (
	"context"
	"errors"
	"time"
)

// VisualReplyInteractive is a lifetime handle, never a browser/native bridge.
// The opener receives only a durable, authorized HTML snapshot, not file paths,
// URLs, account credentials, or a Host client.
type VisualReplyInteractive interface {
	Done() <-chan struct{}
	Close() error
}

// VisualReplySurface exposes layout and palette only, never page evaluation.
type VisualReplySurface interface {
	Present(x, y, width, height, clipX, clipY, clipWidth, clipHeight int, appearance string, variables map[string]string) error
}

func (s *Store) ToggleVisualReplyExpanded() {
	s.mu.Lock()
	s.visualReply.InteractiveExpanded = !s.visualReply.InteractiveExpanded
	s.mu.Unlock()
	s.fire()
}

type visualReplyInteraction struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// OpenInteractiveVisualReply must run off the GUI thread after an explicit
// per-document gesture. It owns the helper until close, session/Host change,
// replacement, context cancellation or helper exit. A failed launch preserves
// source/save access and never falls back to running HTML in the main process.
func (s *Store) OpenInteractiveVisualReply(ctx context.Context, sessionID, attachmentID string, open func(context.Context, string) (VisualReplyInteractive, error)) {
	if open == nil || ctx.Err() != nil {
		return
	}
	readCtx, stopRead := context.WithTimeout(ctx, 30*time.Second)
	token := s.loadVisualReply(readCtx, sessionID, attachmentID)
	stopRead()
	if token == 0 {
		return
	}
	// Ensure any prior helper finishes closing before mounting the replacement
	// so at most one isolated preview helper runs at any time.
	if err := s.WaitInteractiveVisualReplyClosed(ctx); err != nil {
		return
	}
	s.mu.Lock()
	v := &s.visualReply
	if ctx.Err() != nil || s.client == nil || s.selectedID != sessionID || v.SessionID != sessionID || v.AttachmentID != attachmentID || v.generation != s.followGeneration || !v.Ready || v.token != token || s.visualReplyToken != token || v.stopGen != s.interactiveVisualReplyStopGen {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	op := &visualReplyInteraction{cancel: cancel, done: make(chan struct{})}
	if s.interactiveVisualReplyOps == nil {
		s.interactiveVisualReplyOps = make(map[*visualReplyInteraction]struct{})
	}
	s.interactiveVisualReplyOps[op] = struct{}{}
	v.interaction = op
	v.InteractiveLoading = true
	v.InteractiveActive = false
	v.InteractiveError = ""
	html := v.HTML
	s.mu.Unlock()
	s.fire()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.interactiveVisualReplyOps, op)
		s.mu.Unlock()
		close(op.done)
	}()

	handle, err := open(ctx, html)
	if err == nil && handle == nil {
		err = errors.New("isolated preview returned no lifetime handle")
	}
	if err == nil {
		err = ctx.Err()
	}
	s.mu.Lock()
	current := s.ownsInteractiveVisualReplyLocked(op, sessionID, token)
	if current {
		s.visualReply.InteractiveLoading = false
		s.visualReply.InteractiveActive = err == nil
		if err == nil {
			s.visualReply.Surface, _ = handle.(VisualReplySurface)
		}
		if err != nil {
			s.visualReply.InteractiveError = faultText("visualReply.interactive", err)
			s.visualReply.interaction = nil
			s.visualReply.Surface = nil
		}
		s.invalidateViewLocked()
	}
	s.mu.Unlock()
	if current {
		s.fire()
	}
	if !current || err != nil {
		if handle != nil {
			_ = handle.Close()
		}
		return
	}

	select {
	case <-ctx.Done():
	case <-handle.Done():
	}
	closeErr := handle.Close()
	s.mu.Lock()
	current = s.ownsInteractiveVisualReplyLocked(op, sessionID, token)
	if current {
		s.visualReply.interaction = nil
		s.visualReply.Surface = nil
		s.visualReply.InteractiveActive = false
		s.visualReply.InteractiveLoading = false
		if closeErr != nil {
			s.visualReply.InteractiveError = faultText("visualReply.interactiveClose", closeErr)
		}
		s.invalidateViewLocked()
	}
	s.mu.Unlock()
	if current {
		s.fire()
	}
}

func (s *Store) ownsInteractiveVisualReplyLocked(op *visualReplyInteraction, sessionID string, token uint64) bool {
	v := &s.visualReply
	return s.client != nil && s.selectedID == sessionID && v.SessionID == sessionID && v.generation == s.followGeneration && v.token == token && s.visualReplyToken == token && v.interaction == op
}

func (s *Store) stopInteractiveVisualReplyLocked() {
	s.interactiveVisualReplyStopGen++
	if op := s.visualReply.interaction; op != nil {
		op.cancel()
	}
	for op := range s.interactiveVisualReplyOps {
		op.cancel()
	}
	s.visualReply.interaction = nil
	s.visualReply.Surface = nil
	s.visualReply.InteractiveLoading = false
	s.visualReply.InteractiveActive = false
}

// StopInteractiveVisualReply leaves the authorized source and static preview
// available. Cancellation does not block the GUI waiting for the helper's job.
func (s *Store) StopInteractiveVisualReply() {
	s.mu.Lock()
	s.stopInteractiveVisualReplyLocked()
	s.mu.Unlock()
	s.fire()
}

// WaitInteractiveVisualReplyClosed waits until all active or closing
// interactive visual reply helpers have finished handle.Close(), or until ctx
// expires. Callers must invoke this off the GUI thread (e.g. during shutdown).
func (s *Store) WaitInteractiveVisualReplyClosed(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		s.mu.Lock()
		var waitCh <-chan struct{}
		for op := range s.interactiveVisualReplyOps {
			waitCh = op.done
			break
		}
		s.mu.Unlock()
		if waitCh == nil {
			return nil
		}
		select {
		case <-waitCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
