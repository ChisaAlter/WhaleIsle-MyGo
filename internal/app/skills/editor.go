package skills

import (
	"context"
	"fmt"
	"strings"
	"time"

	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

// CancelEdit clears the active skill editor state when no save/reload is busy.
func (c *Controller) CancelEdit() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.editorSaving {
		c.mu.Unlock()
		return
	}
	c.inspectVersion++
	c.inspectLoading = false
	c.inspectLoaded = false
	c.inspectErr = ""
	c.editTarget = session.SkillEditTarget{}
	c.editWritable = false
	c.editName = ""
	c.editSource = ""
	c.editPath = ""
	c.editDesc = ""
	c.editWhen = ""
	c.editContent = ""
	c.editGroups = nil
	c.editModel = false
	c.editUser = false
	c.detail = ""
	c.mu.Unlock()
}

// Inspect loads the skill named name for viewing or editing.
func (c *Controller) Inspect(name string) {
	if c == nil {
		return
	}
	trimmed := strings.TrimSpace(name)
	source := c.sessions()
	c.mu.Lock()
	if c.editorSaving {
		c.mu.Unlock()
		return
	}
	c.inspectVersion++
	ticket := c.inspectVersion
	c.editTarget = session.SkillEditTarget{}
	c.editName = trimmed
	c.editSource = ""
	c.editPath = ""
	c.editDesc = ""
	c.editWhen = ""
	c.editContent = ""
	c.editGroups = nil
	c.editModel = false
	c.editUser = false
	c.editWritable = false
	c.inspectLoading = true
	c.inspectLoaded = false
	c.inspectErr = ""
	c.detail = i18n.T(i18n.KeyCmdSkillLoading)
	c.lastAction = ""
	c.mu.Unlock()
	if source == nil {
		c.mu.Lock()
		if c.inspectVersion == ticket {
			c.inspectLoading = false
			c.inspectErr = i18n.T(i18n.KeyCmdRuntimeDisconnected)
			c.detail = c.inspectErr
		}
		c.mu.Unlock()
		c.refreshUI()
		return
	}
	target, err := source.CaptureCatalogSkillEdit(trimmed)
	if err != nil {
		c.mu.Lock()
		if c.inspectVersion == ticket {
			c.inspectLoading = false
			c.inspectLoaded = false
			c.inspectErr = errcopy.Sentence(err)
			c.detail = c.inspectErr
		}
		c.mu.Unlock()
		c.refreshUI()
		return
	}
	c.mu.Lock()
	if c.inspectVersion == ticket {
		c.editSource = target.Source()
		c.editPath = target.Path()
	}
	c.mu.Unlock()
	c.refreshUI()
	parentCtx := c.lifecycleContext()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
		defer cancel()
		loaded, err := source.LoadCatalogSkillEdit(ctx, target)
		currentSource := c.sessions()
		c.mu.Lock()
		if c.inspectVersion != ticket || currentSource != source {
			c.mu.Unlock()
			return
		}
		c.inspectLoading = false
		if err != nil {
			c.inspectLoaded = false
			c.inspectErr = errcopy.Sentence(err)
			c.detail = c.inspectErr
		} else {
			fields := loaded.Fields()
			c.editTarget = loaded
			c.editName = trimmed
			c.editSource = loaded.Source()
			c.editPath = loaded.Path()
			c.editDesc = fields.Description
			c.editWhen = fields.WhenToUse
			c.editContent = fields.Content
			c.editGroups = append([]string(nil), fields.Groups...)
			c.editModel = fields.ModelInvocable
			c.editUser = fields.UserInvocable
			c.editWritable = loaded.Writable()
			c.inspectLoaded = true
			c.inspectErr = ""
			c.detail = loaded.Label()
		}
		c.mu.Unlock()
		c.refreshUI()
	}()
}

// ReloadEdit re-reads the skill file on disk while retaining the user's draft.
func (c *Controller) ReloadEdit() {
	if c == nil {
		return
	}
	source := c.sessions()
	c.mu.Lock()
	if c.editorSaving || !c.editWritable || source == nil {
		c.mu.Unlock()
		return
	}
	target := c.editTarget
	c.inspectVersion++
	ticket := c.inspectVersion
	c.editorSaving = true
	c.lastAction = ""
	c.mu.Unlock()

	parentCtx := c.lifecycleContext()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
		defer cancel()
		loaded, err := source.ReloadCatalogSkillEdit(ctx, target)
		currentSource := c.sessions()
		c.mu.Lock()
		if c.inspectVersion != ticket {
			c.mu.Unlock()
			return
		}
		c.editorSaving = false
		if currentSource != source {
			c.mu.Unlock()
			c.refreshUI()
			return
		}
		if err != nil {
			c.lastAction = errcopy.Sentence(err)
		} else {
			c.editTarget = loaded
			fields := loaded.Fields()
			c.detail = loaded.Label() + "\n\n" +
				i18n.Pick("已重新核对当前文件，下面保留你的草稿。再次保存将写入这份草稿。当前文件：", "The current file was rechecked. Your draft is retained below; Save writes that draft. Current file:") +
				fmt.Sprintf("\n%s: %s\n%s: %s\n%s: %s\n%s: %t · %s: %t\n\n%s",
					i18n.Pick("描述", "Description"), fields.Description,
					i18n.Pick("使用时机", "When to use"), fields.WhenToUse,
					i18n.Pick("分组", "Groups"), strings.Join(fields.Groups, ", "),
					i18n.Pick("模型可调用", "Model invocable"), fields.ModelInvocable,
					i18n.Pick("用户可调用", "User invocable"), fields.UserInvocable,
					fields.Content,
				)
		}
		c.mu.Unlock()
		c.refreshUI()
	}()
}

// SaveEdit persists the current skill editor draft to the Host catalog.
func (c *Controller) SaveEdit() {
	if c == nil {
		return
	}
	source := c.sessions()
	c.mu.Lock()
	if c.editorSaving || !c.editWritable || source == nil {
		c.mu.Unlock()
		return
	}
	target := c.editTarget
	ticket := c.inspectVersion
	fields := session.SkillEditorFields{
		Description:    c.editDesc,
		WhenToUse:      c.editWhen,
		Content:        c.editContent,
		Groups:         append([]string(nil), c.editGroups...),
		ModelInvocable: c.editModel,
		UserInvocable:  c.editUser,
	}
	c.editorSaving = true
	c.mu.Unlock()

	parentCtx := c.lifecycleContext()
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
		err := source.SaveCatalogSkillEditor(ctx, target, fields)
		cancel()

		currentSource := c.sessions()
		refreshed := false

		c.mu.Lock()
		c.editorSaving = false
		if c.inspectVersion != ticket || currentSource != source {
			c.mu.Unlock()
			return
		}
		if err != nil {
			c.lastAction = errcopy.Sentence(err)
		} else {
			c.lastAction = fmt.Sprintf(i18n.T(i18n.KeyCmdSkillSaved), c.editName)
			c.inspectLoading = false
			c.inspectLoaded = false
			c.inspectErr = ""
			c.editWritable = false
			c.editName = ""
			c.editSource = ""
			c.editPath = ""
			c.editTarget = session.SkillEditTarget{}
			refreshed = true
		}
		c.mu.Unlock()

		if refreshed {
			source.RefreshSkills(c.lifecycleContext())
		}
		c.refreshUI()
	}()
}
