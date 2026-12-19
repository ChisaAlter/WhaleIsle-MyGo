package assistantctl

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"whaleisle/internal/config"
	"whaleisle/internal/desktop/bots"
	"whaleisle/internal/desktop/captain"
	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
)

// Native bots wiring (phase 6b1). When NativeBotsEnabled is set the service
// owns the catalog in-process: the vendored dshbot plugin is not mounted and
// every bot flow in this package goes through the native backend instead of
// the /dshbot/* HTTP control plane. The flag is dev-only in this phase;
// nothing in the UI toggles it.
//
// Activation contract: OpenNativeBots runs in the deferred cold-store phase.
// On first enable the one-time import of the legacy catalog runs before the
// service is used, and the memory-write gate flips only after a successful
// import. An import failure disables the native backend for the run — the
// error is surfaced, never half-run.

// OpenNativeBots opens the native bots core under userData when the config
// flag is on. A nil config store or a false flag is a clean no-op: the HTTP
// backend stays in charge.
func (s *Service) OpenNativeBots(userData string) {
	if s == nil {
		return
	}
	cfgStore := s.safeHost().Config()
	if cfgStore == nil || !cfgStore.Get().NativeBotsEnabled {
		return
	}
	service, err := bots.Open(userData)
	if err != nil {
		s.AttachNativeBots(nil, nil, err)
		return
	}
	backend := bots.NewBackend(service)
	backend.Captain = lazyCaptainStore{s: s}
	s.attachNativeBackend(service, backend)
	if err := s.activateNativeBots(service); err != nil {
		s.AttachNativeBots(nil, nil, err)
		return
	}
	s.AttachNativeBots(service, backend, nil)
	s.SyncNativeRoster()
}

func (s *Service) attachNativeBackend(service *bots.Service, backend *bots.Backend) {
	host := s.safeHost()
	backend.HostClient = host.CurrentClient
	backend.MemoryHome = func() string {
		return host.DshHome()
	}
	backend.ResolveWorkspace = func(workspaceID string) (string, bool) {
		sessions := host.Sessions()
		client := host.CurrentClient()
		if sessions == nil || client == nil {
			return "", false
		}
		rows, ok := sessions.CachedWorkspaceChoices(client)
		if !ok {
			return "", false
		}
		for _, row := range rows {
			if row.WorkspaceID == workspaceID && strings.TrimSpace(row.Path) != "" {
				return row.Path, true
			}
		}
		return "", false
	}
}

// activateNativeBots runs the first-enable import and flips the memory gate.
// The import is idempotent by source hash; a missing legacy catalog is not an
// error (fresh installs have nothing to import).
func (s *Service) activateNativeBots(service *bots.Service) error {
	home := s.safeHost().DshHome()
	if home == "" {
		return errors.New("native bots: DSH_HOME is unavailable")
	}
	// A missing legacy catalog is a fresh install, not an error: nothing to
	// import, memory writes still activate.
	if _, statErr := os.Stat(filepath.Join(home, "dshbot-catalog.json")); statErr == nil {
		if _, err := service.ImportFromDshbot(home); err != nil {
			return err
		}
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	service.ActivateMemoryWrites()
	// Startup reconcile (inbox-drain.js restorePendingInbox): entries stranded
	// in notified/claimed by a process death return to pending so the next
	// wake or turn delivers them. Best-effort like the plugin's — a reconcile
	// failure must not disable the whole native path.
	_, _ = service.ReconcileInbox()
	// Room runtime reconcile (group-member-runtime.js fresh-boot semantics):
	// in-flight member turns died with the process — never resumed as live.
	_ = service.ReconcileRoomRuntimes()
	return nil
}

// AttachNativeBots publishes the native backend state. A nil service with a
// non-nil error disables the native path for the run.
func (s *Service) AttachNativeBots(service *bots.Service, backend *bots.Backend, loadErr error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.nativeBots = backend
	if loadErr != nil {
		s.nativeBotsError = assistantFaultText("bots.open", loadErr)
	} else {
		s.nativeBotsError = ""
	}
	s.mu.Unlock()
	if backend != nil {
		// The routine loop rides the backend activation like the plugin's
		// 10s control.tick; suspension stops it through SuspendAll.
		s.startRoutineScheduler()
	}
}

// NativeBotsBackend returns the active native backend, or nil when the HTTP
// plugin path owns the catalog.
func (s *Service) NativeBotsBackend() *bots.Backend {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nativeBots
}

// NativeBotsError is the surfaced activation failure, empty when healthy.
func (s *Service) NativeBotsError() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nativeBotsError
}

// botBackend is the single seam decision: every dshbot control-plane call in
// the assistant package goes through it. Native when the flag-owned backend
// attached successfully; the plugin HTTP client otherwise.
func (s *Service) botBackend(ep harness.Endpoint) pluginrpc.DshbotBackend {
	if backend := s.NativeBotsBackend(); backend != nil {
		return backend
	}
	return s.safeHost().PluginRPCClient(ep)
}

// DispatchBotsFromHost is the mygo-bots bridge entry behind /desktop/bots.
// The bot principal is derived from the authentic session id through the
// native catalog — the only authoritative session→bot mapping — never from
// payload fields. Non-bot sessions are refused.
func (s *Service) DispatchBotsFromHost(ctx context.Context, action, sessionID string, payload json.RawMessage) (any, error) {
	if s == nil {
		return nil, errors.New("native bots are not available")
	}
	s.mu.Lock()
	backend := s.nativeBots
	loadErr := s.nativeBotsError
	s.mu.Unlock()
	if backend == nil {
		if loadErr == "" {
			loadErr = "native bots are not enabled"
		}
		return nil, errors.New(loadErr)
	}
	if action == "catalog" || action == "drain/pending" || action == "routine/trigger" || action == "plan/next" || action == "plan/settle" {
		// Sessionless bridge cache feed and drain-poll listing; see
		// Backend.DispatchBridged for the scope rationale.
		return backend.DispatchBridged(ctx, action, "", payload)
	}
	item, ok := backend.Service().ItemBySession(sessionID)
	if ok && item.Kind == "room" {
		// Room protocol actions are room-scoped: the room session itself is
		// the principal. Anything else stays refused for rooms.
		if !strings.HasPrefix(action, "room/") {
			return nil, errors.New("this session is not a registered bot")
		}
		return backend.DispatchBridged(ctx, action, item.ID, payload)
	}
	if !ok {
		// Group member sessions carry no catalog item; ownership is encoded
		// in the deterministic session id (group-member-runtime.js
		// decodeMemberIdentity). Decode it and derive the room principal —
		// the payload never decides which room this is.
		if roomSessionID, _, decoded := bots.GroupMemberSessionIdentity(sessionID); decoded {
			if room, found := backend.Service().ItemBySession(roomSessionID); found && room.Kind == "room" {
				if !strings.HasPrefix(action, "room/") {
					return nil, errors.New("this session is not a registered bot")
				}
				return backend.DispatchBridged(ctx, action, room.ID, payload)
			}
		}
		return nil, errors.New("this session is not a registered bot")
	}
	return backend.DispatchBridged(ctx, action, item.ID, payload)
}

// RunNativeBotsHygiene reconciles managed session titles and presentation
// on each Host connect (session-hygiene.js bootstrapSessionHygiene). It is a
// no-op unless the native backend owns the catalog, and best-effort when it
// runs: hygiene never blocks or fails the connect path.
func (s *Service) RunNativeBotsHygiene(ctx context.Context, client *dsh.Client) {
	if s == nil || client == nil {
		return
	}
	backend := s.NativeBotsBackend()
	if backend == nil {
		return
	}
	go func() {
		bots.ReconcileManagedSessions(ctx, client, backend.Service().Items())
	}()
	s.SyncNativeRoster()
}

// SyncNativeRoster fills the sidebar roster cache from the native catalog.
// The cache exists for the plugin control plane, where describe-driven flows
// (contacts sync, mark-read, lifecycle writes) keep it warm; in native mode
// none of those run at startup, so without this fill the 大肥鱼队友 section
// stays empty no matter what the catalog holds. The fill is idempotent and
// best-effort: it no-ops when either piece is missing, and it runs again on
// every Host connect, on roster attach, and after native activation, since
// those three have no ordering guarantee.
func (s *Service) SyncNativeRoster() {
	if s == nil {
		return
	}
	backend := s.NativeBotsBackend()
	roster := s.DshbotRoster()
	if backend == nil || roster == nil {
		return
	}
	ep, _, _ := s.safeHost().BootEndpoint()
	host := s.safeHost()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		view, err := backend.DshbotDescribeTyped(ctx, "")
		if err != nil || view.View.NS == "" {
			return
		}
		host.RunOnMain(func() {
			if s.DshbotRoster() != roster || s.NativeBotsBackend() != backend {
				return
			}
			roster.SetFromDescribeForHost(view, false, ep.Origin)
		})
	}()
}

// lazyCaptainStore resolves the captain service at call time: OpenNativeBots
// and OpenCaptain have no ordering guarantee at startup, so the plan gate's
// store must bind lazily rather than capture a nil handle.
type lazyCaptainStore struct {
	s *Service
}

func (l lazyCaptainStore) service() (*captain.Service, error) {
	if l.s == nil {
		return nil, errors.New("captain work-item storage is not available")
	}
	svc := l.s.CaptainService()
	if svc == nil {
		return nil, errors.New("captain work-item storage is not available")
	}
	return svc, nil
}

func (l lazyCaptainStore) Apply(cmd captain.Command, p captain.Principal) (captain.Result, error) {
	svc, err := l.service()
	if err != nil {
		return captain.Result{}, err
	}
	return svc.Apply(cmd, p)
}

func (l lazyCaptainStore) Get(uid string) (captain.Item, error) {
	svc, err := l.service()
	if err != nil {
		return captain.Item{}, err
	}
	return svc.Get(uid)
}

func (l lazyCaptainStore) UIDByNumber(number int) string {
	svc, err := l.service()
	if err != nil {
		return ""
	}
	return svc.UIDByNumber(number)
}

// DecideRoomPlanForItem applies the owner decision on the plan behind one
// approval item uid (the 批准计划/驳回 buttons on plan-linked items). Like
// ApplyCaptainOwner the write runs off the calling thread with one-flight
// busy semantics, because it touches both journals (captain items first,
// then the plan decision).
func (s *Service) DecideRoomPlanForItem(itemUID string, approve bool, reason string, invalidate func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.captainWriteBusy {
		s.mu.Unlock()
		return
	}
	backend := s.nativeBots
	s.captainWriteBusy = true
	s.captainWriteError = ""
	s.captainWriteConflict = false
	s.mu.Unlock()
	if invalidate != nil {
		invalidate()
	}
	go func() {
		var err error
		if backend == nil {
			err = errors.New("native bots are not enabled")
		} else {
			plan, ok := backend.Service().RoomPlanByApprovalItem(itemUID)
			if !ok {
				err = errors.New("no pending plan links this item")
			} else {
				_, err = backend.DecideRoomPlan(context.Background(), plan.ID, approve, reason)
			}
		}
		s.mu.Lock()
		s.captainWriteBusy = false
		if err != nil {
			s.captainWriteError = assistantFaultText("captain.write", err)
		}
		s.mu.Unlock()
		if invalidate != nil {
			invalidate()
		}
	}()
}

// BotBackend exposes the seam decision for host-agnostic consumers (legacy
// project memory migration): native backend when attached, the plugin HTTP
// client otherwise.
func (s *Service) BotBackend(ep harness.Endpoint) pluginrpc.DshbotBackend {
	return s.botBackend(ep)
}

// dshbotSurfaceEnabled reports whether the bots surface has a live owner. The
// native backend's presence supersedes the dead plugin-era dshbotEnabled flag
// (config.go documents it as scheduled for retirement): a migrated user with
// the flag off still owns the catalog in-process, and every gate keyed on the
// flag alone hides the surface anyway — the same seam captainSurfaceAvailable
// already fixed for the cmd layer. In plugin mode the flag remains the gate.
func (s *Service) dshbotSurfaceEnabled(cfgStore *config.Store) bool {
	if s != nil && s.NativeBotsBackend() != nil {
		return true
	}
	return cfgStore != nil && cfgStore.Get().DshbotEnabled
}
