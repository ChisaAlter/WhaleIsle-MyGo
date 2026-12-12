package mcpconfig

import "context"

// OperationContext owns foreground actions for this attached Host. Hiding the
// settings page stops health polling without interrupting an OAuth browser flow.
func (c *Controller) OperationContext() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.operationContext == nil {
		c.operationContext, c.operationCancel = context.WithCancel(context.Background())
	}
	return c.operationContext
}

// CancelOperations retires this Host permanently, including actions whose
// callbacks were queued before the controller was replaced.
func (c *Controller) CancelOperations() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopHealthRefreshLocked()
	c.cancelHealthReadLocked()
	c.retired = true
	c.hostGen++
	if c.operationContext == nil {
		c.operationContext, c.operationCancel = context.WithCancel(context.Background())
	}
	c.operationCancel()
}

// ResetForHost detaches the previous Host, clears all cached rows/drafts/errors,
// and prepares a fresh generation so late responses from the prior Host are dropped.
func (c *Controller) ResetForHost() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopHealthRefreshLocked()
	c.cancelHealthReadLocked()
	if c.operationCancel != nil {
		c.operationCancel()
	}
	c.operationContext, c.operationCancel = context.WithCancel(context.Background())
	c.retired = false
	c.hostGen++
	c.revision++
	c.state = Snapshot{}
}
