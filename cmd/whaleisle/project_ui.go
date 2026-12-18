package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	projectctl "whaleisle/internal/app/project"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/captain"
	desktopcomponents "whaleisle/internal/desktop/components"
	"whaleisle/internal/desktop/deeplink"
	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/desktop/mediapreview"
	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/desktop/previewprocess"
	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/desktop/taskcontrol"
	desktopwebview "whaleisle/internal/desktop/webview"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/projectlegacy"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/projects"
	"whaleisle/internal/ui/settings"
	"whaleisle/internal/ui/workspacepicker"
)

func projectWindowRef(w *mygo.Window) any {
	if w == nil {
		return nil
	}
	return w
}

func (s *mainState) projectManager() *projectctl.Manager {
	if s == nil {
		return projectctl.NewManager(projectctl.HostDeps{})
	}
	s.initCtrlMu.Lock()
	if s.projectCtl == nil {
		s.projectCtl = projectctl.NewManager(mainProjectDeps{s: s}.hostDeps())
	}
	mgr := s.projectCtl
	s.initCtrlMu.Unlock()
	return mgr
}

func (s *mainState) projectLaunchAccess(initial config.Config) (func(context.Context, map[string]any) map[string]any, func(context.Context) ([]string, error)) {
	return s.projectManager().LaunchAccess(initial)
}

func (s *mainState) projectPreferenceAccess() *settings.ProjectPreferenceAccess {
	return s.projectManager().PreferenceAccess()
}

func (s *mainState) ordinaryTeamModel(win *mygo.Window) projects.OrdinaryTeamModel {
	return s.projectManager().OrdinaryTeamModel(projectWindowRef(win))
}

func (s *mainState) projectDirectoryActions(win *mygo.Window) []workspacepicker.DirectoryAction {
	return s.projectManager().DirectoryActions(projectWindowRef(win))
}

func (s *mainState) bindProjectModel(win *mygo.Window, m *frame.Model) {
	if m == nil {
		return
	}
	m.Projects = s.projectManager().BindModel(projectWindowRef(win), m.ThemeID, m.SystemDark)
	s.bindProjectLegacy(win, m)
	s.bindProjectWorkspaceReturn(win, m)
}

// The entry is a preference, not authority; Store validates it at the moment
// the user returns. It is never carried onto another Host or another folder.
type projectWorkspaceOrigin struct {
	store *session.Store
	host  uint64
	id    string
}

func (s *mainState) bindProjectWorkspaceReturn(win *mygo.Window, m *frame.Model) {
	sessions := m.Store
	if sessions == nil {
		return
	}
	snap := sessions.Published().Value
	var parent string
	for _, item := range snap.Items {
		if item.SessionID == snap.SelectedID {
			parent = item.ParentID
			break
		}
	}
	project, known, _ := projects.ConversationProject(m.Projects, snap.SelectedID, parent)
	if !known {
		remember := func() {
			if snap.SelectedID != "" && parent == "" && sessions.SelectedSessionID() == snap.SelectedID &&
				sessions.WorkspaceHostGeneration() == snap.WorkspaceLayout.HostGeneration {
				s.mu.Lock()
				if s.sessions == sessions && s.win == win && !s.quitting {
					s.projectWorkspaceOrigin = projectWorkspaceOrigin{store: sessions, host: snap.WorkspaceLayout.HostGeneration, id: snap.SelectedID}
				}
				s.mu.Unlock()
			}
		}
		if create := m.Projects.OnCreateFromDraft; create != nil {
			m.Projects.OnCreateFromDraft = func() { remember(); create() }
		}
		if open := m.Projects.OnOpen; open != nil {
			m.Projects.OnOpen = func(id string) { remember(); open(id) }
		}
		return
	}
	if project.ID == "" || snap.SelectedID == "" {
		return
	}

	s.mu.Lock()
	origin := s.projectWorkspaceOrigin
	s.mu.Unlock()
	preferred := ""
	if origin.store == sessions && origin.host == snap.WorkspaceLayout.HostGeneration {
		preferred = origin.id
	}
	leads := make([]string, 0, len(m.Projects.Listing.Projects))
	for _, p := range m.Projects.Listing.Projects {
		leads = append(leads, p.CoordinatorSessionID)
	}
	scope := &projects.WorkspaceScope{SessionID: snap.SelectedID}
	if target := sessions.CaptureWorkspaceReturn(snap.SelectedID, project.CanonicalWorkingDirectory, preferred, leads); target != nil {
		scope.WorkspaceTitle = session.WorkspaceDisplayTitle(target.Title(), i18n.T(i18n.KeyWSDefaultWorkspaceTitle))
		scope.OnReturn = func() {
			s.mu.Lock()
			current := !s.quitting && s.sessions == sessions && s.win == win && s.currentRoute().IsConversation()
			s.mu.Unlock()
			if !current || !target.Select() {
				return
			}
			s.mu.Lock()
			s.resumePendingSession = ""
			s.mu.Unlock()
		}
	}
	m.Projects.WorkspaceScope = scope
}

func (s *mainState) beginProjectPresentationFrame() func() {
	return s.projectManager().BeginPresentationFrame()
}

func (s *mainState) bindProjectNativeConsumers(win *mygo.Window, m *projects.Model) {
	s.projectManager().BindNativeConsumers(projectWindowRef(win), m)
}

func (s *mainState) capturePRViewOwner(root string) func() bool {
	return s.projectManager().CapturePRViewOwner(root)
}

func (s *mainState) projectFileAccessCurrent(sessions *session.Store, client *dsh.Client, host harness.Status) bool {
	return s.projectManager().FileAccessCurrent(sessions, client, host)
}

func projectMountEnabled(cfg config.Config, environment string) bool {
	return projectctl.MountEnabled(cfg, environment)
}

func validateProjectRelativeFile(root, canonicalPath string) (string, error) {
	fail := errors.New(resumeText("项目文件路径不属于报告授权的工作目录。", "The Project file is outside the report's authorized root."))
	rel, ok := files.WorkspaceRelativePath(root, canonicalPath)
	if !ok || rel == "." {
		return "", fail
	}
	if err := workspacefs.ValidateRelativePath(rel); err != nil {
		return "", err
	}
	return rel, nil
}

func projectTargetRelative(t projectflow.FileTarget) (string, error) {
	return projectctl.TargetRelative(t, validateProjectRelativeFile)
}

func projectAbsolutePath(root, value string) string {
	value = strings.ReplaceAll(value, `\`, "/")
	if strings.HasPrefix(value, "/") || len(value) > 1 && value[1] == ':' {
		return value
	}
	return strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/") + "/" + value
}

// --- projectctl.HostDeps ---

type mainProjectDeps struct{ s *mainState }

func (d mainProjectDeps) hostDeps() projectctl.HostDeps {
	return projectctl.HostDeps{
		HostSnapshot: func() projectctl.HostSnapshot {
			d.s.dshMu.Lock()
			client, mux := d.s.dshClient, d.s.dshMux
			d.s.dshMu.Unlock()

			d.s.mu.Lock()
			st := d.s.bootStatus
			sup := d.s.sup
			quitting := d.s.quitting
			curRoute := d.s.currentRoute()
			overlay := curRoute.IsMaintenance() || curRoute.IsSettings() || d.s.closingOverlay
			importBusy := d.s.launcherImportBusy
			tunnel := d.s.sshTunnel
			d.s.mu.Unlock()

			var supID any
			var supStatus harness.Status
			if sup != nil {
				supID = sup
				supStatus = sup.Status()
			}
			remoteConnected := false
			if tunnel != nil {
				if _, status, _ := tunnel.Snapshot(); status == sshremote.TunnelConnected {
					remoteConnected = true
				}
			}
			return projectctl.HostSnapshot{
				Client:           client,
				Mux:              mux,
				Status:           st,
				HasSupervisor:    sup != nil,
				SupervisorID:     supID,
				SupervisorStatus: supStatus,
				Quitting:         quitting,
				OverlayOpen:      overlay,
				ImportBusy:       importBusy,
				RemoteConnected:  remoteConnected,
			}
		},
		LifecycleContext: d.s.lifecycleContext,
		Sessions: func() *session.Store {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.sessions
		},
		Config: func() *config.Store {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.cfgStore
		},
		MainWindow: func() any {
			d.s.mu.Lock()
			w := d.s.win
			d.s.mu.Unlock()
			return projectWindowRef(w)
		},
		RunOnMain: mygo.RunOnMain,
		UpdateWindow: func(win any, fn func()) {
			if fn == nil {
				return
			}
			if w, ok := win.(*mygo.Window); ok {
				if w == nil {
					fn()
					return
				}
				if !w.IsDestroyed() {
					w.Update(fn)
				}
				return
			}
			if win == nil {
				fn()
			}
		},
		Invalidate: func(win any) {
			if w, ok := win.(*mygo.Window); ok && w != nil && !w.IsDestroyed() {
				w.Invalidate()
			}
		},
		OpenDirectoryDialog: func(win any, title, defaultPath string) ([]string, error) {
			w, _ := win.(*mygo.Window)
			return mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:      w,
				Title:       title,
				DefaultPath: defaultPath,
				Directory:   true,
			})
		},
		OpenWorkspaceDirectory: desktopcomponents.OpenInFileManager,
		EnsureWorkspace: func(ctx context.Context, ep harness.Endpoint, dir string) error {
			return harness.EnsureWorkspace(ctx, nil, ep, dir)
		},
		OpenModelSettings: func() {
			d.s.applyDeeplink(deeplink.Target{Action: deeplink.ActionSettings, Section: "models"})
			d.s.mu.Lock()
			set := d.s.settings
			d.s.mu.Unlock()
			if set != nil {
				set.RefreshDescribe(context.Background())
			}
		},
		ValidateRelativeFile: validateProjectRelativeFile,
		OpenAuthorizedFile:   d.openAuthorizedFile,
		ManagedMarketProfile: d.s.managedMarketProfile,
		CaptureWorkspaceAdoption: func(sessions *session.Store) any {
			op := d.s.captureWorkspaceAdoption(sessions)
			return &op
		},
		ApplyWorkspaceAdoption: func(adoptionAny any, _ *session.Store, _ string, leadSessionID string) bool {
			op, ok := adoptionAny.(*workspaceAdoption)
			if !ok || op == nil || !op.carry {
				return true
			}
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			if d.s.composerDrafts[op.sourceID] == op.draft &&
				workspaceSessionDraftRevision(op.draft) == op.revision &&
				bytes.Equal(op.draft.SaveDraft(), op.snapshot) {
				if leadSessionID == op.sourceID || !workspaceSessionDraftOccupied(d.s.composerDrafts[leadSessionID]) {
					d.s.composerDrafts[leadSessionID] = op.draft
					op.draft.TargetID = leadSessionID
					if leadSessionID != op.sourceID {
						delete(d.s.composerDrafts, op.sourceID)
					}
					return true
				}
				return false
			}
			return true
		},
		PlaceLeadDraft: func(sessionID, text string) error {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			target := d.s.composerDraftLocked(sessionID)
			if target.Text != "" || len(target.Attachments) > 0 || target.Sending || target.Preparing > 0 || target.EditSeq > 0 {
				return errors.New(i18n.T(i18n.KeyCmdTheLeadHasADraftOrPendingSendItWas))
			}
			target.Text = text
			target.Client.Sync()
			return nil
		},
		SubmitLeadDraft: func(win any, sessions *session.Store, sessionID, text string) error {
			w, _ := win.(*mygo.Window)
			if sessions == nil || strings.TrimSpace(text) == "" {
				return fmt.Errorf("%s", i18n.T(i18n.KeyCmdProjectRecoveryUnavailable))
			}
			d.s.mu.Lock()
			draft := d.s.composerDraftLocked(sessionID)
			if draft.Text != "" || len(draft.Attachments) > 0 || draft.Sending || draft.Preparing > 0 || draft.EditSeq > 0 || draft.EditSessionID != "" {
				d.s.mu.Unlock()
				return fmt.Errorf("%s", i18n.T(i18n.KeyCmdProjectLeadDraftPending))
			}
			draft.Text = text
			d.s.mu.Unlock()
			draft.Client.Sync()
			snap := sessions.Published().Value
			d.s.submitComposer(w, sessions, draft, sessionID, snap.ScratchCwd, false, snap.ComposerHostGeneration)
			return nil
		},
		OccupiedDraftSessionIDs: func() []string {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			var excluded []string
			for id, draft := range d.s.composerDrafts {
				if workspaceSessionDraftOccupied(draft) {
					excluded = append(excluded, id)
				}
			}
			return excluded
		},
		AcquireExternalMaintenance: func() (func(), error) {
			return importer.AcquireExternalMaintenance(paths.DshHome())
		},
		ProtectTaskAction: func(ctx context.Context, win any, operation string, commit func() error) (bool, error) {
			w, _ := win.(*mygo.Window)
			d.s.mu.Lock()
			sup := d.s.sup
			d.s.mu.Unlock()
			did, err := d.s.protectTaskAction(ctx, w, sup, operation, commit)
			if errors.Is(err, taskcontrol.ErrCancelled) {
				return false, nil
			}
			return did, err
		},
		RestartHost: func(ctx context.Context) error {
			d.s.mu.Lock()
			sup := d.s.sup
			d.s.mu.Unlock()
			if sup == nil {
				return errors.New("desktop supervisor unavailable")
			}
			if err := d.s.closeTaskProtectedResources(); err != nil {
				return err
			}
			d.s.syncHarnessFromConfig()
			if err := sup.RestartAndWait(ctx); err != nil {
				return fmt.Errorf("Project restart failed: %w", err)
			}
			return nil
		},
		VisualReaderAvailable: func() (bool, string) {
			caps := harness.ReadCurrentHostCapabilities(paths.VendorDir(), harness.CurrentHostBridges{})
			return caps.VisualReplyReader, caps.Reason
		},
		CaptureVisualHTML: func(ctx context.Context, html string, width int, appearance string) (projectctl.VisualCaptureResult, error) {
			capture, err := captureHTMLInHelper(ctx, html, width, appearance)
			if err != nil {
				return projectctl.VisualCaptureResult{}, err
			}
			return projectctl.VisualCaptureResult{
				PNG:            capture.PNG,
				ContentHeight:  capture.ContentHeight,
				CapturedHeight: capture.CapturedHeight,
			}, nil
		},
		DecodeVisualBitmap: func(preview *projects.VisualPagePreview, png []byte) error {
			bmp, err := ui.DecodeBitmap(png)
			if err != nil {
				return err
			}
			preview.Bitmap = bmp
			return nil
		},
		NewVisualSurface: func(ctx context.Context, win any, opts projectctl.VisualSurfaceOptions) (projectctl.VisualSurface, error) {
			w, _ := win.(*mygo.Window)
			exe, err := os.Executable()
			if err != nil {
				return nil, err
			}
			handle, err := previewprocess.OpenExperimental(ctx, previewprocess.Options{
				Enabled:    true,
				HelperPath: previewprocess.HelperPath(exe),
			}, previewprocess.Document{
				HTML:       opts.HTML,
				Width:      opts.Width,
				Appearance: opts.Appearance,
				Inline:     opts.Inline,
			})
			if err != nil {
				return nil, err
			}
			return newPublishedHTMLSurface(handle, w), nil
		},
	}
}

func (d mainProjectDeps) openAuthorizedFile(win any, req projectctl.AuthorizedFileRequest) error {
	w, _ := win.(*mygo.Window)
	target := req.Target
	client := req.Client
	model := files.Model{ThemeID: req.ThemeID, SystemDark: req.SystemDark, ImageGeneration: uint64(req.HostGeneration)}
	if req.Local {
		model.OnSaveEdit = workspacefs.BindTextWriter(target.Root, func(full string) error {
			if !req.AccessCurrent() {
				return errors.New(resumeText("项目文件授权已失效，草稿已保留。", "Project file access expired. Your draft was kept."))
			}
			if req.CheckPath != nil {
				return req.CheckPath(full)
			}
			return nil
		})
	} else {
		model.ReadTextPageContext = func(ctx context.Context, path string, offset int64) (workspacefs.TextPage, error) {
			full := projectAbsolutePath(target.Root, path)
			if req.CheckPath != nil {
				if err := req.CheckPath(full); err != nil {
					return workspacefs.TextPage{}, err
				}
			}
			return workspacefs.ReadRemoteTextPage(ctx, client, target.CoordinatorSessionID, full, offset)
		}
		model.ListRemoteContext = func(ctx context.Context, path string) ([]workspacefs.Entry, error) {
			if !req.AccessCurrent() {
				return nil, errors.New(resumeText("项目文件授权已失效。", "Project file access expired."))
			}
			return workspacefs.ListRemoteDirScoped(ctx, client, target.CoordinatorSessionID, projectAbsolutePath(target.Root, path))
		}
		model.ReadImageContext = func(ctx context.Context, path string, limit int64) ([]byte, error) {
			full := projectAbsolutePath(target.Root, path)
			if req.CheckPath != nil {
				if err := req.CheckPath(full); err != nil {
					return nil, err
				}
			}
			return mediapreview.ReadSnapshot(ctx, client, target.CoordinatorSessionID, full, int(limit), req.AccessCurrent)
		}
	}
	model.OpenDocumentViewer = func(path string) (files.DocumentSurface, error) {
		full := projectAbsolutePath(target.Root, path)
		if req.CheckPath != nil {
			if err := req.CheckPath(full); err != nil {
				return nil, err
			}
		}
		docURL, err := desktopwebview.DocumentURL(client.Endpoint.Origin, target.CoordinatorSessionID, full)
		if err != nil {
			return nil, err
		}
		var onChange func()
		if w != nil {
			onChange = w.Invalidate
		}
		return desktopwebview.NewHost(desktopwebview.HostOptions{
			Parent:                w,
			URL:                   docURL,
			Title:                 full,
			Untrusted:             true,
			SessionOrigin:         client.Endpoint.Origin,
			SessionCookie:         client.Endpoint.Cookie,
			OnChange:              onChange,
			OnFailure:             d.s.onEmbeddedPageFailure,
			ShortcutPreferences:   d.s.pageShortcutPreferences(),
			OnShortcutCloseWindow: d.s.queueProductShortcutClose,
		})
	}
	d.s.mu.Lock()
	if d.s.layout.Workspace == nil {
		d.s.layout.Workspace = &frame.WorkspacePanes{}
	}
	panes := d.s.layout.Workspace
	d.s.mu.Unlock()
	if err := panes.OpenAuthorizedProjectFile(target, req.Binding, frame.ProjectFileAccess{Valid: req.AccessCurrent, Model: model}); err != nil {
		return err
	}
	d.s.selectMainPanel("")
	d.s.mu.Lock()
	d.s.filesPaneOpen, d.s.rightPaneTab = true, "files"
	d.s.mu.Unlock()
	return nil
}

var _ = time.Second

// legacyController is the lazy singleton owning the read-only legacy-project
// import section. It is plugin-free: the catalog reader scans files under
// DSH_HOME directly, so the section works with ProjectEnabled off.
func (s *mainState) legacyController() *projectctl.LegacyController {
	if s == nil {
		return nil
	}
	s.initCtrlMu.Lock()
	defer s.initCtrlMu.Unlock()
	if s.legacyCtl == nil {
		s.legacyCtl = projectctl.NewLegacyController(
			paths.DshHome,
			func() *captain.Service { return s.assistantService().CaptainService() },
			func() pluginrpc.DshbotBackend {
				s.mu.Lock()
				ep := s.bootStatus.Endpoint
				s.mu.Unlock()
				return s.assistantService().BotBackend(ep)
			},
			func() []projectctl.LegacyBotTarget {
				var out []projectctl.LegacyBotTarget
				for _, bot := range s.captainRosterData(s.assistantService()).bots {
					out = append(out, projectctl.LegacyBotTarget{ID: bot.ID, Name: bot.Name, SessionID: bot.SessionID})
				}
				return out
			},
		)
	}
	return s.legacyCtl
}

func (s *mainState) bindProjectLegacy(win *mygo.Window, m *frame.Model) {
	if m == nil {
		return
	}
	ctl := s.legacyController()
	if ctl != nil && !ctl.Loaded() {
		ctl.Load()
	}
	if ctl == nil || !ctl.HasLegacyData() {
		return
	}
	ctl.OnChange = func() {
		if win != nil && !win.IsDestroyed() {
			win.Invalidate()
		}
	}
	s.mu.Lock()
	if s.legacyState == nil {
		s.legacyState = &projects.LegacyState{}
	}
	state := s.legacyState
	s.mu.Unlock()
	model := buildLegacyModel(ctl, state, m.ThemeID, m.SystemDark, func() {
		state.Expanded = !state.Expanded
		if state.Expanded {
			ctl.Load()
		}
		if win != nil {
			win.Update(func() {})
		}
	})
	model.OnOpenItem = func(number int) {
		botID, uid := ctl.ResolveItem(number)
		if uid != "" {
			s.openCaptainItem(win, botID, uid)
		}
	}
	m.ProjectsLegacy = model
}

// buildLegacyModel maps the controller's plain data onto the sidebar view
// model — the app package never imports ui/projects.
func buildLegacyModel(ctl *projectctl.LegacyController, state *projects.LegacyState, themeID string, systemDark bool, onToggle func()) projects.LegacyModel {
	d := ctl.Data()
	m := projects.LegacyModel{
		State: state, ThemeID: themeID, SystemDark: systemDark,
		Expanded: state != nil && state.Expanded, OnToggle: onToggle,
		Loaded: d.Loaded, LockHeld: d.LockHeld, Busy: d.Busy,
		Error: d.Error, Notice: d.Notice,
		MemoryImported: d.MemoryImported,
	}
	for _, bot := range ctl.BotTargets() {
		m.Bots = append(m.Bots, projects.LegacyBot{ID: bot.ID, Name: bot.Name})
	}
	for _, project := range d.Projects {
		lp := projects.LegacyProject{Project: project, Imported: map[string]int{}}
		for _, req := range d.Requests {
			if req.ProjectID != project.ID {
				continue
			}
			lp.Requests = append(lp.Requests, req)
			key := fmt.Sprintf("%s/%s@%d", project.ID, req.ID, req.Revision)
			if number, ok := d.Imported[key]; ok {
				lp.Imported[fmt.Sprintf("%s@%d", req.ID, req.Revision)] = number
			}
		}
		if project.StorageRoot != "" {
			lp.Materials = projectlegacy.ListMaterials(project.StorageRoot)
		}
		m.Projects = append(m.Projects, lp)
	}
	m.OnImportRequest = ctl.ImportRequestAsync
	m.OnImportAll = ctl.ImportAllAsync
	m.OnImportMemory = ctl.ImportMemoryAsync
	m.OnReadMaterial = ctl.ReadMaterial
	return m
}
