package projectctl

import (
	"context"
	"time"

	"whaleisle/internal/projectflow"
	"whaleisle/internal/store/session"
)

func (c *Controller) searchRequirementCatalog(win any, o *session.ProjectObserverState, query string) {
	snap := c.mgr.hostSnapshot()
	lc := c.mgr.lifecycleContext()
	c.mgr.mu.Lock()
	f, client := &c.flow, snap.Client
	if win == nil || o == nil || client == nil || c.mgr.observers[o] != c || f.client != client ||
		f.busy || !f.visible() || !f.listing.Available || !projectflow.ValidRequestSearch(query) || o.Host == "" {
		c.mgr.mu.Unlock()
		return
	}
	host, projectID, lead := o.Host, o.ProjectID, o.CoordinatorSessionID
	known := false
	for _, row := range f.listing.Projects {
		if row.ID == projectID && row.CoordinatorSessionID == lead && lead != "" {
			known = true
			break
		}
	}
	if !known || f.requestProjectID != projectID {
		c.mgr.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(lc, 20*time.Second)
	op := c.beginReadLocked(cancel)
	f.catalogRead = op
	generation, navigation := f.generation, f.navigation
	pending := &session.ProjectObserverRequestSearch{Query: query, Busy: true}
	pending.Cancel = func() {
		c.mgr.mu.Lock()
		defer c.mgr.mu.Unlock()
		if c.flow.catalogRead == op {
			c.finishReadLocked(op)
		}
	}
	o.RequestSearch = pending
	c.mgr.mu.Unlock()

	go func() {
		defer cancel()
		result, err := projectRPC(client).SearchRequests(ctx, projectID, query)
		c.mgr.updateWindow(win, func() {
			now := c.mgr.hostSnapshot()
			c.mgr.mu.Lock()
			defer c.mgr.mu.Unlock()
			f := &c.flow
			if !c.finishReadLocked(op) || c.mgr.observers[o] != c || now.Client != client ||
				f.client != client || f.generation != generation || f.navigation != navigation ||
				!f.visible() || f.requestProjectID != projectID || o.Host != host ||
				o.ProjectID != projectID || o.CoordinatorSessionID != lead || o.RequestSearch != pending {
				return
			}
			if err != nil {
				// Scope and transport errors are not valid empty searches.
				o.RequestSearch = &session.ProjectObserverRequestSearch{Query: query, Failed: true}
				return
			}
			o.RequestSearch = &session.ProjectObserverRequestSearch{Query: query, Result: result}
		})
	}()
}
