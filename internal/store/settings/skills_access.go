package settings

// SkillRow is one skills/list entry for the dedicated settings page.
type SkillRow struct {
	Name                    string
	Source, Path, Directory string
	Description             string
	WhenToUse               string
	ModelInvocable          bool
	Groups                  []string
	Writable                bool
	UserInvocable           bool
	Error                   string
}

// SkillHubHit is one skillInventory/searchHub result row.
type SkillHubHit struct {
	SkillName   string
	Repo        string
	Path        string
	Description string
	Stars       float64
	Status      string
}

// SkillCreateDraft holds the editable fields for creating a new skill.
type SkillCreateDraft struct {
	Name, Description, WhenToUse, Content, Root string
	Groups                                      []string
	ModelInvocable, UserInvocable               bool
}

// SkillCreateAccess is the presentation contract for the Create Skill modal.
type SkillCreateAccess struct {
	Open, Busy bool
	Draft      *SkillCreateDraft
	Error      string
	OnSave     func(SkillCreateDraft)
	OnCancel   func()
}

// SkillHubAccess is the presentation contract for the Skill Hub dialog.
type SkillHubAccess struct {
	Open, Searching, Installing bool
	Confirming                  *SkillHubHit
	Error                       string
	OnOpen, OnClose             func()
	OnConfirmInstall            func()
	OnCancelInstall             func()
}

// SkillsAccess is the dedicated Skills settings page (session skills/list snapshot).
type SkillsAccess struct {
	Create       *SkillCreateAccess
	Hub          *SkillHubAccess
	OnOpenCreate func()
	Skills       []SkillRow
	SessionID    string
	Err          string
	LastAction   string
	OnRefresh    func()
	// OnInsert inserts `/name ` into the composer (Electron ui-skill slash invoke).
	OnInsert func(name string)
	// OnSetModelInvocable toggles skillInventory/setInvocation modelInvocable.
	OnSetModelInvocable               func(name string, modelInvocable bool)
	OnDelete                          func(name string)
	Query, SourceFilter               *string
	OnOpenDirectory                   func(name string)
	RemovalID                         uint64
	RemovalLabel, RemovalMessage      string
	RemovalReady, RemovalBusy         bool
	OnConfirmRemoval, OnCancelRemoval func()
	OnCreate                          func(name string)
	OnInspect                         func(name string)
	CreateName                        *string
	DetailPreview                     string
	InspectVersion                    uint64
	InspectLoading                    bool
	InspectLoaded                     bool
	InspectErr                        string
	// Edit* hold skillInventory/get → skillInventory/update draft (writable skills only)
	// and read-only detail metadata when EditWritable is false.
	EditGroups                 *[]string
	Busy                       bool
	Notice                     string
	OnSetGroupInvocable        func(group string, enabled bool)
	OnSetVisibleGroupInvocable func(members []SkillRow, enabled bool)
	EditName                   string
	EditSource                 string
	EditPath                   string
	EditDesc                   *string
	EditContent                *string
	EditWritable               bool
	OnSaveUpdate               func()
	EditWhenToUse              *string
	EditModelInvocable         *bool
	EditUserInvocable          *bool
	EditCanSave                bool
	OnCancelEdit               func()
	OnReloadEdit               func()

	TargetRoot   string
	ProjectCwd   string
	OnSelectRoot func(root string)
	HubQuery     *string
	HubHits      []SkillHubHit
	OnSearchHub  func(query string)
	OnInstallHub func(repo, path, skillName string)
}

// ProjectPreferenceView is the accepted desktop Project preference lifecycle snapshot.
type ProjectPreferenceView struct {
	Enabled          bool
	Busy             bool
	Error            string
	RestartCancelled bool
}

// ProjectPreferenceAccess exposes an accepted lifecycle snapshot, not a local
// form draft. The setter owns leaving a Lead, protected restart and rollback.
type ProjectPreferenceAccess struct {
	State ProjectPreferenceView
	OnSet func(bool)
}
