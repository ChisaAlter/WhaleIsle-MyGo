package projects

import (
	"strconv"
	"strings"
	"time"

	"whaleisle/internal/errcopy"
)

// Layout constants match the Wisle project operation contract while remaining
// independent measurements for MyGo's native shell.
const (
	WorkbenchMainMinWidth       = 400
	WorkbenchDrawerMinWidth     = 280
	WorkbenchDrawerDefaultWidth = 340
	WorkbenchDrawerMaxWidth     = 520
	WorkbenchDockMinWidth       = WorkbenchMainMinWidth + WorkbenchDrawerMinWidth // 680
	MemorySearchDebounce        = 160 * time.Millisecond
)

// DrawerTab is the project context drawer's visible tab.
type DrawerTab int

const (
	DrawerThreads DrawerTab = iota
	DrawerLibrary
	DrawerMemory
)

// DrawerPref is the user's drawer preference; Auto follows content and width.
type DrawerPref int

const (
	DrawerAuto DrawerPref = iota
	DrawerOpen
	DrawerClosed
)

// LayoutMode describes how the drawer shares the single-project workbench.
type LayoutMode int

const (
	MainOnly LayoutMode = iota
	Docked
	Overlay
)

// WorkbenchLayout is the resolved two-column (or narrow-overlay) geometry.
type WorkbenchLayout struct {
	Mode    LayoutMode
	Open    bool
	Overlay bool
	Width   float32
}

// ResolveWorkbenchLayout mirrors Wisle computeTasksLayout. Width zero means
// the container is unknown, in which case docking is assumed.
func ResolveWorkbenchLayout(containerWidth float32, pref DrawerPref, hasContent bool, preferredWidth float32) WorkbenchLayout {
	canDock := containerWidth == 0 || containerWidth >= WorkbenchDockMinWidth
	open := false
	switch pref {
	case DrawerOpen:
		open = true
	case DrawerClosed:
		open = false
	default:
		open = hasContent && canDock
	}
	if !open {
		return WorkbenchLayout{Mode: MainOnly}
	}
	if !canDock {
		width := min(float32(WorkbenchDrawerDefaultWidth), max(float32(240), containerWidth-24))
		return WorkbenchLayout{Mode: Overlay, Open: true, Overlay: true, Width: width}
	}
	if preferredWidth <= 0 {
		preferredWidth = WorkbenchDrawerDefaultWidth
	}
	ceiling := float32(WorkbenchDrawerMaxWidth)
	if containerWidth > 0 {
		ceiling = min(WorkbenchDrawerMaxWidth, max(WorkbenchDrawerMinWidth, containerWidth-WorkbenchMainMinWidth))
	}
	width := min(max(preferredWidth, WorkbenchDrawerMinWidth), ceiling)
	return WorkbenchLayout{Mode: Docked, Open: true, Width: width}
}

// PreviewKind names the library items MyGo can preview natively.
type PreviewKind int

const (
	PreviewNone PreviewKind = iota
	PreviewDocument
	PreviewMaterial
	PreviewArtifact
)

// PreviewTarget identifies the item previewed in the shared right column.
type PreviewTarget struct {
	Kind PreviewKind
	Path string
}

// MemoryFile is the shared-memory listing metadata used by search and version
// invalidation. MyGo does not invent Host memory rows when the Host has no API.
type MemoryFile struct {
	Name, Description, Modified string
	Size                        int64
	Pinned                      bool
	SourceTaskID                string
	EstimatedTokens             int
}

// MemoryContentVersion is Wisle's memoryRevision: each file contributes
// name + NUL + modified + NUL + size, and files are separated by SOH.
func MemoryContentVersion(files []MemoryFile) string {
	parts := make([]string, 0, len(files))
	for _, file := range files {
		parts = append(parts, file.Name+"\x00"+file.Modified+"\x00"+strconv.FormatInt(file.Size, 10))
	}
	return strings.Join(parts, "\x01")
}

// MemorySearch is the visible search state. Results nil means no active
// search and the full memory list should be shown.
type MemorySearch struct {
	Query     string
	Version   string
	Seq       uint64
	Searching bool
	Results   []MemoryFile
	Error     string
}

type memorySearchClock struct {
	signature                      string
	pendingQuery, pendingVers      string
	fireAt                         time.Time
	inFlight                       uint64
	inFlightQuery, inFlightVersion string
}

// WorkbenchState owns project workbench presentation state. Host data stays
// in projectflow snapshots; this state owns tab, drawer, preview, memory
// search and live-update invalidation.
type WorkbenchState struct {
	ProjectID string
	Pref      DrawerPref
	Tab       DrawerTab
	Preview   PreviewTarget
	Memory    MemorySearch
	Files     []MemoryFile

	DrawerWidth     float32
	LiveGeneration  uint64
	ProjectDeleted  bool
	memoryClock     memorySearchClock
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

func (w *WorkbenchState) ensure(projectID string) {
	if w.ProjectID == projectID {
		return
	}
	pref, width := w.Pref, w.DrawerWidth
	onLibrary, onMemory, onProject, onClose := w.OnLibraryReload, w.OnMemoryReload, w.OnProjectReload, w.OnClose
	*w = WorkbenchState{
		ProjectID:       projectID,
		Pref:            pref,
		Tab:             DrawerThreads,
		DrawerWidth:     width,
		OnLibraryReload: onLibrary,
		OnMemoryReload:  onMemory,
		OnProjectReload: onProject,
		OnClose:         onClose,
	}
}

// HasWorkbenchContent reports whether the project has threads or library-like
// content for Auto layout. Materials count as reference content even before a
// document inventory is read.
func HasWorkbenchContent(taskCount int, libraryCount int) bool {
	return taskCount > 0 || libraryCount > 0
}

// OpenPreview selects the Library tab and records the preview target.
func (w *WorkbenchState) OpenPreview(kind PreviewKind, path string) {
	w.Tab = DrawerLibrary
	w.Preview = PreviewTarget{Kind: kind, Path: path}
	if w.Pref == DrawerClosed {
		w.Pref = DrawerOpen
	}
}

// SelectThread records the Wisle overlay behavior: choosing a thread while the
// drawer is an overlay closes the drawer instead of squeezing the main stage.
func (w *WorkbenchState) SelectThread(layout WorkbenchLayout) {
	if layout.Mode == Overlay {
		w.Pref = DrawerClosed
	}
}

// MemorySearchRequest asks the owner to fire one backend search. Seq and
// Version are captured at fire time so stale replies can be discarded.
type MemorySearchRequest struct {
	Seq     uint64
	Query   string
	Version string
}

// SyncMemorySearch advances the debounced sequencer to now. It returns a
// request only when the debounce has elapsed and no equivalent search is
// already in flight. The caller owns the actual backend call.
func (w *WorkbenchState) SyncMemorySearch(now time.Time) (MemorySearchRequest, bool) {
	version := MemoryContentVersion(w.Files)
	query := strings.TrimSpace(w.Memory.Query)
	wanted := w.Tab == DrawerMemory && w.ProjectID != "" && query != ""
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
			w.memoryClock.fireAt = now.Add(MemorySearchDebounce)
		} else {
			w.Memory.Searching = false
		}
	}
	if !wanted || w.memoryClock.fireAt.IsZero() || now.Before(w.memoryClock.fireAt) {
		return MemorySearchRequest{}, false
	}
	if w.memoryClock.inFlight != 0 && w.memoryClock.inFlightQuery == query && w.memoryClock.inFlightVersion == version {
		return MemorySearchRequest{}, false
	}
	seq := w.Memory.Seq
	w.Memory.Version = version
	w.memoryClock.inFlight = seq
	w.memoryClock.inFlightQuery, w.memoryClock.inFlightVersion = query, version
	w.memoryClock.fireAt = time.Time{}
	return MemorySearchRequest{Seq: seq, Query: query, Version: version}, true
}

// MemorySearchWakeDelay reports the remaining debounce wait until
// SyncMemorySearch is ready to fire at now.
func (w *WorkbenchState) MemorySearchWakeDelay(now time.Time) (time.Duration, bool) {
	if w == nil || !w.Memory.Searching || w.memoryClock.fireAt.IsZero() {
		return 0, false
	}
	if !now.Before(w.memoryClock.fireAt) {
		return time.Millisecond, true
	}
	return w.memoryClock.fireAt.Sub(now), true
}

// AcceptMemorySearch accepts only the still-current in-flight reply. Backend
// failure is a degraded local filter over the last honest memory listing, not
// a fake cloud-search success.
func (w *WorkbenchState) AcceptMemorySearch(seq uint64, results []MemoryFile, err error) bool {
	if seq == 0 || seq != w.Memory.Seq || seq != w.memoryClock.inFlight {
		return false
	}
	w.memoryClock.inFlight = 0
	w.Memory.Searching = false
	if err != nil {
		w.Memory.Error = errcopy.Sentence(err)
		w.Memory.Results = LocalMemoryFilter(w.Files, w.memoryClock.inFlightQuery)
		return true
	}
	w.Memory.Error = ""
	w.Memory.Results = append([]MemoryFile(nil), results...)
	return true
}

// LocalMemoryFilter is the documented degraded search over name and
// description. It is used only after a backend failure.
func LocalMemoryFilter(files []MemoryFile, query string) []MemoryFile {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	out := make([]MemoryFile, 0, len(files))
	for _, file := range files {
		if strings.Contains(strings.ToLower(file.Name+" "+file.Description), needle) {
			out = append(out, file)
		}
	}
	return out
}

// ApplyLiveEvent applies one project-scoped live update. It ignores every
// other project and never performs I/O by itself; reload callbacks let the
// owner reuse its existing projectflow RPC ownership checks.
func (w *WorkbenchState) ApplyLiveEvent(event ProjectLiveEvent) {
	if w == nil || w.ProjectID == "" || event.ProjectID != w.ProjectID {
		return
	}
	switch event.Type {
	case "memory.updated":
		// The owner refreshes Files through its existing projectflow path; when
		// that revision changes, the same query is eligible to search again.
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
		w.Pref = DrawerClosed
		if w.OnClose != nil {
			w.OnClose()
		}
	}
}
