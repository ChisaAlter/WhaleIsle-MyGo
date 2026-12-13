package skills

import (
	"context"
	"strings"
	"time"

	"whaleisle/internal/dsh/api"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/session"
	settingsstore "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

const (
	skillHubSearchTimeout  = 30 * time.Second
	skillHubInstallTimeout = 90 * time.Second
)

type hubState struct {
	open, searching, installing bool
	confirm                     *settingsstore.SkillHubHit
	err                         string
	source                      *session.Store
	target                      session.SkillTarget
	epoch                       uint64
	cancel                      context.CancelFunc
}

func (c *Controller) invalidateHubLocked() {
	if c.hub.cancel != nil {
		c.hub.cancel()
	}
	c.hub = hubState{epoch: c.hub.epoch + 1}
	c.hubHits = nil
	c.hubTarget = session.SkillTarget{}
}

func (c *Controller) hubTargetCurrent(source *session.Store, target session.SkillTarget, root string) bool {
	if source == nil || c.sessions() != source {
		return false
	}
	current, err := source.SkillInventoryTarget(root)
	return err == nil && current == target
}

func (c *Controller) hubScopeCurrent(source *session.Store, target session.SkillTarget) bool {
	if source == nil || c.sessions() != source {
		return false
	}
	current, err := source.SkillInventoryTarget(session.SkillRootUser)
	return err == nil && target.SameScope(current)
}

// HubAccess validates the active Skill Hub scope and returns the Settings
// projection for the Skill Hub dialog.
func (c *Controller) HubAccess() *settingsstore.SkillHubAccess {
	if c == nil {
		return &settingsstore.SkillHubAccess{}
	}
	c.mu.Lock()
	open, source, target, epoch := c.hub.open, c.hub.source, c.hub.target, c.hub.epoch
	c.mu.Unlock()

	if open && source != nil && !c.hubScopeCurrent(source, target) {
		c.mu.Lock()
		if c.hub.epoch == epoch {
			c.invalidateHubLocked()
		}
		c.mu.Unlock()
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	hub := &c.hub
	var confirm *settingsstore.SkillHubHit
	if hub.confirm != nil {
		copy := *hub.confirm
		confirm = &copy
	}
	return &settingsstore.SkillHubAccess{
		Open:             hub.open,
		Searching:        hub.searching,
		Installing:       hub.installing,
		Confirming:       confirm,
		Error:            hub.err,
		OnOpen:           c.OpenHub,
		OnClose:          c.CloseHub,
		OnCancelInstall:  c.CancelHubInstall,
		OnConfirmInstall: c.ConfirmHubInstall,
	}
}

// OpenHub opens the Skill Hub dialog bound to the current Host and root scope.
func (c *Controller) OpenHub() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.hub.searching || c.hub.installing {
		c.mu.Unlock()
		return
	}
	root := c.root
	c.mu.Unlock()

	source := c.sessions()
	var (
		target   session.SkillTarget
		errText  string
		hasScope bool
	)
	if source == nil {
		errText = i18n.T(i18n.KeyCmdRuntimeDisconnected)
	} else {
		var err error
		target, err = source.SkillInventoryTarget(root)
		if err != nil {
			errText = errcopy.Sentence(err)
			// Keep the selector usable if a former project target has no cwd.
			target, _ = source.SkillInventoryTarget(session.SkillRootUser)
		}
		hasScope = true
	}

	c.mu.Lock()
	if c.hub.searching || c.hub.installing {
		c.mu.Unlock()
		return
	}
	c.hub.open, c.hub.err, c.hub.confirm, c.hub.source = true, errText, nil, source
	if hasScope {
		c.hub.target = target
		if c.hubTarget != target {
			c.hubHits = nil
		}
	}
	c.mu.Unlock()
	c.refreshUI()
}

// CloseHub closes the Skill Hub dialog when no search or install is in flight.
func (c *Controller) CloseHub() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.hub.searching && !c.hub.installing {
		c.hub.open, c.hub.err, c.hub.confirm = false, "", nil
	}
	c.mu.Unlock()
	c.refreshUI()
}

// SelectHubRoot switches the target installation root (user/project) and
// retires results from the previous root.
func (c *Controller) SelectHubRoot(root string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.hub.searching || c.hub.installing {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	source := c.sessions()
	if source == nil {
		return
	}
	target, err := source.SkillInventoryTarget(root)

	c.mu.Lock()
	if c.hub.searching || c.hub.installing {
		c.mu.Unlock()
		return
	}
	if err != nil {
		c.hub.err = errcopy.Sentence(err)
	} else if target != c.hub.target || c.root != target.Root {
		open := c.hub.open
		c.invalidateHubLocked()
		c.root = target.Root
		c.hub.open, c.hub.source, c.hub.target = open, source, target
	}
	c.mu.Unlock()
	c.refreshUI()
}

// SearchHub runs a bounded Skill Hub search for query against the captured scope.
func (c *Controller) SearchHub(query string) {
	if c == nil {
		return
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return
	}
	client := c.client()
	if client == nil {
		return
	}

	c.mu.Lock()
	if !c.hub.open || c.hub.searching || c.hub.installing || !c.hub.target.MatchesClient(client) {
		c.mu.Unlock()
		return
	}
	source, target, root, epoch := c.hub.source, c.hub.target, c.root, c.hub.epoch
	c.mu.Unlock()

	if !c.hubTargetCurrent(source, target, root) {
		return
	}

	ctx, cancel := context.WithTimeout(c.lifecycleContext(), skillHubSearchTimeout)

	c.mu.Lock()
	if !c.hub.open || c.hub.searching || c.hub.installing || c.hub.epoch != epoch || c.hub.source != source || c.hub.target != target || c.root != root {
		c.mu.Unlock()
		cancel()
		return
	}
	c.hub.searching, c.hub.err, c.hub.confirm = true, "", nil
	c.hub.epoch++
	nextEpoch := c.hub.epoch
	c.hub.cancel = cancel
	c.mu.Unlock()
	c.refreshUI()

	go func() {
		limit := float64(15)
		req := api.SkillHubSearchRequest{Query: query, Root: target.Root, Limit: &limit}
		if target.Cwd != "" {
			req.Cwd = &target.Cwd
		}
		if target.SessionID != "" {
			req.SessionId = &target.SessionID
		}
		var out api.SearchHubResult
		err := client.Call(ctx, "skillInventory/searchHub", map[string]any{"request": req}, &out)
		cancel()

		current := c.hubTargetCurrent(source, target, root)

		c.mu.Lock()
		if c.hub.epoch != nextEpoch {
			c.mu.Unlock()
			return
		}
		if !current {
			c.invalidateHubLocked()
		} else {
			c.hub.searching, c.hub.cancel = false, nil
			if err != nil {
				c.hub.err = errcopy.Sentence(err)
			} else {
				hits := make([]settingsstore.SkillHubHit, 0, len(out))
				for _, item := range out {
					status := ""
					if item.InstallationStatus != nil {
						status = *item.InstallationStatus
					}
					hits = append(hits, settingsstore.SkillHubHit{
						SkillName:   item.SkillName,
						Repo:        item.Repo,
						Path:        item.Path,
						Description: item.Description,
						Stars:       item.Stars,
						Status:      status,
					})
				}
				c.hubHits, c.hubTarget = hits, target
			}
		}
		c.mu.Unlock()
		c.refreshUI()
	}()
}

// RequestHubInstall opens the confirmation step for a listed Skill Hub result
// without starting installation yet.
func (c *Controller) RequestHubInstall(repo, path, name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.hub.open || c.hub.searching || c.hub.installing || c.hubTarget != c.hub.target {
		c.mu.Unlock()
		return
	}
	source, target, root, epoch := c.hub.source, c.hub.target, c.root, c.hub.epoch
	c.mu.Unlock()

	if !c.hubTargetCurrent(source, target, root) {
		return
	}

	c.mu.Lock()
	if c.hub.open && !c.hub.searching && !c.hub.installing && c.hub.epoch == epoch && c.hubTarget == c.hub.target {
		for _, hit := range c.hubHits {
			if hit.Repo == repo && hit.Path == path && hit.SkillName == name && repo != "" && path != "" && name != "" && hit.Status != "installed" && hit.Status != "conflict" {
				copy := hit
				c.hub.confirm, c.hub.err = &copy, ""
				break
			}
		}
	}
	c.mu.Unlock()
	c.refreshUI()
}

// CancelHubInstall dismisses the pending Skill Hub installation confirmation.
func (c *Controller) CancelHubInstall() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.hub.installing {
		c.hub.confirm, c.hub.err = nil, ""
	}
	c.mu.Unlock()
	c.refreshUI()
}

// ConfirmHubInstall installs the reviewed Skill Hub hit and refreshes the skill
// catalog once admitted.
func (c *Controller) ConfirmHubInstall() {
	if c == nil {
		return
	}
	client := c.client()
	if client == nil {
		return
	}

	c.mu.Lock()
	if !c.hub.open || c.hub.confirm == nil || c.hub.searching || c.hub.installing || !c.hub.target.MatchesClient(client) || c.hubTarget != c.hub.target {
		c.mu.Unlock()
		return
	}
	hit, target, source, root, epoch := *c.hub.confirm, c.hub.target, c.hub.source, c.root, c.hub.epoch
	c.mu.Unlock()

	if !c.hubTargetCurrent(source, target, root) {
		return
	}

	ctx, cancel := context.WithTimeout(c.lifecycleContext(), skillHubInstallTimeout)

	c.mu.Lock()
	if !c.hub.open || c.hub.confirm == nil || c.hub.searching || c.hub.installing || c.hub.epoch != epoch || c.hub.source != source || c.hub.target != target || c.hubTarget != target || c.root != root {
		c.mu.Unlock()
		cancel()
		return
	}
	hit = *c.hub.confirm
	c.hub.installing, c.hub.err = true, ""
	c.hub.epoch++
	nextEpoch := c.hub.epoch
	c.hub.cancel = cancel
	c.mu.Unlock()
	c.refreshUI()

	go func() {
		req := api.SkillHubInstallRequest{Repo: hit.Repo, Path: hit.Path, SkillName: hit.SkillName, Root: target.Root}
		if target.Cwd != "" {
			req.Cwd = &target.Cwd
		}
		if target.SessionID != "" {
			req.SessionId = &target.SessionID
		}
		var out api.SkillHubInstallResult
		err := client.Call(ctx, "skillInventory/installHub", map[string]any{"request": req}, &out)
		cancel()

		message := ""
		if err == nil {
			message, err = session.SkillHubInstallMessage(out.Status, out.SkillName, out.Directory)
		}
		current := c.hubTargetCurrent(source, target, root)
		refreshed := false

		c.mu.Lock()
		if c.hub.epoch != nextEpoch {
			c.mu.Unlock()
			return
		}
		if !current {
			c.invalidateHubLocked()
		} else {
			c.hub.installing, c.hub.cancel = false, nil
			if err != nil {
				c.hub.err = errcopy.Sentence(err)
			} else {
				c.hub.confirm = nil
				c.lastAction = message
				for i := range c.hubHits {
					row := &c.hubHits[i]
					if row.Repo == hit.Repo && row.Path == hit.Path && row.SkillName == hit.SkillName {
						row.Status = "installed"
					}
				}
				refreshed = true
			}
		}
		c.mu.Unlock()

		if refreshed {
			source.RefreshSkills(c.lifecycleContext())
		}
		c.refreshUI()
	}()
}
