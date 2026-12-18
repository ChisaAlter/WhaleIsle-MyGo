package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"whaleisle/internal/dsh"
	dshapi "whaleisle/internal/dsh/api"
)

// Backend adapts the native catalog service to the pluginrpc.DshbotBackend
// seam so the assistant application layer runs unchanged when
// NativeBotsEnabled is set. Phase 6b1 scope: 1:1 bot catalog reads and
// writes, sections/contacts/visibility, memory get/edit/search, session
// open/create. Deferred phases return ErrNativeDeferred: A2A inbox drain,
// task and objective control, routine writes and runtime (6c), room writes
// and runtime (6d), memory review runtime. Read-only views over
// catalog-carried data (task and routine listings) are served natively.
type Backend struct {
	svc *Service
	// HostClient resolves the current Host connection for session lifecycle
	// operations; nil means the Host is offline and lifecycle writes fail.
	HostClient func() *dsh.Client
	// ResolveWorkspace maps a workspace id to its absolute path.
	ResolveWorkspace WorkspaceResolver
	// MemoryHome is the DSH_HOME root (dshbot-memory/ lives beneath it).
	MemoryHome func() string
	// MemoryLimits overrides the per-track caps; nil uses the plugin defaults
	// (memory.js DEFAULT_BOT_MEMORY_LIMIT 8000 / DEFAULT_USER_MEMORY_LIMIT
	// 4000).
	MemoryLimits map[string]int
	// agentStatus mirrors bridge-forwarded agent/status (in-memory only).
	agentStatus agentStatusMirror
	// Captain is the plan gate's work-item store (Captain Phase 5); nil
	// until the app layer attaches it — plan actions degrade to a precise
	// error rather than executing unapproved work.
	Captain CaptainPlanStore
}

// ErrNativeDeferred marks the phase boundary: the surface exists but its
// runtime lands in 6b2/6c/6d.
var ErrNativeDeferred = errors.New("bots: not yet available in the native backend")

func deferred(what string) error {
	return wrapSentinel(ErrNativeDeferred, "%s", what)
}

// NewBackend binds the service to its host-side dependencies.
func NewBackend(svc *Service) *Backend {
	return &Backend{svc: svc}
}

// Service exposes the underlying native service for activation wiring.
func (b *Backend) Service() *Service { return b.svc }

func (b *Backend) hostClient() (*dsh.Client, error) {
	if b.HostClient == nil {
		return nil, errors.New("Host is unavailable")
	}
	client := b.HostClient()
	if client == nil {
		return nil, errors.New("Host is unavailable")
	}
	return client, nil
}

func (b *Backend) memoryHome() (string, error) {
	if b.MemoryHome == nil {
		return "", errors.New("DSH_HOME is not set")
	}
	home := strings.TrimSpace(b.MemoryHome())
	if home == "" {
		return "", errors.New("DSH_HOME is not set")
	}
	return home, nil
}

func (b *Backend) memoryLimits() map[string]int {
	if b.MemoryLimits != nil {
		return b.MemoryLimits
	}
	return map[string]int{"bot": DefaultBotMemoryLimit, "user": DefaultUserMemoryLimit}
}

// rawProfile renders one item in the plugin's exact wire shape
// (profile-ops.js normalizeBotDraft result): the complete key set with
// defaults, never the native optimistic revision (an in-process detail the
// wire contract does not carry).
func rawProfile(item *Item) map[string]json.RawMessage {
	out := map[string]any{
		"id":                 item.ID,
		"kind":               item.Kind,
		"sessionId":          item.SessionID,
		"name":               item.Name,
		"title":              item.Title,
		"sectionId":          item.SectionID,
		"description":        item.Description,
		"avatar":             item.Avatar,
		"workspaceId":        item.WorkspaceID,
		"model":              item.Model,
		"pinned":             item.Pinned,
		"hidden":             item.Hidden,
		"pinOrder":           item.PinOrder,
		"allowedSenderIds":   stringsSlice(item.AllowedSenderIDs),
		"memberBotIds":       stringsSlice(item.MemberBotIDs),
		"objective":          item.Objective,
		"objectiveMaxRounds": item.ObjectiveMaxRounds,
		"memoryReview":       item.MemoryReview,
		"notify":             item.Notify,
		"capabilities":       item.Capabilities,
		"maxRounds":          item.MaxRounds,
		"maxSpeaks":          item.MaxSpeaks,
		"inbox":              item.Inbox,
		"readInitialized":    item.ReadInitialized,
		"lastSeenSeq":        item.LastSeenSeq,
		"createdAt":          item.CreatedAt,
		"updatedAt":          item.UpdatedAt,
	}
	if item.Inbox == nil {
		out["inbox"] = []InboxMail{}
	}
	if item.Holds != nil {
		out["holds"] = item.Holds
	}
	if item.HoldCheckpoint.Version != 0 || len(item.HoldCheckpoint.Holds) != 0 || item.HoldCheckpoint.ProcessedThroughSeq != 0 {
		out["holdCheckpoint"] = item.HoldCheckpoint
	}
	profile := make(map[string]json.RawMessage, len(out))
	for key, value := range out {
		encoded, err := json.Marshal(value)
		if err != nil {
			continue
		}
		profile[key] = encoded
	}
	return profile
}

func stringsSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// sameProfileJSON compares two raw JSON values semantically (the wire layer's
// sameCapabilityJSON rule): object key order must not matter.
func sameProfileJSON(a, b json.RawMessage) bool {
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return string(a) == string(b)
	}
	return deepEqualJSON(av, bv)
}

func deepEqualJSON(a, b any) bool {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for key, value := range av {
			other, ok := bv[key]
			if !ok || !deepEqualJSON(value, other) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !deepEqualJSON(av[i], bv[i]) {
				return false
			}
		}
		return true
	default:
		return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
	}
}

// assertProfileCurrent is the per-item optimistic concurrency check replacing
// the plugin's whole-catalog CAS (phase 6a decision: optimistic expected
// revision per item, same pattern as captain items). The item must still
// equal exactly what the caller reviewed; any write to it — any field, or
// only updatedAt — fails the comparison.
func assertProfileCurrent(expected map[string]json.RawMessage, current *Item) error {
	now := rawProfile(current)
	if len(expected) != len(now) {
		return wrapSentinel(ErrRevisionConflict, "catalog changed since the review; refresh and retry")
	}
	for key, before := range expected {
		after, ok := now[key]
		if !ok || !sameProfileJSON(before, after) {
			return wrapSentinel(ErrRevisionConflict, "catalog changed since the review; refresh and retry")
		}
	}
	return nil
}

func catalogItemOf(item *Item) dshapi.DshbotCatalogItem {
	notify := item.Notify
	return dshapi.DshbotCatalogItem{
		ReadInitialized: item.ReadInitialized,
		LastSeenSeq:     item.LastSeenSeq,
		Notify:          &notify,
		ID:              item.ID,
		Kind:            item.Kind,
		SessionID:       item.SessionID,
		WorkspaceID:     item.WorkspaceID,
		Name:            item.Name,
		Title:           item.Title,
		Hidden:          item.Hidden,
		Pinned:          item.Pinned,
		MemberBotIDs:    append([]string(nil), item.MemberBotIDs...),
	}
}

func (b *Backend) revision() int {
	return int(b.svc.Version())
}

func (b *Backend) findItem(id string) (*Item, error) {
	item, ok := b.svc.Item(id)
	if !ok {
		return nil, wrapSentinel(ErrNotFound, "bot %s", id)
	}
	cp := item
	return &cp, nil
}

func marshalJSON(value any) (json.RawMessage, error) {
	out, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

// ---- reads -----------------------------------------------------------------

// Describe renders the plugin-compatible describe result.
func (b *Backend) Describe() dshapi.DshbotDescribeResult {
	return dshapi.DshbotDescribeResult{View: b.svc.SettingsView()}
}

func (b *Backend) DshbotDescribe(ctx context.Context) (json.RawMessage, error) {
	return marshalJSON(b.Describe())
}

func (b *Backend) DshbotDescribeBot(ctx context.Context, botID string) (json.RawMessage, error) {
	return marshalJSON(b.Describe())
}

func (b *Backend) DshbotDescribeTyped(ctx context.Context, botID string) (dshapi.DshbotDescribeResult, error) {
	return b.Describe(), nil
}

func (b *Backend) DshbotCatalog(ctx context.Context) (json.RawMessage, error) {
	return marshalJSON(b.svc.SettingsView())
}

// botCatalog renders the full item rows (wire profile maps included) the
// profile editors validate against.
func (b *Backend) botCatalog() dshapi.DshbotBotCatalog {
	items := b.svc.Items()
	out := dshapi.DshbotBotCatalog{Revision: b.revision(), Items: make([]dshapi.DshbotBotItem, 0, len(items))}
	for i := range items {
		if items[i].Kind != "bot" {
			continue
		}
		out.Items = append(out.Items, dshapi.DshbotBotItem{
			DshbotCatalogItem: catalogItemOf(&items[i]),
			Profile:           rawProfile(&items[i]),
		})
	}
	return out
}

func (b *Backend) DshbotBotCatalog(ctx context.Context) (dshapi.DshbotBotCatalog, error) {
	return b.botCatalog(), nil
}

func (b *Backend) roomCatalog() dshapi.DshbotRoomCatalog {
	items := b.svc.Items()
	out := dshapi.DshbotRoomCatalog{Revision: b.revision()}
	for i := range items {
		out.Items = append(out.Items, dshapi.DshbotRoomItem{
			DshbotCatalogItem: catalogItemOf(&items[i]),
			Description:       items[i].Description,
			MaxRounds:         items[i].MaxRounds,
			MaxSpeaks:         items[i].MaxSpeaks,
		})
	}
	return out
}

func (b *Backend) DshbotRoomCatalog(ctx context.Context) (dshapi.DshbotRoomCatalog, error) {
	return b.roomCatalog(), nil
}

func (b *Backend) contactCatalog() dshapi.DshbotContactCatalog {
	items := b.svc.Items()
	out := dshapi.DshbotContactCatalog{}
	out.Revision = b.revision()
	for i := range items {
		out.Items = append(out.Items, dshapi.DshbotBotItem{
			DshbotCatalogItem: catalogItemOf(&items[i]),
			Profile:           rawProfile(&items[i]),
		})
	}
	for _, section := range b.svc.Sections() {
		out.Sections = append(out.Sections, dshapi.DshbotContactSection{
			ID: section.ID, Name: section.Name, CreatedAt: section.CreatedAt, UpdatedAt: section.UpdatedAt,
		})
	}
	return out
}

func (b *Backend) DshbotContacts(ctx context.Context) (dshapi.DshbotContactCatalog, error) {
	return b.contactCatalog(), nil
}

// capabilityStatus renders one bot's profile editor snapshot. The capability
// catalog (the live tool/skill/mcp inventory) is Host-runtime evidence the
// native owner cannot compute in-process; it stays empty in 6b1 — the policy
// data itself round-trips regardless.
func (b *Backend) capabilityStatus(item *Item) dshapi.DshbotCapabilityStatus {
	peers := []string{}
	for _, other := range b.svc.Items() {
		if other.Kind == "bot" && other.ID != item.ID && !other.Hidden {
			peers = append(peers, other.ID)
		}
	}
	sort.Strings(peers)
	policies := dshapi.DshbotCapabilityPolicies{
		"tools":  {Mode: item.Capabilities.Tools.Mode, Names: append([]string(nil), item.Capabilities.Tools.Names...)},
		"skills": {Mode: item.Capabilities.Skills.Mode, Names: append([]string(nil), item.Capabilities.Skills.Names...)},
		"mcp":    {Mode: item.Capabilities.MCP.Mode, Names: append([]string(nil), item.Capabilities.MCP.Names...)},
	}
	return dshapi.DshbotCapabilityStatus{
		Bot:      catalogItemOf(item),
		Revision: b.revision(),
		Profile:  rawProfile(item),
		Policies: policies,
		PeerIDs:  peers,
	}
}

func (b *Backend) DshbotCapabilities(ctx context.Context, id string) (dshapi.DshbotCapabilityStatus, error) {
	item, err := b.findItem(id)
	if err != nil {
		return dshapi.DshbotCapabilityStatus{}, err
	}
	return b.capabilityStatus(item), nil
}

func (b *Backend) DshbotSenderPolicy(ctx context.Context, id string) (dshapi.DshbotSenderPolicyStatus, error) {
	item, err := b.findItem(id)
	if err != nil {
		return dshapi.DshbotSenderPolicyStatus{}, err
	}
	status := dshapi.DshbotSenderPolicyStatus{DshbotCapabilityStatus: b.capabilityStatus(item)}
	rooms := map[string]bool{}
	for _, other := range b.svc.Items() {
		if other.Kind == "bot" && other.ID != item.ID {
			status.Peers = append(status.Peers, catalogItemOf(&other))
		}
		if other.Kind == "room" {
			member := map[string]bool{}
			for _, id := range other.MemberBotIDs {
				member[id] = true
			}
			if member[item.ID] {
				for id := range member {
					if id != item.ID {
						rooms[id] = true
					}
				}
			}
		}
	}
	for id := range rooms {
		status.SharedRoomPeerIDs = append(status.SharedRoomPeerIDs, id)
	}
	sort.Strings(status.SharedRoomPeerIDs)
	return status, nil
}

// ---- catalog write helpers ---------------------------------------------------

// profileInputOf rebuilds the normalizeBotDraft input from the current item
// with the caller's field replacements applied. Non-pointer fields mirror the
// current values so SaveProfile's always-overwrite semantics keep them
// unchanged; pointer fields follow the Object.hasOwn rules of the plugin.
func profileInputOf(current *Item) ProfileInput {
	title := current.Title
	objective := current.Objective
	memoryReview := current.MemoryReview
	notify := current.Notify
	return ProfileInput{
		ID:                 current.ID,
		Kind:               current.Kind,
		Name:               current.Name,
		Title:              &title,
		Description:        current.Description,
		Avatar:             &current.Avatar,
		WorkspaceID:        current.WorkspaceID,
		Model:              current.Model,
		Capabilities:       current.Capabilities,
		MemberBotIDs:       append([]string(nil), current.MemberBotIDs...),
		AllowedSenderIDs:   append([]string(nil), current.AllowedSenderIDs...),
		MaxRounds:          current.MaxRounds,
		MaxSpeaks:          current.MaxSpeaks,
		Objective:          &objective,
		ObjectiveMaxRounds: current.ObjectiveMaxRounds,
		MemoryReview:       &memoryReview,
		Notify:             &notify,
		SectionID:          current.SectionID,
	}
}

// saveProfileFields is the native equivalent of the plugin's bot/update: the
// reviewed item must be unchanged, the replacement is validated and journaled
// atomically, and the receipt is the resulting truth. mutate applies the
// caller's field changes to the input before validation.
func (b *Backend) saveProfileFields(expected dshapi.DshbotCapabilityStatus, mutate func(input *ProfileInput)) (dshapi.DshbotCapabilityReceipt, error) {
	item, err := b.findItem(expected.Bot.ID)
	if err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	if err := assertProfileCurrent(expected.Profile, item); err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	input := profileInputOf(item)
	mutate(&input)
	saved, err := b.svc.SaveProfile(input, item.Revision)
	if err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	return dshapi.DshbotCapabilityReceipt{
		Status:    b.capabilityStatus(&saved),
		Attempted: true,
	}, nil
}

func (b *Backend) DshbotSaveAvatar(ctx context.Context, cmd dshapi.DshbotAvatarCommand) (dshapi.DshbotCapabilityReceipt, error) {
	return b.saveProfileFields(cmd.Expected, func(input *ProfileInput) {
		avatar := Avatar(cmd.Values)
		input.Avatar = &avatar
	})
}

func (b *Backend) DshbotSaveNotify(ctx context.Context, cmd dshapi.DshbotNotifyCommand) (dshapi.DshbotCapabilityReceipt, error) {
	return b.saveProfileFields(cmd.Expected, func(input *ProfileInput) {
		enabled := cmd.Enabled
		input.Notify = &enabled
	})
}

func (b *Backend) DshbotSaveMemoryReview(ctx context.Context, cmd dshapi.DshbotMemoryReviewCommand) (dshapi.DshbotCapabilityReceipt, error) {
	return b.saveProfileFields(cmd.Expected, func(input *ProfileInput) {
		enabled := cmd.Enabled
		input.MemoryReview = &enabled
	})
}

func (b *Backend) DshbotSaveCapabilities(ctx context.Context, cmd dshapi.DshbotCapabilityCommand) (dshapi.DshbotCapabilityReceipt, error) {
	return b.saveProfileFields(cmd.Expected, func(input *ProfileInput) {
		input.Capabilities = Capabilities{
			Tools:  CapabilityGroup{Mode: cmd.Desired["tools"].Mode, Names: append([]string(nil), cmd.Desired["tools"].Names...)},
			Skills: CapabilityGroup{Mode: cmd.Desired["skills"].Mode, Names: append([]string(nil), cmd.Desired["skills"].Names...)},
			MCP:    CapabilityGroup{Mode: cmd.Desired["mcp"].Mode, Names: append([]string(nil), cmd.Desired["mcp"].Names...)},
		}
	})
}

func (b *Backend) DshbotSaveSenderPolicy(ctx context.Context, cmd dshapi.DshbotSenderPolicyCommand) (dshapi.DshbotCapabilityReceipt, error) {
	return b.saveProfileFields(cmd.Expected.DshbotCapabilityStatus, func(input *ProfileInput) {
		input.AllowedSenderIDs = append([]string(nil), cmd.Values.IDs...)
	})
}

func (b *Backend) DshbotSaveTextProfile(ctx context.Context, cmd dshapi.DshbotTextProfileCommand) (dshapi.DshbotCapabilityReceipt, error) {
	return b.saveProfileFields(cmd.Expected, func(input *ProfileInput) {
		input.Name = cmd.Values.Name
		title := cmd.Values.Title
		input.Title = &title
		input.Description = cmd.Values.Description
	})
}

func (b *Backend) DshbotSaveObjectiveConfig(ctx context.Context, cmd dshapi.DshbotObjectiveConfigCommand) (dshapi.DshbotCapabilityReceipt, error) {
	return b.saveProfileFields(cmd.Expected, func(input *ProfileInput) {
		objective := cmd.Desired.Objective
		input.Objective = &objective
		input.ObjectiveMaxRounds = cmd.Desired.MaxRounds
	})
}

// DshbotSaveRoute ports the workspace-change rules of the plugin's update
// flow (profile-ops.js:661-718): a workspace change is refused when the
// session carries conversation history, mints a fresh session identity and
// re-binds it through the Host lifecycle; the old session's presentation is
// released best-effort. Model-only edits stay on the same session.
func (b *Backend) DshbotSaveRoute(ctx context.Context, cmd dshapi.DshbotRouteCommand) (dshapi.DshbotCapabilityReceipt, error) {
	expected := cmd.Expected.DshbotCapabilityStatus
	item, err := b.findItem(expected.Bot.ID)
	if err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	if err := assertProfileCurrent(expected.Profile, item); err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	workspaceChanged := strings.TrimSpace(cmd.Values.WorkspaceID) != strings.TrimSpace(item.WorkspaceID)
	if !workspaceChanged {
		return b.saveProfileFields(expected, func(input *ProfileInput) {
			input.Model = Model{
				Provider:        cmd.Values.Model.Provider,
				Model:           cmd.Values.Model.Model,
				ReasoningEffort: cmd.Values.Model.ReasoningEffort,
			}
			input.WorkspaceID = cmd.Values.WorkspaceID
		})
	}

	// Workspace move (profile-ops.js:661-718): conversation history blocks
	// the move; otherwise a fresh session identity is minted atomically with
	// the write and re-bound through the Host lifecycle, and the old
	// session's presentation is released best-effort.
	client, err := b.hostClient()
	if err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	hasHistory, err := sessionHasUserMessages(ctx, client, item.SessionID)
	if err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	if hasHistory {
		return dshapi.DshbotCapabilityReceipt{}, errors.New("A Bot with conversation history cannot change workspace. Duplicate it instead.")
	}
	oldSession := item.SessionID
	input := profileInputOf(item)
	input.Model = Model{
		Provider:        cmd.Values.Model.Provider,
		Model:           cmd.Values.Model.Model,
		ReasoningEffort: cmd.Values.Model.ReasoningEffort,
	}
	input.WorkspaceID = cmd.Values.WorkspaceID
	input.SessionID = "session-" + newID()
	saved, err := b.svc.SaveProfile(input, item.Revision)
	if err != nil {
		return dshapi.DshbotCapabilityReceipt{}, err
	}
	warnings := []string{}
	if _, err := EnsureProfileSession(ctx, client, &saved, cmd.Expected.Options.ScratchCwd, b.ResolveWorkspace); err != nil {
		warnings = append(warnings, fmt.Sprintf("Bot profile was saved, but the new Session could not be created: %v", err)) // detail-ok: partial-success operation warning detail, never view state
	}
	if err := ClearManagedPresentation(ctx, client, oldSession); err != nil {
		warnings = append(warnings, fmt.Sprintf("The old Session remains visible until cleanup succeeds: %v", err)) // detail-ok: partial-success operation warning detail, never view state
	}
	if err := RenameManagedSession(ctx, client, &saved); err != nil {
		warnings = append(warnings, fmt.Sprintf("Bot profile was saved, but the Session title could not be renamed: %v", err)) // detail-ok: partial-success operation warning detail, never view state
	}
	return dshapi.DshbotCapabilityReceipt{
		Status:    b.capabilityStatus(&saved),
		Warnings:  warnings,
		Attempted: true,
	}, nil
}
