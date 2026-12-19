package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// Host session lifecycle for catalog-owned bots, ported from
// vendor/dshbot/lib/profile-ops.js (createRequest/ensureProfileSession,
// open/update flows) and session-hygiene.js. The rules that matter:
//
//   - The session id is chosen by the catalog and fixed: create passes it
//     explicitly and a Host that cannot honor identity fails the write.
//   - Rebinding to an existing session validates the working directory
//     (profile-ops.js:436-437) — a session whose cwd does not match the
//     workspace path or scratch cwd is never silently adopted.
//   - Presentation owner keeps the plugin's exact prefixes
//     (session-hygiene.js:4-6) so every UI surface keyed on them is
//     unchanged: bots "dshbot:<id>", rooms "dshbot:room:<id>", composer
//     "managed".
//   - A workspace-bound create passes workspaceId and lets the Host attach;
//     workspace.attachSession for pre-existing sessions has no wire RPC, so
//     the rebind path relies on the membership the original creation made —
//     mismatching memberships surface through the cwd validation instead.
//   - Titles are renamed only when a profile update changes the display
//     name, exactly like the plugin's update flow (profile-ops.js:700-705);
//     creation relies on the presentation title.

// PresentationOwner prefixes (session-hygiene.js:5-6). Keep byte-identical:
// sidebar and panel surfaces key on them.
const (
	PresentationOwnerBotPrefix  = "dshbot:"
	PresentationOwnerRoomPrefix = "dshbot:room:"
	presentationComposerManaged = "managed"
)

// ManagedPresentation is the presentation record for one catalog item
// (session-hygiene.js:64-71 managedPresentationForItem).
func ManagedPresentation(item *Item) api.SessionListValueItemsItemProjectionsValuesSessionListMetadataPresentation {
	owner := PresentationOwnerBotPrefix
	if item.Kind == "room" {
		owner = PresentationOwnerRoomPrefix
	}
	composer := presentationComposerManaged
	return api.SessionListValueItemsItemProjectionsValuesSessionListMetadataPresentation{
		Owner:    owner + item.ID,
		Title:    BotDisplayName(item, "Bot"),
		Composer: &composer,
	}
}

// SessionOwnerIsPluginOwned reports whether one presentation owner string
// belongs to a catalog-managed session (any bot, room or group member
// prefix). Group member sessions (dshbot-group:) are owned by the room
// runtime of phase 6d; the native owner never creates them but must never
// treat them as unrelated either.
func SessionOwnerIsPluginOwned(owner string) bool {
	owner = strings.TrimSpace(owner)
	return strings.HasPrefix(owner, PresentationOwnerBotPrefix) ||
		strings.HasPrefix(owner, PresentationOwnerRoomPrefix) ||
		strings.HasPrefix(owner, "dshbot-group:")
}

// WorkspaceResolver resolves a workspace id to its absolute path. The app
// layer binds it to the session store's workspace memberships.
type WorkspaceResolver func(workspaceID string) (string, bool)

// EnsureProfileSession creates or revalidates the canonical home session of
// one catalog item (profile-ops.js:422-453). scratchCwd is required exactly
// when the item is not workspace-bound, mirroring createRequest's
// `cwd: string(input.scratchCwd, …, true)` for the scratch case.
func EnsureProfileSession(ctx context.Context, client *dsh.Client, item *Item, scratchCwd string, resolve WorkspaceResolver) (created bool, err error) {
	if client == nil {
		return false, errors.New("Host is unavailable")
	}
	if item == nil || strings.TrimSpace(item.SessionID) == "" {
		return false, errors.New("bot session identity is required")
	}
	sessionID := item.SessionID
	cwd := ""
	workspaceID := strings.TrimSpace(item.WorkspaceID)
	if workspaceID != "" {
		if resolve == nil {
			return false, fmt.Errorf("Workspace is unavailable: %s", workspaceID)
		}
		path, ok := resolve(workspaceID)
		if !ok || strings.TrimSpace(path) == "" {
			return false, fmt.Errorf("Workspace is unavailable: %s", workspaceID)
		}
		cwd = path
	} else {
		cwd = strings.TrimSpace(scratchCwd)
		if cwd == "" {
			return false, errors.New("scratch directory is required")
		}
	}

	// planStableSession (session-hygiene.js:228-235): the lookup decides
	// open vs create-exact; a lookup failure never starts a replacement.
	var list api.SessionListValue
	if err := client.Call(ctx, "session/list", map[string]any{"request": map[string]any{}}, &list); err != nil {
		return false, fmt.Errorf("could not check the managed Session registry; not starting a replacement Session: %w", err)
	}
	var existing *api.SessionListValueItemsItem
	for i := range list.Items {
		if list.Items[i].SessionId == sessionID {
			existing = &list.Items[i]
			break
		}
	}
	presentation := ManagedPresentation(item)
	if existing == nil {
		request := api.SessionCreateRequest{
			SessionId:    &sessionID,
			Presentation: &api.SessionCreateRequestPresentation{Owner: presentation.Owner, Title: presentation.Title, Composer: presentation.Composer},
		}
		// Rooms run the orchestrator preset (profile-ops.js:292 createRequest).
		if item.Kind == "room" {
			preset := "dshbot-room"
			request.AgentPreset = &preset
		}
		if workspaceID != "" {
			request.WorkspaceId = &workspaceID
		} else {
			request.Cwd = &cwd
		}
		var value api.SessionCreateValue
		if err := client.Call(ctx, "session/create", map[string]any{"request": request}, &value); err != nil {
			return false, err
		}
		if value.SessionId != sessionID {
			return false, fmt.Errorf("managed Session creation changed identity from %s to %s", sessionID, value.SessionId)
		}
		return true, nil
	}

	// Rebind validation (profile-ops.js:436-437): the existing session must
	// sit in the same working directory the profile resolves to.
	if existing.Cwd != nil && strings.TrimSpace(*existing.Cwd) != "" && strings.TrimSpace(*existing.Cwd) != cwd {
		return false, fmt.Errorf("Session %q belongs to %q, not %q", sessionID, strings.TrimSpace(*existing.Cwd), cwd)
	}
	// Preset rebind validation (profile-ops.js:438-442): a room session must
	// run the orchestrator preset; the projection is authoritative when the
	// Host reports it.
	if item.Kind == "room" && existing.Projections != nil && existing.Projections.Values.AgentPreset != nil {
		if *existing.Projections.Values.AgentPreset != "dshbot-room" {
			return false, fmt.Errorf("Session %q does not run agent preset %q", sessionID, "dshbot-room")
		}
	}
	var out api.SessionPresentationValue
	req := api.SessionPresentationRequest{SessionId: sessionID, Presentation: presentation}
	if err := client.Call(ctx, "session/setPresentation", map[string]any{"request": req}, &out); err != nil {
		return false, err
	}
	return false, nil
}

// RenameManagedSession applies the display-name title after a profile update
// (profile-ops.js:700-705). A failure is a warning upstream, never fatal.
func RenameManagedSession(ctx context.Context, client *dsh.Client, item *Item) error {
	if client == nil {
		return errors.New("Host is unavailable")
	}
	var out api.SessionRenameValue
	req := api.SessionRenameRequest{SessionId: item.SessionID, Title: BotDisplayName(item, "Bot")}
	return client.Call(ctx, "session/rename", map[string]any{"request": req}, &out)
}

// SetManagedPresentation re-asserts the presentation of one item's session,
// used by the update flow before the catalog write (profile-ops.js:677).
func SetManagedPresentation(ctx context.Context, client *dsh.Client, item *Item) error {
	if client == nil {
		return errors.New("Host is unavailable")
	}
	var out api.SessionPresentationValue
	req := api.SessionPresentationRequest{SessionId: item.SessionID, Presentation: ManagedPresentation(item)}
	return client.Call(ctx, "session/setPresentation", map[string]any{"request": req}, &out)
}

// ClearManagedPresentation releases a session back to the unmanaged surface
// (profile-ops.js:706 — the old session of a workspace-changed bot).
func ClearManagedPresentation(ctx context.Context, client *dsh.Client, sessionID string) error {
	if client == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	var out api.SessionPresentationValue
	req := map[string]any{"sessionId": sessionID, "presentation": nil}
	return client.Call(ctx, "session/setPresentation", map[string]any{"request": req}, &out)
}

// HygieneReport summarizes one startup reconciliation pass.
type HygieneReport struct {
	Applied, Unchanged, Failed int
	LookupUnavailable          bool
}

// ReconcileManagedSessions is the startup hygiene pass (session-hygiene.js
// bootstrapSessionHygiene reconcile): every live catalog item's session
// carries its managed presentation. Rows the Host cannot list fail the pass
// without touching anything (lookup-unavailable is fail-safe, never a
// replacement). Only owner/title/composer mismatches are corrected; sessions
// owned by deleted items are left to their deletion flow.
func ReconcileManagedSessions(ctx context.Context, client *dsh.Client, items []Item) HygieneReport {
	var report HygieneReport
	if client == nil {
		report.LookupUnavailable = true
		return report
	}
	var list api.SessionListValue
	if err := client.Call(ctx, "session/list", map[string]any{"request": map[string]any{"includeHidden": true}}, &list); err != nil {
		report.LookupUnavailable = true
		return report
	}
	rows := map[string]api.SessionListValueItemsItem{}
	for _, row := range list.Items {
		rows[row.SessionId] = row
	}
	for i := range items {
		item := &items[i]
		if strings.TrimSpace(item.SessionID) == "" {
			continue
		}
		row, ok := rows[item.SessionID]
		if !ok {
			continue
		}
		want := ManagedPresentation(item)
		have := presentationOfRow(row)
		if have.Owner == want.Owner && strings.TrimSpace(have.Title) == strings.TrimSpace(want.Title) && strPtr(have.Composer) == strPtr(want.Composer) {
			report.Unchanged++
			continue
		}
		var out api.SessionPresentationValue
		req := api.SessionPresentationRequest{SessionId: item.SessionID, Presentation: want}
		if err := client.Call(ctx, "session/setPresentation", map[string]any{"request": req}, &out); err != nil {
			report.Failed++
			continue
		}
		report.Applied++
	}
	return report
}

func presentationOfRow(row api.SessionListValueItemsItem) api.SessionListValueItemsItemProjectionsValuesSessionListMetadataPresentation {
	if row.Projections != nil && row.Projections.Values.SessionListMetadata != nil && row.Projections.Values.SessionListMetadata.Presentation != nil {
		return *row.Projections.Values.SessionListMetadata.Presentation
	}
	return api.SessionListValueItemsItemProjectionsValuesSessionListMetadataPresentation{}
}

func strPtr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// sessionHasUserMessages reports whether the session carries any user/message
// event — the conversation-history evidence of profile-ops.js:666. It reads
// the opening snapshot of a follow stream, the same read-only channel the
// captain worker uses; a lookup failure is fatal to the caller, never a
// silent pass.
func sessionHasUserMessages(ctx context.Context, client *dsh.Client, sessionID string) (bool, error) {
	if strings.TrimSpace(sessionID) == "" {
		return false, nil
	}
	mux := &dsh.Mux{Endpoint: client.Endpoint, HTTP: client.HTTP}
	defer mux.Close()
	if err := mux.Dial(ctx); err != nil {
		return false, err
	}
	address, _ := json.Marshal(map[string]string{"kind": "session", "sessionId": sessionID})
	maxMessages := float64(500)
	stream, err := mux.Open(ctx, "session/follow", map[string]any{"args": map[string]any{"request": map[string]any{"address": json.RawMessage(address), "maxMessages": maxMessages}}})
	if err != nil {
		return false, err
	}
	defer stream.Cancel()
	raw, err := stream.Recv(ctx)
	if err != nil {
		return false, err
	}
	var snapshot struct {
		Type    string `json:"type"`
		Records []struct {
			Type  string          `json:"type"`
			Event json.RawMessage `json:"event"`
		} `json:"records"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.Type != "snapshot" {
		return false, fmt.Errorf("session history did not return an opening snapshot")
	}
	for _, record := range snapshot.Records {
		if record.Type != "event" {
			continue
		}
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(record.Event, &head) == nil && head.Type == "user/message" {
			return true, nil
		}
	}
	return false, nil
}

// memberCwd resolves a member bot's canonical home-session cwd through the
// Host wire (group-member-runtime.js resolveGroupMemberCwd). Empty means
// unavailable — the caller reports the plugin's error text.
func (b *Backend) memberCwd(ctx context.Context, botID string) string {
	client, err := b.hostClient()
	if err != nil {
		return ""
	}
	item, ok := b.svc.Item(botID)
	if !ok || item.SessionID == "" {
		return ""
	}
	var list api.SessionListValue
	if err := client.Call(ctx, "session/list", map[string]any{"request": map[string]any{}}, &list); err != nil {
		return ""
	}
	for i := range list.Items {
		if list.Items[i].SessionId == item.SessionID {
			if list.Items[i].Cwd != nil {
				return strings.TrimSpace(*list.Items[i].Cwd)
			}
			return ""
		}
	}
	return ""
}
