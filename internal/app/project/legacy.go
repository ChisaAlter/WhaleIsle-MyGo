package projectctl

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"whaleisle/internal/desktop/captain"
	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/projectlegacy"
	"whaleisle/internal/ui/i18n"
)

// LegacyController owns the read-only legacy-project section: snapshot
// loading (plugin-free file reads), imports into Captain, and memory
// migration through whichever bot backend is active. It never writes to the
// legacy storage.
type LegacyController struct {
	// Home resolves DSH_HOME (paths.DshHome at wiring time).
	Home func() string
	// Captain resolves the live captain service; nil disables import actions.
	Captain func() *captain.Service
	// MemoryBackend resolves the active dshbot backend (native or pluginrpc)
	// for memory migration writes.
	MemoryBackend func() pluginrpc.DshbotBackend
	// Bots resolves the import target roster (id, name, session id).
	Bots func() []LegacyBotTarget
	// NowMs is the clock seam for tests.
	NowMs func() int64
	// OnChange notifies the shell that visible state changed after an async
	// action completed — cmd/whaleisle wires it to the window invalidate.
	// Memory migration never touches the captain service, so without this
	// its notice would lag until the next unrelated repaint.
	OnChange func()

	mu             sync.Mutex
	snapshot       projectlegacy.Snapshot
	loaded         bool
	loadErr        string
	imported       map[string]int    // "<project>/<request>@<revision>" → item number
	memoryImported map[string]bool   // projectID → done
	memoryReports  map[string]string // projectID → last report summary
	busy           bool
	notice         string
	err            string
}

// LegacyBotTarget is one importable bot.
type LegacyBotTarget struct {
	ID        string
	Name      string
	SessionID string
}

// NewLegacyController wires the section with the given dependencies.
func NewLegacyController(home func() string, captainSvc func() *captain.Service, memoryBackend func() pluginrpc.DshbotBackend, bots func() []LegacyBotTarget) *LegacyController {
	return &LegacyController{
		Home:           home,
		Captain:        captainSvc,
		MemoryBackend:  memoryBackend,
		Bots:           bots,
		NowMs:          func() int64 { return time.Now().UnixMilli() },
		imported:       map[string]int{},
		memoryImported: map[string]bool{},
		memoryReports:  map[string]string{},
	}
}

// HasLegacyData reports whether a catalog exists — the cheap gate the frame
// uses before paying for a snapshot read.
func (c *LegacyController) HasLegacyData() bool {
	if c == nil || c.Home == nil {
		return false
	}
	return projectlegacy.HasCatalog(c.Home())
}

// Load reads (or re-reads) the catalog snapshot off the calling goroutine's
// way: file IO is fast and atomicity is guaranteed by the storage-json
// publish protocol, so this runs synchronously but is only invoked when the
// section is first expanded or explicitly refreshed.
func (c *LegacyController) Load() {
	if c == nil || c.Home == nil {
		return
	}
	snap, err := projectlegacy.ReadCatalog(c.Home(), c.NowMs())
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loaded = true
	if err != nil {
		log.Printf("[project] legacy catalog load: %v", err)
		c.loadErr = errcopy.Sentence(err)
		c.snapshot = projectlegacy.Snapshot{}
		return
	}
	c.loadErr = ""
	c.snapshot = snap
	c.rebuildImportedLocked()
}

// rebuildImportedLocked rescans the captain items for legacy links so
// imported chips survive restarts and reflect imports from any window.
func (c *LegacyController) rebuildImportedLocked() {
	service := c.Captain()
	if service == nil {
		return
	}
	items := service.FindByLink(captain.LinkLegacyProject, "*")
	for _, item := range items {
		for _, link := range item.Links {
			if link.Kind != captain.LinkLegacyProject {
				continue
			}
			// ref "legacy-project:<projectId>/<requestId>@<revision>"
			ref := strings.TrimPrefix(link.Ref, "legacy-project:")
			c.imported[ref] = item.Number
		}
	}
}

// LegacyData is the controller's plain-data view for the UI layer; the
// sidebar model is built from it in cmd/whaleisle so this package never
// imports UI.
type LegacyData struct {
	Loaded         bool
	LockHeld       bool
	Busy           bool
	Error          string
	Notice         string
	Projects       []projectlegacy.Project
	Requests       []projectlegacy.Request
	Imported       map[string]int  // "<project>/<request>@<revision>" → item number
	MemoryImported map[string]bool // projectID → done
}

// Data snapshots the controller state for one frame.
func (c *LegacyController) Data() LegacyData {
	var d LegacyData
	if c == nil {
		return d
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	d.Loaded = c.loaded
	d.LockHeld = c.snapshot.LockHeld
	d.Busy = c.busy
	d.Error = c.err
	d.Notice = c.notice
	if c.loadErr != "" {
		d.Error = c.loadErr
	}
	d.Projects = append(d.Projects, c.snapshot.Catalog.Projects...)
	d.Requests = append(d.Requests, c.snapshot.Catalog.Requests...)
	d.Imported = map[string]int{}
	for key, number := range c.imported {
		d.Imported[key] = number
	}
	d.MemoryImported = map[string]bool{}
	for id, done := range c.memoryImported {
		d.MemoryImported[id] = done
	}
	return d
}

// BotTargets exposes the import-target roster for the UI pickers.
func (c *LegacyController) BotTargets() []LegacyBotTarget {
	return c.botsSafe()
}

// ReadMaterial returns one material file body for the read-only view.
func (c *LegacyController) ReadMaterial(projectID, name string) string {
	project := c.findProject(projectID)
	if project == nil || project.StorageRoot == "" {
		return ""
	}
	body, err := projectlegacy.ReadMaterial(project.StorageRoot, name)
	if err != nil {
		log.Printf("[project] legacy material %s/%s: %v", projectID, name, err)
		return errcopy.Sentence(err)
	}
	return body
}

func (c *LegacyController) botsSafe() []LegacyBotTarget {
	if c.Bots == nil {
		return nil
	}
	return c.Bots()
}

func (c *LegacyController) findProject(id string) *projectlegacy.Project {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.snapshot.Catalog.Projects {
		if c.snapshot.Catalog.Projects[i].ID == id {
			return &c.snapshot.Catalog.Projects[i]
		}
	}
	return nil
}

func (c *LegacyController) findRequest(projectID, requestID string) *projectlegacy.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.snapshot.Catalog.Requests {
		req := &c.snapshot.Catalog.Requests[i]
		if req.ProjectID == projectID && req.ID == requestID {
			return req
		}
	}
	return nil
}

func (c *LegacyController) setBusy(busy bool) {
	c.mu.Lock()
	c.busy = busy
	c.mu.Unlock()
}

func (c *LegacyController) finish(notice, errText string) {
	c.mu.Lock()
	c.busy = false
	c.notice = notice
	c.err = errText
	c.rebuildImportedLocked()
	onChange := c.OnChange
	c.mu.Unlock()
	if onChange != nil {
		onChange()
	}
}

// ImportRequest converts one legacy request. Runs synchronously; callers
// dispatch it on a goroutine from the UI.
func (c *LegacyController) ImportRequest(projectID, requestID, botID string) {
	service := c.Captain()
	project := c.findProject(projectID)
	request := c.findRequest(projectID, requestID)
	if service == nil || project == nil || request == nil {
		c.finish("", i18n.T(i18n.KeyProjectLegacyImportUnavailable))
		return
	}
	c.setBusy(true)
	result, err := projectlegacy.ImportRequest(service, *project, *request, botID, false)
	if err != nil {
		log.Printf("[project] legacy import request %s/%s: %v", projectID, requestID, err)
		c.finish("", errcopy.Sentence(err))
		return
	}
	if result.Existing {
		c.finish(fmt.Sprintf(i18n.T(i18n.KeyProjectLegacyAlreadyWorkItem), result.ItemNumber), "")
		return
	}
	c.finish(fmt.Sprintf(i18n.T(i18n.KeyProjectLegacyConvertedWorkItem), result.ItemNumber), "")
}

// ImportAll imports every open request of one project.
func (c *LegacyController) ImportAll(projectID, botID string) {
	service := c.Captain()
	project := c.findProject(projectID)
	if service == nil || project == nil {
		c.finish("", i18n.T(i18n.KeyProjectLegacyImportUnavailable))
		return
	}
	c.mu.Lock()
	var requests []projectlegacy.Request
	for _, req := range c.snapshot.Catalog.Requests {
		if req.ProjectID == projectID {
			requests = append(requests, req)
		}
	}
	c.mu.Unlock()
	c.setBusy(true)
	results := projectlegacy.ImportProjectOpenRequests(service, *project, requests, botID)
	imported, skipped := 0, 0
	for _, result := range results {
		if result.ItemUID != "" {
			imported++
		} else if result.Skipped {
			skipped++
		}
	}
	c.finish(fmt.Sprintf(i18n.T(i18n.KeyProjectLegacyImportAllSummary), imported, skipped), "")
}

// ImportMemory migrates the project's memory materials into the bot's notes.
func (c *LegacyController) ImportMemory(projectID, botID string) {
	backend := c.MemoryBackend()
	project := c.findProject(projectID)
	if backend == nil || project == nil {
		c.finish("", i18n.T(i18n.KeyProjectLegacyMemoryMigrationUnavailable))
		return
	}
	sessionID := ""
	for _, bot := range c.botsSafe() {
		if bot.ID == botID {
			sessionID = bot.SessionID
		}
	}
	materials := projectlegacy.MemoryMaterials(project.StorageRoot)
	store := &backendMemoryStore{backend: backend, sessionID: sessionID}
	c.setBusy(true)
	report, err := projectlegacy.ImportProjectMemory(store, botID, *project, materials, 8000)
	if err != nil {
		log.Printf("[project] legacy import memory %s: %v", projectID, err)
		c.finish("", errcopy.Sentence(err))
		return
	}
	c.mu.Lock()
	c.memoryImported[projectID] = true
	c.mu.Unlock()
	if report.AlreadyPresent {
		c.finish(i18n.T(i18n.KeyProjectLegacyMemoryAlreadyMigrated), "")
		return
	}
	c.finish(fmt.Sprintf(i18n.T(i18n.KeyProjectLegacyMemoryMigratedLines), report.LinesAdded), "")
}

// backendMemoryStore adapts the active dshbot backend (native or plugin) to
// the whole-track CAS surface the importer needs. Both backends expose
// memory/get + memory/replace with the same shapes.
type backendMemoryStore struct {
	backend   pluginrpc.DshbotBackend
	sessionID string
}

func (s *backendMemoryStore) ReadBotTrack(botID string) (string, string, error) {
	result, err := s.backend.DshbotMemory(context.Background(), botID)
	if err != nil {
		return "", "", err
	}
	return result.Bot.Text, result.Bot.Revision, nil
}

func (s *backendMemoryStore) ReplaceBotTrack(botID, text, expectedRevision string) error {
	result, err := s.backend.DshbotMemory(context.Background(), botID)
	if err != nil {
		return err
	}
	_, err = s.backend.DshbotReplaceMemory(context.Background(), pluginrpc.DshbotMemoryCommand{
		BotID:          botID,
		SessionID:      s.sessionID,
		Track:          "bot",
		MemoryRevision: expectedRevision,
		Text:           text,
		Limit:          result.Limits.Bot,
	})
	return err
}

// ResolveItem maps an item number back to its bot and uid for navigation.
func (c *LegacyController) ResolveItem(number int) (string, string) {
	service := c.Captain()
	if service == nil {
		return "", ""
	}
	page := service.List(captain.ListFilter{Limit: captain.LimitListPageMax})
	for _, item := range page.Items {
		if item.Number == number {
			return item.OwnerBotID, item.UID
		}
	}
	return "", ""
}

// Loaded reports whether a snapshot has been read at least once.
func (c *LegacyController) Loaded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loaded
}

// ImportRequestAsync / ImportAllAsync / ImportMemoryAsync are the UI-action
// entry points: the controller owns the goroutine so view wiring never
// spawns one (uipurity). The synchronous variants remain for tests.
func (c *LegacyController) ImportRequestAsync(projectID, requestID, botID string) {
	go c.ImportRequest(projectID, requestID, botID)
}

func (c *LegacyController) ImportAllAsync(projectID, botID string) {
	go c.ImportAll(projectID, botID)
}

func (c *LegacyController) ImportMemoryAsync(projectID, botID string) {
	go c.ImportMemory(projectID, botID)
}
