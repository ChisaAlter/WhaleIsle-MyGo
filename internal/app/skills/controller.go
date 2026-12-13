// Package skills owns the Settings Skills inventory workflows: skill creation,
// skill inspection/editing/reloading, Skill Hub search and installation, and
// visible group invocation updates.
package skills

import (
	"context"
	"strings"
	"sync"

	"whaleisle/internal/dsh"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/session"
	settingsstore "whaleisle/internal/store/settings"
)

// HostDeps supplies host shell capabilities to Controller without coupling
// internal/app/skills to mygo windowing or mainState internals.
type HostDeps struct {
	LifecycleContext func() context.Context
	Sessions         func() *session.Store
	Client           func() *dsh.Client
	RefreshUI        func()
}

// AccessInput captures per-frame inputs from the shell for building
// *settingsstore.SkillsAccess.
type AccessInput struct {
	Sessions      *session.Store
	Snapshot      session.ViewState
	CreateName    *string
	SessionAction string
	OnRefresh     func()
	OnInsert      func(name string)
}

// Snapshot is an immutable view of Controller state for tests and diagnostics.
type Snapshot struct {
	Root           string
	LastAction     string
	Detail         string
	InspectVersion uint64
	InspectLoading bool
	InspectLoaded  bool
	InspectErr     string
	EditName       string
	EditSource     string
	EditPath       string
	EditDesc       string
	EditWhen       string
	EditContent    string
	EditGroups     []string
	EditModel      bool
	EditUser       bool
	EditWritable   bool
	EditorSaving   bool
	HubHits        []settingsstore.SkillHubHit
}

// Controller owns all Settings Skills workflow state and async operations.
//
// Lock ordering rule: mu is a strict leaf lock. Never hold mu while calling
// HostDeps callbacks, session.Store methods, RPCs, or UI refresh functions.
type Controller struct {
	deps HostDeps

	mu sync.Mutex

	root           string
	hubTarget      session.SkillTarget
	hubQuery       string
	hubHits        []settingsstore.SkillHubHit
	create         createState
	hub            hubState
	lastAction     string
	detail         string
	inspectVersion uint64
	inspectLoading bool
	inspectLoaded  bool
	inspectErr     string
	editGroups     []string
	editWhen       string
	editTarget     session.SkillEditTarget
	editorSaving   bool
	query          string
	sourceFilter   string
	editName       string
	editSource     string
	editPath       string
	editDesc       string
	editContent    string
	editModel      bool
	editUser       bool
	editWritable   bool
}

// NewController constructs a skills Controller backed by HostDeps.
func NewController(deps HostDeps) *Controller {
	return &Controller{deps: deps}
}

func (c *Controller) lifecycleContext() context.Context {
	if c != nil && c.deps.LifecycleContext != nil {
		if ctx := c.deps.LifecycleContext(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func (c *Controller) sessions() *session.Store {
	if c != nil && c.deps.Sessions != nil {
		return c.deps.Sessions()
	}
	return nil
}

func (c *Controller) client() *dsh.Client {
	if c != nil && c.deps.Client != nil {
		return c.deps.Client()
	}
	return nil
}

func (c *Controller) refreshUI() {
	if c != nil && c.deps.RefreshUI != nil {
		c.deps.RefreshUI()
	}
}

// StopDSH cancels and clears in-flight Skill create and Skill Hub operations
// when the Host disconnects or restarts.
func (c *Controller) StopDSH() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.invalidateCreateLocked()
	c.invalidateHubLocked()
	c.mu.Unlock()
}

// Snapshot returns a deep copy of the controller's observable fields.
func (c *Controller) Snapshot() Snapshot {
	if c == nil {
		return Snapshot{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return Snapshot{
		Root:           c.root,
		LastAction:     c.lastAction,
		Detail:         c.detail,
		InspectVersion: c.inspectVersion,
		InspectLoading: c.inspectLoading,
		InspectLoaded:  c.inspectLoaded,
		InspectErr:     c.inspectErr,
		EditName:       c.editName,
		EditSource:     c.editSource,
		EditPath:       c.editPath,
		EditDesc:       c.editDesc,
		EditWhen:       c.editWhen,
		EditContent:    c.editContent,
		EditGroups:     append([]string(nil), c.editGroups...),
		EditModel:      c.editModel,
		EditUser:       c.editUser,
		EditWritable:   c.editWritable,
		EditorSaving:   c.editorSaving,
		HubHits:        append([]settingsstore.SkillHubHit(nil), c.hubHits...),
	}
}

// SetLastAction sets the last-action banner text shown in Settings Skills.
func (c *Controller) SetLastAction(text string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.lastAction = text
	c.mu.Unlock()
}

// SetVisibleGroupInvocation updates model invocation for all writable rows in
// a visible skill group, fixing membership and catalog owner synchronously.
func (c *Controller) SetVisibleGroupInvocation(source *session.Store, catalog session.SkillCatalog, rows []settingsstore.SkillRow, enabled bool) {
	if c == nil || source == nil {
		return
	}
	if c.sessions() != source {
		return
	}
	members := make([]session.SkillInvocationMember, 0, len(rows))
	for _, row := range rows {
		if row.Writable {
			members = append(members, session.SkillInvocationMember{Name: row.Name, Source: row.Source, Path: row.Path})
		}
	}
	if err := source.SetVisibleSkillGroupInvocation(context.Background(), catalog, members, enabled); err != nil {
		source.SetLastAction(errcopy.Sentence(err))
	}
}

// Access builds the *settingsstore.SkillsAccess projection for the Settings Skills
// tab, wiring all create, edit, hub, directory, and group actions to Controller.
func (c *Controller) Access(in AccessInput) *settingsstore.SkillsAccess {
	if c == nil {
		return &settingsstore.SkillsAccess{}
	}
	sessions := in.Sessions
	sessSnap := in.Snapshot

	skillRows := make([]settingsstore.SkillRow, 0, len(sessSnap.SkillCatalog.Skills))
	for _, sk := range sessSnap.SkillCatalog.Skills {
		skillRows = append(skillRows, settingsstore.SkillRow{
			Name:           sk.Name,
			Source:         sk.Source,
			Path:           skillPathValue(sk.Path),
			Directory:      skillPathValue(sk.Directory),
			Description:    sk.Description,
			WhenToUse:      skillPathValue(sk.WhenToUse),
			ModelInvocable: sk.ModelInvocable,
			Groups:         sk.Groups,
			Writable:       sk.Writable,
			UserInvocable:  sk.UserInvocable,
			Error:          sessSnap.SkillCatalog.Errors[sk.Name],
		})
	}
	removal := session.SkillRemovalReview{}
	projectCwd := ""
	if sessions != nil {
		removal = sessions.SkillRemovalReview()
		if target, err := sessions.SkillInventoryTarget(session.SkillRootUser); err == nil {
			projectCwd = target.Cwd
		}
	}

	createAccess := c.CreateAccess()
	hubAccess := c.HubAccess()

	c.mu.Lock()
	editorSaving := c.editorSaving
	lastAction := c.lastAction
	detail := c.detail
	inspectVersion := c.inspectVersion
	inspectLoading := c.inspectLoading
	inspectLoaded := c.inspectLoaded
	inspectErr := c.inspectErr
	editName := c.editName
	editSource := c.editSource
	editPath := c.editPath
	editWritable := c.editWritable
	editTarget := c.editTarget
	targetRoot := c.root
	hubHits := append([]settingsstore.SkillHubHit(nil), c.hubHits...)
	c.mu.Unlock()

	editCanSave := sessions != nil && sessions.SkillEditorCurrent(editTarget)

	return &settingsstore.SkillsAccess{
		Create:         createAccess,
		Hub:            hubAccess,
		OnOpenCreate:   c.OpenCreate,
		Skills:         skillRows,
		Query:          &c.query,
		SourceFilter:   &c.sourceFilter,
		RemovalID:      removal.ID,
		RemovalLabel:   removal.Label,
		RemovalMessage: removal.Message,
		RemovalReady:   removal.Ready,
		RemovalBusy:    removal.Busy,
		OnCancelRemoval: func() {
			if sessions != nil {
				sessions.CancelSkillRemoval(removal.ID)
			}
		},
		OnConfirmRemoval: func() {
			if sessions != nil {
				go sessions.ConfirmSkillRemoval(context.Background(), removal.ID)
			}
		},
		OnOpenDirectory: func(name string) {
			if sessions != nil {
				ticket, err := sessions.CaptureSkillDirectory(name)
				if err != nil {
					sessions.SetLastAction(errcopy.Sentence(err))
					return
				}
				go sessions.OpenCapturedSkillDirectory(context.Background(), ticket)
			}
		},
		SessionID:  sessSnap.SelectedID,
		Err:        sessSnap.SkillCatalog.Err,
		Notice:     sessSnap.SkillCatalog.Notice,
		Busy:       sessSnap.SkillCatalog.Busy || editorSaving,
		LastAction: joinNonEmptyLines(lastAction, in.SessionAction, sessSnap.SkillCatalog.Action),
		EditGroups: &c.editGroups,
		OnSetVisibleGroupInvocable: func(rows []settingsstore.SkillRow, enabled bool) {
			c.SetVisibleGroupInvocation(sessions, sessSnap.SkillCatalog, rows, enabled)
		},
		CreateName:         in.CreateName,
		DetailPreview:      detail,
		InspectVersion:     inspectVersion,
		InspectLoading:     inspectLoading,
		InspectLoaded:      inspectLoaded,
		InspectErr:         inspectErr,
		EditName:           editName,
		EditSource:         editSource,
		EditPath:           editPath,
		EditDesc:           &c.editDesc,
		EditContent:        &c.editContent,
		EditWritable:       editWritable,
		EditWhenToUse:      &c.editWhen,
		EditModelInvocable: &c.editModel,
		EditUserInvocable:  &c.editUser,
		EditCanSave:        editCanSave,
		OnCancelEdit:       c.CancelEdit,
		OnReloadEdit:       c.ReloadEdit,
		OnSaveUpdate:       c.SaveEdit,
		OnCreate: func(name string) {
			if sessions != nil {
				c.mu.Lock()
				root := c.root
				c.mu.Unlock()
				sessions.CreateSkillInventory(context.Background(), name, name, "", root)
			}
		},
		OnDelete: func(name string) {
			if sessions != nil {
				sessions.DeleteSkillInventory(context.Background(), name)
			}
		},
		OnInspect:    c.Inspect,
		TargetRoot:   targetRoot,
		ProjectCwd:   projectCwd,
		OnSelectRoot: c.SelectHubRoot,
		HubQuery:     &c.hubQuery,
		HubHits:      hubHits,
		OnRefresh:    in.OnRefresh,
		OnSearchHub:  c.SearchHub,
		OnInstallHub: c.RequestHubInstall,
		OnInsert:     in.OnInsert,
		OnSetModelInvocable: func(name string, modelInvocable bool) {
			if sessions != nil {
				sessions.SetCatalogSkillInvocation(c.lifecycleContext(), name, modelInvocable)
			}
		},
	}
}

func skillPathValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func joinNonEmptyLines(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, "\n")
}
