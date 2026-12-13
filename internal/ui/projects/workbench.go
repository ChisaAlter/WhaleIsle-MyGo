package projects

import "whaleisle/internal/store/session"

// Layout constants match the Wisle project operation contract while remaining
// independent measurements for MyGo's native shell.
const (
	WorkbenchMainMinWidth       = session.ProjectWorkbenchMainMinWidth
	WorkbenchDrawerMinWidth     = session.ProjectWorkbenchDrawerMinWidth
	WorkbenchDrawerDefaultWidth = session.ProjectWorkbenchDrawerDefaultWidth
	WorkbenchDrawerMaxWidth     = session.ProjectWorkbenchDrawerMaxWidth
	WorkbenchDockMinWidth       = session.ProjectWorkbenchDockMinWidth
	MemorySearchDebounce        = session.ProjectMemorySearchDebounce
)

type DrawerTab = session.ProjectDrawerTab

const (
	DrawerThreads = session.ProjectDrawerThreads
	DrawerLibrary = session.ProjectDrawerLibrary
	DrawerMemory  = session.ProjectDrawerMemory
)

type DrawerPref = session.ProjectDrawerPref

const (
	DrawerAuto   = session.ProjectDrawerAuto
	DrawerOpen   = session.ProjectDrawerOpen
	DrawerClosed = session.ProjectDrawerClosed
)

type LayoutMode = session.ProjectLayoutMode

const (
	MainOnly = session.ProjectMainOnly
	Docked   = session.ProjectDocked
	Overlay  = session.ProjectOverlay
)

type WorkbenchLayout = session.ProjectWorkbenchLayout

func ResolveWorkbenchLayout(containerWidth float32, pref DrawerPref, hasContent bool, preferredWidth float32) WorkbenchLayout {
	return session.ResolveProjectWorkbenchLayout(containerWidth, pref, hasContent, preferredWidth)
}

type PreviewKind = session.ProjectPreviewKind

const (
	PreviewNone     = session.ProjectPreviewNone
	PreviewDocument = session.ProjectPreviewDocument
	PreviewMaterial = session.ProjectPreviewMaterial
	PreviewArtifact = session.ProjectPreviewArtifact
)

type PreviewTarget = session.ProjectPreviewTarget
type MemoryFile = session.ProjectMemoryFile
type MemorySearch = session.ProjectMemorySearch
type WorkbenchState = session.ProjectWorkbenchState
type ProjectLiveEvent = session.ProjectLiveEvent
type MemorySearchRequest = session.ProjectMemorySearchRequest

func MemoryContentVersion(files []MemoryFile) string {
	return session.ProjectMemoryContentVersion(files)
}

func HasWorkbenchContent(taskCount int, libraryCount int) bool {
	return session.HasProjectWorkbenchContent(taskCount, libraryCount)
}

func LocalMemoryFilter(files []MemoryFile, query string) []MemoryFile {
	return session.LocalProjectMemoryFilter(files, query)
}
