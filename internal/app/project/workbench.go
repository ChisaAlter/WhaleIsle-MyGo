package projectctl

import (
	"encoding/json"
	"hash/fnv"
	"strconv"
	"strings"
	"unicode/utf8"

	"whaleisle/internal/dsh"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/store/session"
)

var workbenchMaterialPaths = []string{
	"charter.md",
	"preferences.md",
	"notes.md",
	"research-hosts.txt",
}

const maxMemoryExcerptRunes = 96

func (c *Controller) bindWorkbench(win any, m *session.ProjectModel, o *session.ProjectObserverState) {
	if o == nil {
		return
	}
	if o.ProjectID != "" && o.Workbench.ProjectID == "" {
		o.Workbench.ProjectID = o.ProjectID
	}
	m.SearchMemory = func(req session.ProjectMemorySearchRequest, files []session.ProjectMemoryFile) ([]session.ProjectMemoryFile, error) {
		return session.LocalProjectMemoryFilter(files, req.Query), nil
	}
	c.syncWorkbenchMemoryFiles(o)

	projectID := o.ProjectID
	o.Workbench.OnLibraryReload = func() {
		c.reloadWorkbenchLibrary(win, projectID)
	}
	o.Workbench.OnMemoryReload = func() {
		c.reloadWorkbenchMemory(win, o, projectID)
	}
	o.Workbench.OnProjectReload = func() {
		o.RefreshCatalog()
		c.runAction(win, "list", "", "")
	}
	o.Workbench.OnClose = func() {
		c.mgr.CloseObserver(o)
	}
}

func (c *Controller) syncWorkbenchMemoryFiles(o *session.ProjectObserverState) {
	if o == nil || o.ProjectID == "" {
		return
	}
	nextFiles := c.projectedMemoryFiles(o.ProjectID)
	if session.ProjectMemoryContentVersion(o.Workbench.Files) != session.ProjectMemoryContentVersion(nextFiles) {
		o.Workbench.Files = nextFiles
	}
}

func (c *Controller) projectedMemoryFiles(projectID string) []session.ProjectMemoryFile {
	c.mgr.mu.Lock()
	defer c.mgr.mu.Unlock()
	if projectID == "" || len(c.flow.materials) == 0 {
		return nil
	}
	var files []session.ProjectMemoryFile
	for _, path := range workbenchMaterialPaths {
		d := c.flow.materials[projectID+"\x00"+path]
		if d == nil || !d.Loaded || d.ProjectID != projectID {
			continue
		}
		text := d.Saved
		files = append(files, session.ProjectMemoryFile{
			Name:        d.Path,
			Description: memoryMaterialDescription(d.Path, text),
			Modified:    memoryContentDigest(text),
			Size:        int64(len(text)),
		})
	}
	return files
}

func memoryMaterialDescription(path, text string) string {
	label := memoryMaterialLabel(path)
	excerpt := firstNonEmptyLine(text)
	if excerpt == "" {
		return label
	}
	return label + " · " + excerpt
}

func memoryMaterialLabel(path string) string {
	switch path {
	case "charter.md":
		return localizedText("项目规则", "Project rules")
	case "preferences.md":
		return localizedText("偏好", "Preferences")
	case "notes.md":
		return localizedText("笔记", "Notes")
	case "research-hosts.txt":
		return localizedText("研究站点", "Research sites")
	default:
		return path
	}
}

func firstNonEmptyLine(text string) string {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > maxMemoryExcerptRunes {
			runes := []rune(line)
			return string(runes[:maxMemoryExcerptRunes-1]) + "…"
		}
		return line
	}
	return ""
}

func memoryContentDigest(text string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	return strconv.FormatUint(h.Sum64(), 16)
}

func (c *Controller) reloadWorkbenchLibrary(win any, projectID string) {
	if projectID == "" {
		return
	}
	c.mgr.mu.Lock()
	d := c.flow.documents
	expectedClient, expectedGen, expectedNav := c.flow.client, c.flow.generation, c.flow.navigation
	c.mgr.mu.Unlock()
	if d != nil && d.browser.Snapshot().Scope.ProjectID == projectID {
		c.runDocuments(win, d, "list", "")
		return
	}
	c.openDocuments(win, projectID, expectedClient, expectedGen, expectedNav)
}

func (c *Controller) reloadWorkbenchMemory(win any, o *session.ProjectObserverState, projectID string) {
	if projectID == "" {
		return
	}
	targetPath := ""
	c.mgr.mu.Lock()
	f := &c.flow
	if d := f.materials[f.materialKey]; d != nil && d.ProjectID == projectID && projectflow.IsMaterialPath(d.Path) {
		targetPath = d.Path
	} else {
		for _, path := range workbenchMaterialPaths {
			d := f.materials[projectID+"\x00"+path]
			if d != nil && d.Loaded && !d.Dirty() {
				targetPath = path
				break
			}
		}
	}
	c.mgr.mu.Unlock()
	if targetPath != "" {
		c.runMaterial(win, projectID, targetPath, "reload")
	}
	c.syncWorkbenchMemoryFiles(o)
}

// OnEmit routes project-scoped Host $events to matching active observer workbenches.
// It preserves Manager.mu as a leaf lock by never invoking HostDeps or UI callbacks under the lock.
func (m *Manager) OnEmit(client *dsh.Client, emit dsh.EventsEmit) {
	if m == nil || client == nil {
		return
	}
	event, ok := parseProjectLiveEvent(emit)
	if !ok {
		return
	}
	if m.deps.HostSnapshot != nil {
		snap := m.hostSnapshot()
		if snap.Client != nil && snap.Client != client {
			return
		}
	}
	var win any
	if m.deps.MainWindow != nil {
		win = m.deps.MainWindow()
	}

	m.mu.Lock()
	var targets []*session.ProjectObserverState
	for o, c := range m.observers {
		if o != nil && c != nil && c.flow.client == client && c.flow.observerOpen && o.ProjectID == event.ProjectID {
			targets = append(targets, o)
		}
	}
	m.mu.Unlock()
	if len(targets) == 0 {
		return
	}

	m.updateWindow(win, func() {
		for _, o := range targets {
			m.mu.Lock()
			c := m.observers[o]
			active := c != nil && c.flow.client == client && c.flow.observerOpen && o.ProjectID == event.ProjectID
			m.mu.Unlock()
			if !active {
				continue
			}
			o.Workbench.ApplyLiveEvent(event)
		}
	})
}

func parseProjectLiveEvent(emit dsh.EventsEmit) (session.ProjectLiveEvent, bool) {
	if emit.Type != dsh.EventEmit {
		return session.ProjectLiveEvent{}, false
	}
	kind := strings.TrimSpace(emit.Event)
	kind = strings.TrimPrefix(kind, "dsh-project/")
	kind = strings.TrimPrefix(kind, "project/")
	switch kind {
	case "memory.updated", "library.updated", "project.updated", "coordinator.notified", "project.deleted":
	default:
		return session.ProjectLiveEvent{}, false
	}
	projectID := extractProjectEventID(emit.Args)
	if projectID == "" {
		return session.ProjectLiveEvent{}, false
	}
	return session.ProjectLiveEvent{
		Type:      kind,
		ProjectID: projectID,
	}, true
}

func extractProjectEventID(args []json.RawMessage) string {
	if len(args) == 0 {
		return ""
	}
	raw := args[0]
	var payload struct {
		ProjectID      string `json:"projectId"`
		ProjectIDSnake string `json:"project_id"`
		Project        *struct {
			ID string `json:"id"`
		} `json:"project"`
	}
	if json.Unmarshal(raw, &payload) == nil {
		if id := strings.TrimSpace(payload.ProjectID); id != "" {
			return id
		}
		if id := strings.TrimSpace(payload.ProjectIDSnake); id != "" {
			return id
		}
		if payload.Project != nil {
			if id := strings.TrimSpace(payload.Project.ID); id != "" {
				return id
			}
		}
	}
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return strings.TrimSpace(id)
	}
	return ""
}
