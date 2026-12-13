package skills

import (
	"context"
	"fmt"
	"time"

	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/session"
	settingsstore "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

type createState struct {
	open, busy bool
	draft      settingsstore.SkillCreateDraft
	err        string
	target     session.SkillTarget
	source     *session.Store
	epoch      uint64
	cancel     context.CancelFunc
}

func (c *Controller) invalidateCreateLocked() {
	if c.create.cancel != nil {
		c.create.cancel()
	}
	c.create = createState{epoch: c.create.epoch + 1}
}

// InvalidateCreate cancels and resets any active skill creation flow.
func (c *Controller) InvalidateCreate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.invalidateCreateLocked()
	c.mu.Unlock()
}

func (c *Controller) createScopeCurrent(source *session.Store, target session.SkillTarget) bool {
	if source == nil || c.sessions() != source {
		return false
	}
	current, err := source.SkillInventoryTarget(session.SkillRootUser)
	return err == nil && target.SameScope(current)
}

// OpenCreate opens the Create Skill dialog bound to the current session scope.
func (c *Controller) OpenCreate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.create.busy {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	source := c.sessions()
	state := createState{
		open:   true,
		source: source,
		draft:  settingsstore.SkillCreateDraft{Root: session.SkillRootUser, ModelInvocable: true, UserInvocable: true},
	}
	if source == nil {
		state.err = i18n.T(i18n.KeyCmdRuntimeDisconnected)
	} else {
		var err error
		state.target, err = source.SkillInventoryTarget(state.draft.Root)
		if err != nil {
			state.err = errcopy.Sentence(err)
		}
	}

	c.mu.Lock()
	if c.create.busy {
		c.mu.Unlock()
		return
	}
	state.epoch = c.create.epoch + 1
	c.create = state
	c.mu.Unlock()
}

// CreateAccess validates the active creation scope and returns the Settings
// projection for the Create Skill modal.
func (c *Controller) CreateAccess() *settingsstore.SkillCreateAccess {
	if c == nil {
		return &settingsstore.SkillCreateAccess{}
	}
	c.mu.Lock()
	open, source, target, epoch := c.create.open, c.create.source, c.create.target, c.create.epoch
	c.mu.Unlock()

	if open && source != nil && !c.createScopeCurrent(source, target) {
		c.mu.Lock()
		if c.create.epoch == epoch {
			c.invalidateCreateLocked()
		}
		c.mu.Unlock()
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	create := &c.create
	return &settingsstore.SkillCreateAccess{
		Open:     create.open,
		Busy:     create.busy,
		Draft:    &create.draft,
		Error:    create.err,
		OnSave:   c.SaveCreate,
		OnCancel: c.CancelCreate,
	}
}

// CancelCreate closes the Create Skill dialog when no save is in flight.
func (c *Controller) CancelCreate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.create.busy {
		c.invalidateCreateLocked()
	}
	c.mu.Unlock()
}

// SaveCreate submits draft to create a new skill under its captured Host scope.
func (c *Controller) SaveCreate(draft settingsstore.SkillCreateDraft) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.create.open || c.create.busy || c.create.source == nil {
		c.mu.Unlock()
		return
	}
	source, target, epoch := c.create.source, c.create.target, c.create.epoch
	c.mu.Unlock()

	if c.sessions() != source {
		return
	}
	if !c.createScopeCurrent(source, target) {
		c.mu.Lock()
		if c.create.epoch == epoch {
			c.invalidateCreateLocked()
		}
		c.mu.Unlock()
		return
	}

	ctx, cancel := context.WithTimeout(c.lifecycleContext(), 30*time.Second)

	c.mu.Lock()
	if !c.create.open || c.create.busy || c.create.epoch != epoch || c.create.source != source {
		c.mu.Unlock()
		cancel()
		return
	}
	c.create.busy, c.create.err = true, ""
	draft.Groups = append([]string(nil), draft.Groups...)
	c.create.draft = draft
	c.create.cancel = cancel
	target = c.create.target
	target.Root = draft.Root
	c.mu.Unlock()

	go func() {
		fields := session.SkillEditorFields{
			Description:    draft.Description,
			WhenToUse:      draft.WhenToUse,
			Content:        draft.Content,
			Groups:         draft.Groups,
			ModelInvocable: draft.ModelInvocable,
			UserInvocable:  draft.UserInvocable,
		}
		err := source.CreateSkillInventoryFields(ctx, target, draft.Name, fields)
		cancel()

		scopeCurrent := c.createScopeCurrent(source, target)
		refreshed := false

		c.mu.Lock()
		if c.create.epoch != epoch {
			c.mu.Unlock()
			return
		}
		if !scopeCurrent {
			c.invalidateCreateLocked()
			c.mu.Unlock()
			c.refreshUI()
			return
		}
		c.create.busy = false
		c.create.cancel = nil
		if err != nil {
			c.create.err = errcopy.Sentence(err)
		} else {
			c.invalidateCreateLocked()
			c.lastAction = fmt.Sprintf(i18n.T(i18n.KeyCmdSkillCreated), draft.Name)
			refreshed = true
		}
		c.mu.Unlock()

		if refreshed {
			source.RefreshSkills(c.lifecycleContext())
		}
		c.refreshUI()
	}()
}
