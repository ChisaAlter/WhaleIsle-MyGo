package gitwork

import (
	"context"
	"strings"

	desktopgit "whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
)

// CommitGenerationState reports whether title-bar commit message generation is
// currently running and its latest user-facing failure sentence.
func (c *Controller) CommitGenerationState() (generating bool, failure string) {
	if c == nil {
		return false, ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.commitGenerating, c.commitGenErr
}

// TakeGeneratedCommitMessage consumes the generated commit copy at most once.
func (c *Controller) TakeGeneratedCommitMessage() (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.commitGenPending == nil {
		return "", false
	}
	text := *c.commitGenPending
	c.commitGenPending = nil
	return text, true
}

// GenerateCommitMessage generates a commit message for uncommitted changes in
// root and queues it for the next painted frame without clobbering manual edits.
func (c *Controller) GenerateCommitMessage(win any, root string) {
	if !c.allowsLocal(strings.TrimSpace(root)) {
		return
	}
	if c.quitting() {
		return
	}
	c.mu.Lock()
	if c.commitGenerating {
		c.mu.Unlock()
		return
	}
	c.commitGenerating = true
	c.commitGenErr = ""
	c.publishLocked()
	c.mu.Unlock()
	c.updateWindow(win, nil)

	parentCtx := c.lifecycleContext()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, CommitGenerationTimeout)
		defer cancel()
		if !c.allowsLocal(root) {
			c.mu.Lock()
			c.commitGenerating = false
			c.publishLocked()
			c.mu.Unlock()
			c.updateWindow(win, nil)
			return
		}
		generated, err := desktopgit.GenerateWorktreeCommitMessage(ctx, root)
		current := c.allowsLocal(root)
		c.mu.Lock()
		c.commitGenerating = false
		if !current {
			c.commitGenPending = nil
		} else if err != nil {
			c.commitGenErr = errcopy.Sentence(err)
		} else if text := strings.TrimSpace(generated.Text()); text != "" {
			c.commitGenPending = &text
			c.commitGenErr = ""
		}
		c.publishLocked()
		c.mu.Unlock()
		c.updateWindow(win, nil)
	}()
}
