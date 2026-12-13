package session

import (
	"strconv"
	"strings"
	"time"

	"whaleisle/internal/errcopy"
	"whaleisle/internal/projectflow"
)

// ProjectScrollOffset retains scroll coordinates without coupling controllers
// to native mygo/ui scroll handles.
type ProjectScrollOffset struct {
	X, Y       float32
	MaxX, MaxY float32
}

// ProjectWorkspaceScope carries active workspace return routing for the Project
// sidebar surface.
type ProjectWorkspaceScope struct {
	SessionID, WorkspaceTitle string
	OnReturn                  func()
}

// Layout constants match the Wisle project operation contract while remaining
// independent measurements for MyGo's native shell.
const (
	ProjectWorkbenchMainMinWidth       = 400
	ProjectWorkbenchDrawerMinWidth     = 280
	ProjectWorkbenchDrawerDefaultWidth = 340
	ProjectWorkbenchDrawerMaxWidth     = 520
	ProjectWorkbenchDockMinWidth       = ProjectWorkbenchMainMinWidth + ProjectWorkbenchDrawerMinWidth // 680
	ProjectMemorySearchDebounce        = 160 * time.Millisecond
)

// ProjectDrawerTab is the project context drawer's visible tab.
type ProjectDrawerTab int

const (
	ProjectDrawerThreads ProjectDrawerTab = iota
	ProjectDrawerLibrary
	ProjectDrawerMemory
)

// ProjectDrawerPref is the user's drawer preference; Auto follows content and width.
type ProjectDrawerPref int

const (
	ProjectDrawerAuto ProjectDrawerPref = iota
	ProjectDrawerOpen
	ProjectDrawerClosed
)

// ProjectLayoutMode describes how the drawer shares the single-project workbench.
type ProjectLayoutMode int

const (
	ProjectMainOnly ProjectLayoutMode = iota
	ProjectDocked
	ProjectOverlay
)

// ProjectWorkbenchLayout is the resolved two-column (or narrow-overlay) geometry.
type ProjectWorkbenchLayout struct {
	Mode    ProjectLayoutMode
	Open    bool
	Overlay bool
	Width   float32
}

// ResolveProjectWorkbenchLayout mirrors Wisle computeTasksLayout. Width zero
// means the container is unknown, in which case docking is assumed.
func ResolveProjectWorkbenchLayout(containerWidth float32, pref ProjectDrawerPref, hasContent bool, preferredWidth float32) ProjectWorkbenchLayout {
	canDock := containerWidth == 0 || containerWidth >= ProjectWorkbenchDockMinWidth
	open := false
	switch pref {
	case ProjectDrawerOpen:
		open = true
	case ProjectDrawerClosed:
		open = false
	default:
		open = hasContent && canDock
	}
	if !open {
		return ProjectWorkbenchLayout{Mode: ProjectMainOnly}
	}
	if !canDock {
		width := min(float32(ProjectWorkbenchDrawerDefaultWidth), max(float32(240), containerWidth-24))
		return ProjectWorkbenchLayout{Mode: ProjectOverlay, Open: true, Overlay: true, Width: width}
	}
	if preferredWidth <= 0 {
		preferredWidth = ProjectWorkbenchDrawerDefaultWidth
	}
	ceiling := float32(ProjectWorkbenchDrawerMaxWidth)
	if containerWidth > 0 {
		ceiling = min(ProjectWorkbenchDrawerMaxWidth, max(ProjectWorkbenchDrawerMinWidth, containerWidth-ProjectWorkbenchMainMinWidth))
	}
	width := min(max(preferredWidth, ProjectWorkbenchDrawerMinWidth), ceiling)
	return ProjectWorkbenchLayout{Mode: ProjectDocked, Open: true, Width: width}
}

// ProjectPreviewKind names the library items MyGo can preview natively.
type ProjectPreviewKind int

const (
	ProjectPreviewNone ProjectPreviewKind = iota
	ProjectPreviewDocument
	ProjectPreviewMaterial
	ProjectPreviewArtifact
)

// ProjectPreviewTarget identifies the item previewed in the shared right column.
type ProjectPreviewTarget struct {
	Kind ProjectPreviewKind
	Path string
}

// ProjectMemoryFile is the shared-memory listing metadata used by search and
// version invalidation.
type ProjectMemoryFile struct {
	Name, Description, Modified string
	Size                        int64
	Pinned                      bool
	SourceTaskID                string
	EstimatedTokens             int
}

// ProjectMemoryContentVersion is Wisle's memoryRevision: each file contributes
// name + NUL + modified + NUL + size, and files are separated by SOH.
func ProjectMemoryContentVersion(files []ProjectMemoryFile) string {
	parts := make([]string, 0, len(files))
	for _, file := range files {
		parts = append(parts, file.Name+"\x00"+file.Modified+"\x00"+strconv.FormatInt(file.Size, 10))
	}
	return strings.Join(parts, "\x01")
}

// ProjectMemorySearch is the visible search state. Results nil means no active
// search and the full memory list should be shown.
type ProjectMemorySearch struct {
	Query     string
	Version   string
	Seq       uint64
	Searching bool
	Results   []ProjectMemoryFile
	Error     string
}

type projectMemorySearchClock struct {
	signature                      string
	pendingQuery, pendingVers      string
	fireAt                         time.Time
	inFlight                       uint64
	inFlightQuery, inFlightVersion string
}

// ProjectWorkbenchState owns project workbench presentation state. Host data
// stays in projectflow snapshots; this state owns tab, drawer, preview, memory
// search and live-update invalidation.
type ProjectWorkbenchState struct {
	ProjectID string
	Pref      ProjectDrawerPref
	Tab       ProjectDrawerTab
	Preview   ProjectPreviewTarget
	Memory    ProjectMemorySearch
	Files     []ProjectMemoryFile

	DrawerWidth     float32
	LiveGeneration  uint64
	ProjectDeleted  bool
	memoryClock     projectMemorySearchClock
	OnLibraryReload func()
	OnMemoryReload  func()
	OnProjectReload func()
	OnClose         func()
}

// ProjectLiveEvent is the project event shape carried over the existing Mux
// event path when the Host publishes it.
type ProjectLiveEvent struct {
	Type      string
	ProjectID string
}

// EnsureProject resets project-scoped workbench fields when switching projects.
func (w *ProjectWorkbenchState) EnsureProject(projectID string) {
	if w.ProjectID == projectID {
		return
	}
	pref, width := w.Pref, w.DrawerWidth
	onLibrary, onMemory, onProject, onClose := w.OnLibraryReload, w.OnMemoryReload, w.OnProjectReload, w.OnClose
	*w = ProjectWorkbenchState{
		ProjectID:       projectID,
		Pref:            pref,
		Tab:             ProjectDrawerThreads,
		DrawerWidth:     width,
		OnLibraryReload: onLibrary,
		OnMemoryReload:  onMemory,
		OnProjectReload: onProject,
		OnClose:         onClose,
	}
}

// HasProjectWorkbenchContent reports whether the project has threads or
// library-like content for Auto layout.
func HasProjectWorkbenchContent(taskCount int, libraryCount int) bool {
	return taskCount > 0 || libraryCount > 0
}

// OpenPreview selects the Library tab and records the preview target.
func (w *ProjectWorkbenchState) OpenPreview(kind ProjectPreviewKind, path string) {
	w.Tab = ProjectDrawerLibrary
	w.Preview = ProjectPreviewTarget{Kind: kind, Path: path}
	if w.Pref == ProjectDrawerClosed {
		w.Pref = ProjectDrawerOpen
	}
}

// SelectThread records the Wisle overlay behavior: choosing a thread while the
// drawer is an overlay closes the drawer instead of squeezing the main stage.
func (w *ProjectWorkbenchState) SelectThread(layout ProjectWorkbenchLayout) {
	if layout.Mode == ProjectOverlay {
		w.Pref = ProjectDrawerClosed
	}
}

// ProjectMemorySearchRequest asks the owner to fire one backend search.
type ProjectMemorySearchRequest struct {
	Seq     uint64
	Query   string
	Version string
}

// SyncMemorySearch advances the debounced sequencer to now.
func (w *ProjectWorkbenchState) SyncMemorySearch(now time.Time) (ProjectMemorySearchRequest, bool) {
	version := ProjectMemoryContentVersion(w.Files)
	query := strings.TrimSpace(w.Memory.Query)
	wanted := w.Tab == ProjectDrawerMemory && w.ProjectID != "" && query != ""
	signature := w.ProjectID + "\x00" + strconv.Itoa(int(w.Tab)) + "\x00" + query + "\x00" + version
	if w.memoryClock.signature != signature {
		w.memoryClock.signature = signature
		w.Memory.Seq++
		w.Memory.Results = nil
		w.Memory.Error = ""
		w.memoryClock.fireAt = time.Time{}
		w.memoryClock.pendingQuery, w.memoryClock.pendingVers = "", ""
		if wanted {
			w.Memory.Searching = true
			w.memoryClock.pendingQuery, w.memoryClock.pendingVers = query, version
			w.memoryClock.fireAt = now.Add(ProjectMemorySearchDebounce)
		} else {
			w.Memory.Searching = false
		}
	}
	if !wanted || w.memoryClock.fireAt.IsZero() || now.Before(w.memoryClock.fireAt) {
		return ProjectMemorySearchRequest{}, false
	}
	if w.memoryClock.inFlight != 0 && w.memoryClock.inFlightQuery == query && w.memoryClock.inFlightVersion == version {
		return ProjectMemorySearchRequest{}, false
	}
	seq := w.Memory.Seq
	w.Memory.Version = version
	w.memoryClock.inFlight = seq
	w.memoryClock.inFlightQuery, w.memoryClock.inFlightVersion = query, version
	w.memoryClock.fireAt = time.Time{}
	return ProjectMemorySearchRequest{Seq: seq, Query: query, Version: version}, true
}

// MemorySearchWakeDelay reports the remaining debounce wait until
// SyncMemorySearch is ready to fire at now.
func (w *ProjectWorkbenchState) MemorySearchWakeDelay(now time.Time) (time.Duration, bool) {
	if w == nil || !w.Memory.Searching || w.memoryClock.fireAt.IsZero() {
		return 0, false
	}
	if !now.Before(w.memoryClock.fireAt) {
		return time.Millisecond, true
	}
	return w.memoryClock.fireAt.Sub(now), true
}

// AcceptMemorySearch accepts only the still-current in-flight reply.
func (w *ProjectWorkbenchState) AcceptMemorySearch(seq uint64, results []ProjectMemoryFile, err error) bool {
	if seq == 0 || seq != w.Memory.Seq || seq != w.memoryClock.inFlight {
		return false
	}
	w.memoryClock.inFlight = 0
	w.Memory.Searching = false
	if err != nil {
		w.Memory.Error = errcopy.Sentence(err)
		w.Memory.Results = LocalProjectMemoryFilter(w.Files, w.memoryClock.inFlightQuery)
		return true
	}
	w.Memory.Error = ""
	w.Memory.Results = append([]ProjectMemoryFile(nil), results...)
	return true
}

// LocalProjectMemoryFilter is the documented degraded search over name and
// description. It is used only after a backend failure.
func LocalProjectMemoryFilter(files []ProjectMemoryFile, query string) []ProjectMemoryFile {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	out := make([]ProjectMemoryFile, 0, len(files))
	for _, file := range files {
		if strings.Contains(strings.ToLower(file.Name+" "+file.Description), needle) {
			out = append(out, file)
		}
	}
	return out
}

// ApplyLiveEvent applies one project-scoped live update.
func (w *ProjectWorkbenchState) ApplyLiveEvent(event ProjectLiveEvent) {
	if w == nil || w.ProjectID == "" || event.ProjectID != w.ProjectID {
		return
	}
	switch event.Type {
	case "memory.updated":
		w.Memory.Version = ""
		w.LiveGeneration++
		if w.OnMemoryReload != nil {
			w.OnMemoryReload()
		}
	case "library.updated":
		w.LiveGeneration++
		if w.OnLibraryReload != nil {
			w.OnLibraryReload()
		}
	case "project.updated", "coordinator.notified":
		w.LiveGeneration++
		if w.OnProjectReload != nil {
			w.OnProjectReload()
		}
	case "project.deleted":
		w.ProjectDeleted = true
		w.Pref = ProjectDrawerClosed
		if w.OnClose != nil {
			w.OnClose()
		}
	}
}

type ProjectRequestMode struct {
	Mode      string `json:"mode"`
	Completed bool   `json:"completed"`
	Tab       string `json:"tab,omitempty"`
}

// ProjectObserverReading retains navigation and editor positions without
// callbacks, controllers or live resources.
type ProjectObserverReading struct {
	Section, HistoryKind string
	RequestModes         map[string]ProjectRequestMode
	ReadingOrder         []string
	ScrollX, ScrollY     float32
}

type ProjectObserverRequestSearch struct {
	Query        string
	Busy, Failed bool
	Result       projectflow.RequestSearchResult
	Cancel       func()
}

// ProjectObserverState retains one reading state while moving between the
// header and Sidebar.
type ProjectObserverState struct {
	ProjectID            string                             `json:"projectId"`
	CoordinatorSessionID string                             `json:"coordinatorSessionId"`
	Host                 string                             `json:"-"`
	Section              string                             `json:"section"`
	PendingSection       string                             `json:"-"`
	Initialized          bool                               `json:"-"`
	RequestModes         map[string]ProjectRequestMode      `json:"requestModes,omitempty"`
	FloatingOpen, Pinned bool                               `json:"-"`
	HistoryKind          string                             `json:"historyKind,omitempty"`
	Scroll               ProjectScrollOffset                `json:"-"`
	Attention            projectflow.RequestPage            `json:"-"`
	Pages                map[string]projectflow.RequestPage `json:"-"`
	Cursors              map[string][]string                `json:"-"`
	CatalogLoaded        map[string]bool                    `json:"-"`
	CatalogErrors        map[string]string                  `json:"-"`
	Workbench            ProjectWorkbenchState              `json:"-"`
	WorkbenchLayout      ProjectWorkbenchLayout             `json:"-"`
	LibraryRequested     string                             `json:"-"`
	MemoryRequested      string                             `json:"-"`
	PreviewSynced        string                             `json:"-"`
	RequestQuery         string                             `json:"-"`
	ReadingOrder         []string                           `json:"readingOrder,omitempty"`
	OnLoadCatalog        func(string, int)                  `json:"-"`
	OnSearchRequests     func(string)                       `json:"-"`
	RequestSearch        *ProjectObserverRequestSearch      `json:"-"`
	OnPin, OnReturn      func()                             `json:"-"`
	Requests             map[string]projectflow.RequestCard `json:"-"`
	Requested            map[string]string                  `json:"-"`
	ReadingID            string                             `json:"-"`
}

func (o *ProjectObserverState) Reading() ProjectObserverReading {
	modes := make(map[string]ProjectRequestMode, len(o.RequestModes))
	for key, mode := range o.RequestModes {
		modes[key] = mode
	}
	return ProjectObserverReading{Section: o.Section, HistoryKind: o.HistoryKind, RequestModes: modes, ReadingOrder: append([]string(nil), o.ReadingOrder...), ScrollX: o.Scroll.X, ScrollY: o.Scroll.Y}
}

func (o *ProjectObserverState) RestoreReading(r ProjectObserverReading) {
	o.Section, o.HistoryKind = r.Section, r.HistoryKind
	o.RequestModes = make(map[string]ProjectRequestMode, len(r.RequestModes))
	for key, mode := range r.RequestModes {
		o.RequestModes[key] = mode
	}
	o.ReadingOrder = append([]string(nil), r.ReadingOrder...)
	o.Scroll.X, o.Scroll.Y = r.ScrollX, r.ScrollY
}

func (o *ProjectObserverState) Project(m ProjectModel) (projectflow.Project, bool) {
	if o == nil || o.Host == "" || o.Host != m.ObserverHost || !m.Listing.Available {
		return projectflow.Project{}, false
	}
	for _, p := range m.Listing.Projects {
		if p.ID == o.ProjectID && p.CoordinatorSessionID == o.CoordinatorSessionID && p.CoordinatorSessionID == m.SelectedSession {
			return p, true
		}
	}
	return projectflow.Project{}, false
}

func (o *ProjectObserverState) RefreshCatalog() {
	o.RequestSearch = nil
	o.CatalogLoaded = map[string]bool{}
	o.CatalogErrors = map[string]string{}
	o.Attention = projectflow.RequestPage{}
}

// DetachReads keeps the reading position and edited content while releasing
// callbacks and making retained Host projections refresh on the next attach.
func (o *ProjectObserverState) DetachReads() {
	o.OnLoadCatalog, o.OnSearchRequests, o.OnPin, o.OnReturn = nil, nil, nil, nil
	o.Workbench.OnLibraryReload = nil
	o.Workbench.OnMemoryReload = nil
	o.Workbench.OnProjectReload = nil
	o.Workbench.OnClose = nil
	o.RequestSearch = nil
	o.Initialized = false
	o.Requested = nil
	o.ReadingID = ""
	o.RequestQuery = ""
	o.CatalogLoaded = nil
	o.CatalogErrors = nil
}

type ProjectRequestRevertState struct {
	Known, Allowed bool
	Error          string
	Confirm, Ask   func()
}

type ProjectRequestCardActions struct {
	OpenAuthorizedFile      func(projectflow.Artifact, func(projectflow.FileTarget))
	Known                   bool
	OpenFile                func(projectflow.Artifact, func(string))
	WorkDiff, WorkDetail    func(string)
	OpenCurrent             func(projectflow.RequestWork) error
	OpenAssignment          func(projectflow.RequestWork)
	WorkAction              func(string, projectflow.RequestWork)
	Workstreams             []projectflow.Workstream
	HandoverRetry, Activity func()
}

type ProjectOrdinaryTeamViewState struct {
	FloatingOpen, Pinned, HoverDismissed bool
	HoverAt, LeaveAt                     time.Time
	NavigationError                      string
	Scroll                               ProjectScrollOffset
	Expanded                             map[string]bool
}

type ProjectOrdinaryTeamModel struct {
	SessionID, ThemeID, Error string
	SystemDark, Loading       bool
	NextRefresh               time.Time
	MaxHeight                 float32
	Team                      *projectflow.TeamProjection
	OnRefresh                 func()
	OnOpenMember              func(string)
	State                     *ProjectOrdinaryTeamViewState
	Columns                   int
}

// ProjectTeamViewState belongs to one Host/coordinator. Both the anchored
// action and the Team Sidebar use this state, independently of Project overview.
type ProjectTeamViewState struct {
	FloatingOpen, FloatingVisited bool
	History                       bool
	Query                         string
	MemberPage, TaskPage          int
	ExpandedTaskIDs               map[string]bool
	Scroll                        ProjectScrollOffset
	NavigationError, FailedMember string
}

func (s *ProjectTeamViewState) SetFloating(open bool) {
	s.FloatingOpen = open
	if open {
		s.FloatingVisited = true
	}
}

func (s *ProjectTeamViewState) SetHistory(history bool) {
	s.History, s.Query, s.MemberPage, s.TaskPage = history, "", 0, 0
}

func (s *ProjectTeamViewState) SetQuery(query string) {
	s.Query, s.MemberPage, s.TaskPage = query, 0, 0
}

type ProjectTeamModel struct {
	Project                            projectflow.Project
	SessionID, ThemeID, Error          string
	SystemDark                         bool
	State                              *ProjectTeamViewState
	Overview                           *projectflow.Overview
	Loading, ActivityStale, CountKnown bool
	RunningCount                       int
	NextRefresh                        time.Time
	MaxHeight                          float32
	Columns                            int
	OnRefresh                          func()
	OnOpenMember                       func(string) error
}

// ProjectVisualPagePreview contains only native presentation state. HTML and
// Host credentials never enter the projects view or its retained observer state.
// Bitmap carries an opaque decoded UI bitmap handle (*ui.Bitmap in the UI layer).
type ProjectVisualPagePreview struct {
	Available, Loading, Opened    bool
	Error                         string
	InteractiveError              string
	Surface                       VisualReplySurface
	Bitmap                        any
	ContentHeight, CapturedHeight int
	Retry                         func()
	Open, Close                   func()
}

// ProjectModel is the shared presentation contract between internal/app/project
// and internal/ui/projects.
type ProjectModel struct {
	WorkspaceScope                                *ProjectWorkspaceScope
	ProjectTeam                                   func(string) ProjectTeamModel
	PlanBoard                                     PlanBoard
	PlanSessionID                                 string
	OnStopProject                                 func(string)
	OnOpenModelSettings                           func()
	OnCreateFromDraft                             func()
	HeroWorkspace, HeroDirectoryReason, HeroError string
	HeroExisting                                  bool
	ProjectDirectoryReasons                       map[string]string
	OnOpenAuthorizedFile                          func(projectflow.FileTarget)
	OnArtifactTarget                              func(projectflow.Artifact, func(projectflow.FileTarget))
	OnReportFileTarget                            func(string, func(projectflow.FileTarget))
	OnDeliveryFile                                func(projectflow.Artifact, func(projectflow.FileTarget))
	OnDeliveryTerminal                            func(projectflow.DeliveryTerminalRef)
	TeamHistory                                   bool
	OnTeamHistory                                 func(bool)
	RequestCardActions                            func(string, int) ProjectRequestCardActions
	RequestRevert                                 func(string, int) ProjectRequestRevertState
	VisualPage                                    func(string, projectflow.DeliveryPageReference, int) ProjectVisualPagePreview
	// ModalBody and Presentation hold view-local render state populated by
	// internal/ui/projects.
	ModalBody                                                            bool `json:"-"`
	Presentation                                                         any  `json:"-"`
	ThemeID                                                              string
	SystemDark                                                           bool
	OnProjectDirectoryFor                                                func(string)
	ObserverModel                                                        func(*ProjectObserverState) ProjectModel
	WorkbenchContainerWidth                                              float32                                                                            `json:"-"`
	SearchMemory                                                         func(ProjectMemorySearchRequest, []ProjectMemoryFile) ([]ProjectMemoryFile, error) `json:"-"`
	CloseObserver                                                        func(*ProjectObserverState)
	ObserverHost                                                         string
	OnObserverSection                                                    func(string, string)
	OnObserver                                                           func(string)
	MaterialCollection                                                   *projectflow.MaterialCollection
	OnMaterialCollection                                                 func(string)
	OnMaterialCollectionAction                                           func(string)
	TeamQuery                                                            string
	OnTeamQuery                                                          func(string)
	SearchQuery                                                          string
	History                                                              bool
	OnSearchQuery                                                        func(string)
	OnHistory                                                            func(bool)
	Historical                                                           *projectflow.HistoricalSnapshot
	OnHistoricalSource                                                   func(string)
	OnHistoricalAction                                                   func(string)
	Activity                                                             *projectflow.ActivitySnapshot
	OnRequestActivity                                                    func()
	OnActivityAction                                                     func(string, string)
	OnActivityReport                                                     func(string, projectflow.DeliveryReportRef)
	Deliveries                                                           *projectflow.DeliverySnapshot
	OnDeliveries                                                         func(string)
	OnDeliveryAction                                                     func(string, string)
	OnDeliveryReport                                                     func(string, projectflow.DeliveryReportRef)
	Documents                                                            *projectflow.DocumentSnapshot
	OnDocuments                                                          func(string)
	OnDocumentAction                                                     func(string, string)
	RefreshNote                                                          string
	ProcessWatching                                                      bool
	OnStopProcess                                                        func()
	Reports                                                              *projectflow.ReportBrowser
	OnReports                                                            func(string)
	OnReportAction                                                       func(string, string)
	OnReportFile                                                         func(string, func(string))
	OnCloseReports, OnReportWork                                         func()
	Material                                                             *projectflow.MaterialDraft
	MaterialMutable                                                      bool
	OnMaterial                                                           func(string, string)
	OnSaveMaterial, OnReloadMaterial, OnDiscardMaterial, OnCloseMaterial func()
	ArchiveCandidate                                                     *projectflow.Project
	LifecycleNote                                                        string
	OnArchiveProject, OnRestoreProject                                   func(string)
	OnConfirmArchive, OnCancelArchive                                    func()

	AssetNote          string
	AssetDiff          *projectflow.WorkDiff
	OnArtifact         func(projectflow.Artifact, func(string))
	OnResolvedFile     func(string)
	OnWorkDiff         func(string)
	OnRequestDiff      func(string)
	OnRevertRequest    func(string, int)
	OnRevertAskDraft   func()
	RequestRevertError string
	OnProjectDirectory func()
	OnCloseDiff        func()

	RequestProjectID, RequestKind   string
	RequestPage                     projectflow.RequestPage
	RequestCard                     *projectflow.RequestCard
	RequestPageNumber               int
	RequestLoaded, RequestMutable   bool
	RequestQueue                    *projectflow.RequestQueue
	OnRequestQueue                  func(string, string)
	OnRequestWorkDetail             func(string, string)
	OnRequests                      func(string)
	OnRequestList, OnRequestGet     func(string)
	OnRequestPage                   func(int)
	OnRequestArchive                func(string, bool)
	OnAskAnswer                     func(string, string, string, string)
	OnCloseRequests, OnBackRequests func()

	Detail                                        *projectflow.WorkDetail
	Process                                       *projectflow.ProcessSnapshot
	OnInspect                                     func(string, string)
	OnCloseDetail, OnRetryDraft                   func()
	OnSummaryRetryDraft, OnHandoverRetryDraft     func()
	OnProcess                                     func(bool)
	TeamID, TeamNote                              string
	Team                                          *projectflow.Overview
	OnTeam                                        func(string)
	OnCloseTeam                                   func()
	OnControl                                     func(string, string)
	OnNextWork                                    func(string)
	OnPreviousWork                                func()
	Expanded, Busy, Loaded                        bool
	Listing                                       projectflow.Listing
	Error, Workspace, SelectedSession, RenameID   string
	RenameDraft                                   *string
	OnToggle, OnRefresh, OnCreate, OnCancelRename func()
	OnOpen                                        func(string)
	OnRebindDirectory                             func(string)
	OnBeginRename                                 func(projectflow.Project)
	OnRename                                      func(string, string)
}
