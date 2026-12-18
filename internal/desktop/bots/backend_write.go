package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"whaleisle/internal/desktop/pluginrpc"
	dshapi "whaleisle/internal/dsh/api"
)

// Catalog write paths of the native backend. Ordering deviation from the
// plugin, deliberate: the journal write lands before Host-side presentation
// cleanup, so a failed write leaves nothing half-done (the plugin writes
// after the cleanup and needs a presentation rollback instead). The end
// state of a successful operation is identical.

// DshbotCreateBot ports the plugin's create flow (profile-ops.js:598-630):
// validate + journal the item, then create the canonical session; a session
// failure rolls the catalog entry back out.
func (b *Backend) DshbotCreateBot(ctx context.Context, cmd dshapi.DshbotBotCreateCommand) (dshapi.DshbotBotCreateResult, error) {
	input := ProfileInput{
		ID:           cmd.ID,
		Kind:         "bot",
		Name:         cmd.Draft.Name,
		Description:  cmd.Draft.Description,
		WorkspaceID:  cmd.Draft.WorkspaceID,
		SessionID:    cmd.SessionID,
		Model:        Model{Provider: cmd.Draft.Provider, Model: cmd.Draft.Model, ReasoningEffort: cmd.Draft.ReasoningEffort},
		Avatar:       &Avatar{Kind: "blob", Shape: "circle", Color: "blue"},
		MemoryReview: &cmd.Draft.MemoryReview,
		Notify:       &cmd.Draft.Notify,
	}
	title := cmd.Draft.Title
	input.Title = &title
	saved, err := b.svc.SaveProfile(input, 0)
	if err != nil {
		return dshapi.DshbotBotCreateResult{}, err
	}
	client, err := b.hostClient()
	if err == nil {
		_, err = EnsureProfileSession(ctx, client, &saved, cmd.Draft.ScratchCwd, b.ResolveWorkspace)
	}
	if err != nil {
		// Rollback (profile-ops.js:614-628): the creation is not half-owned.
		_ = b.svc.DeleteBot(saved.ID)
		return dshapi.DshbotBotCreateResult{}, err
	}
	item, _ := b.svc.Item(saved.ID)
	return dshapi.DshbotBotCreateResult{
		Attempted: true,
		Catalog:   b.botCatalog(),
		Item:      dshapi.DshbotBotItem{DshbotCatalogItem: catalogItemOf(&item), Profile: rawProfile(&item)},
	}, nil
}

// DshbotDuplicateBot ports profile-ops.js:721-747: fresh identities, memory
// copy best-effort with a warning.
func (b *Backend) DshbotDuplicateBot(ctx context.Context, cmd dshapi.DshbotBotDuplicateCommand) (dshapi.DshbotBotDuplicateResult, error) {
	source, err := b.findItem(cmd.SourceID)
	if err != nil {
		return dshapi.DshbotBotDuplicateResult{}, err
	}
	dup, err := b.svc.DuplicateBot(cmd.SourceID, cmd.Name)
	if err != nil {
		return dshapi.DshbotBotDuplicateResult{}, err
	}
	client, err := b.hostClient()
	if err == nil {
		_, err = EnsureProfileSession(ctx, client, &dup, cmd.ScratchCwd, b.ResolveWorkspace)
	}
	if err != nil {
		_ = b.svc.DeleteBot(dup.ID)
		return dshapi.DshbotBotDuplicateResult{}, err
	}
	warnings := []string{}
	if source.Kind != "room" {
		if home, herr := b.memoryHome(); herr == nil {
			tracks, rerr := b.svc.ReadMemory(home, source.ID)
			if rerr == nil {
				for _, track := range []string{"bot", "user"} {
					state := tracks[track]
					if strings.TrimSpace(state.Text) == "" {
						continue
					}
					if _, werr := b.svc.WriteMemoryTrack(home, dup.ID, track, state.Text, "", b.memoryLimits()); werr != nil {
						warnings = append(warnings, fmt.Sprintf("Bot was duplicated, but memory copy failed: %v", werr)) // detail-ok: partial-success operation warning detail
						break
					}
				}
			}
		}
	}
	item, _ := b.svc.Item(dup.ID)
	return dshapi.DshbotBotDuplicateResult{
		Attempted: true,
		Catalog:   b.botCatalog(),
		Item:      dshapi.DshbotBotItem{DshbotCatalogItem: catalogItemOf(&item), Profile: rawProfile(&item)},
		Warnings:  warnings,
	}, nil
}

// DshbotBotDeletionCatalog renders the delete-review catalog: items plus the
// raw routine/task/audit rows the review UI enumerates.
func (b *Backend) deleteCatalog() dshapi.DshbotDeleteCatalog {
	out := dshapi.DshbotDeleteCatalog{Revision: b.revision()}
	for _, item := range b.svc.Items() {
		cp := item
		out.Items = append(out.Items, dshapi.DshbotBotItem{DshbotCatalogItem: catalogItemOf(&cp), Profile: rawProfile(&cp)})
	}
	encode := func(value any) map[string]json.RawMessage {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil
		}
		row := map[string]json.RawMessage{}
		if json.Unmarshal(raw, &row) != nil {
			return nil
		}
		return row
	}
	for _, routine := range b.svc.Routines() {
		if row := encode(routine); row != nil {
			out.Routines = append(out.Routines, row)
		}
	}
	for _, task := range b.svc.Tasks() {
		if row := encode(task); row != nil {
			out.Tasks = append(out.Tasks, row)
		}
	}
	for _, entry := range b.svc.Audit() {
		if row := encode(entry); row != nil {
			out.Audit = append(out.Audit, row)
		}
	}
	return out
}

func (b *Backend) DshbotBotDeletionCatalog(ctx context.Context) (dshapi.DshbotDeleteCatalog, error) {
	return b.deleteCatalog(), nil
}

func (b *Backend) DshbotBotDeletePlan(ctx context.Context, id string) (dshapi.DshbotBotDeletePlan, error) {
	preview, err := b.svc.PreviewDelete(id)
	if err != nil {
		return dshapi.DshbotBotDeletePlan{}, err
	}
	item, err := b.findItem(id)
	if err != nil {
		return dshapi.DshbotBotDeletePlan{}, err
	}
	// The wire preview carries display names and the room-removal flag
	// (profile-ops.js previewDelete): a room drops out when its membership
	// would fall to the 2-member floor or below.
	groups := make([]dshapi.DshbotDeleteGroup, 0, len(preview.Groups))
	for _, groupID := range preview.Groups {
		room, ok := b.svc.Item(groupID)
		if !ok {
			continue
		}
		cp := room
		groups = append(groups, dshapi.DshbotDeleteGroup{
			ID:      groupID,
			Name:    BotDisplayName(&cp, "Bot"),
			Removed: len(room.MemberBotIDs) <= GroupMinMembers,
		})
	}
	routines := make([]dshapi.DshbotDeleteNamed, 0, len(preview.Routines))
	for _, routineID := range preview.Routines {
		name := routineID
		for _, routine := range b.svc.Routines() {
			if routine.ID == routineID {
				name = routine.Name
				break
			}
		}
		routines = append(routines, dshapi.DshbotDeleteNamed{ID: routineID, Name: name})
	}
	tasks := make([]dshapi.DshbotDeleteTask, 0, len(preview.Tasks))
	for _, taskID := range preview.Tasks {
		status := ""
		for _, task := range b.svc.Tasks() {
			if task.ID == taskID {
				status = task.Status
				break
			}
		}
		tasks = append(tasks, dshapi.DshbotDeleteTask{ID: taskID, Status: status})
	}
	sources := make([]dshapi.DshbotDeleteNamed, 0, len(preview.Sources))
	for _, sourceID := range preview.Sources {
		name := sourceID
		if source, ok := b.svc.Item(sourceID); ok {
			cp := source
			name = BotDisplayName(&cp, "Bot")
		}
		sources = append(sources, dshapi.DshbotDeleteNamed{ID: sourceID, Name: name})
	}
	return dshapi.DshbotBotDeletePlan{
		Catalog: b.deleteCatalog(),
		Preview: dshapi.DshbotDeletePreview{
			Item: dshapi.DshbotDeleteIdentity{ID: item.ID, Name: BotDisplayName(item, "Bot"), Kind: item.Kind},
			Dependencies: dshapi.DshbotDeleteDependencies{
				Groups:   groups,
				Routines: routines,
				Tasks:    tasks,
				Sources:  sources,
			},
			Preserves: []string{"conversation-history", "memory"},
		},
		Target: dshapi.DshbotBotItem{DshbotCatalogItem: catalogItemOf(item), Profile: rawProfile(item)},
	}, nil
}

// DshbotDeleteBot ports profile-ops.js:763-812 with the ordering deviation
// noted above: journal cascade first (atomic — a failure means nothing
// happened), then best-effort presentation release and routine notepad
// removal with warnings. History and memory are always preserved.
func (b *Backend) DshbotDeleteBot(ctx context.Context, cmd dshapi.DshbotBotDeleteCommand) (dshapi.DshbotBotDeleteResult, error) {
	id := strings.TrimSpace(cmd.ConfirmedID)
	if id == "" {
		id = cmd.Plan.Preview.Item.ID
	}
	item, err := b.findItem(id)
	if err != nil {
		return dshapi.DshbotBotDeleteResult{}, err
	}
	sessionID := item.SessionID
	routineIDs := []string{}
	for _, routine := range b.svc.Routines() {
		if routine.BotID == id {
			routineIDs = append(routineIDs, routine.ID)
		}
	}
	if err := b.svc.DeleteBot(id); err != nil {
		return dshapi.DshbotBotDeleteResult{}, err
	}
	warnings := []string{}
	if client, err := b.hostClient(); err == nil {
		if err := ClearManagedPresentation(ctx, client, sessionID); err != nil {
			warnings = append(warnings, fmt.Sprintf("Could not release managed Session %s: %v", sessionID, err)) // detail-ok: partial-success operation warning detail
		}
	}
	if home, err := b.memoryHome(); err == nil {
		for _, routineID := range routineIDs {
			if err := b.svc.DeleteNotepad(home, routineID); err != nil {
				warnings = append(warnings, fmt.Sprintf("Could not remove routine notepad %s: %v", routineID, err)) // detail-ok: partial-success operation warning detail
			}
		}
	}
	return dshapi.DshbotBotDeleteResult{
		Attempted:        true,
		Removed:          id,
		Catalog:          b.deleteCatalog(),
		PreservedHistory: true,
		PreservedMemory:  true,
		Warnings:         warnings,
	}, nil
}

// DshbotOpen resolves or restores the canonical session (profile-ops.js
// open): the session id is catalog-fixed and validated after creation.
func (b *Backend) DshbotOpen(ctx context.Context, item dshapi.DshbotCatalogItem, revision int, scratchCwd string) (string, error) {
	native, err := b.findItem(item.ID)
	if err != nil {
		return "", err
	}
	if native.SessionID == "" || native.SessionID != strings.TrimSpace(item.SessionID) {
		return "", errors.New("bot canonical identity differs; refresh the roster")
	}
	client, err := b.hostClient()
	if err != nil {
		return "", err
	}
	if _, err := EnsureProfileSession(ctx, client, native, scratchCwd, b.ResolveWorkspace); err != nil {
		return "", err
	}
	return native.SessionID, nil
}

// ---- contacts / visibility / reads ------------------------------------------

// DshbotChangeContacts ports the section actions and pin ordering of the
// contacts editor (dshbot_contacts.go contactPayload): create/rename/move/
// assign/delete/restore over the section store, pin as a visibility patch
// with next pinOrder.
func (b *Backend) DshbotChangeContacts(ctx context.Context, cmd dshapi.DshbotContactCommand) (dshapi.DshbotContactResult, error) {
	var snapshot *dshapi.DshbotSectionSnapshot
	var err error
	switch cmd.Action {
	case "pin":
		maxOrder := float64(0)
		for _, item := range b.svc.Items() {
			if item.Pinned && item.PinOrder > maxOrder {
				maxOrder = item.PinOrder
			}
		}
		order := float64(0)
		if cmd.Pinned {
			order = maxOrder + 1
		}
		item, ok := b.svc.Item(cmd.ID)
		if !ok {
			return dshapi.DshbotContactResult{}, wrapSentinel(ErrNotFound, "bot %s", cmd.ID)
		}
		err = b.svc.SetVisibility([]VisibilityPatch{{ID: cmd.ID, Hidden: item.Hidden, Pinned: cmd.Pinned, PinOrder: order}})
	case "create":
		name := strings.TrimSpace(cmd.Name)
		if cmd.ID == "" || name == "" {
			return dshapi.DshbotContactResult{}, errors.New("section id and name are required")
		}
		err = b.createSectionWithID(cmd.ID, name)
	case "rename":
		err = b.svc.RenameSection(cmd.ID, strings.TrimSpace(cmd.Name))
	case "move":
		if cmd.Delta != -1 && cmd.Delta != 1 {
			return dshapi.DshbotContactResult{}, errors.New("invalid move direction")
		}
		err = b.moveSectionByDelta(cmd.ID, cmd.Delta)
	case "assign":
		err = b.svc.AssignSection(cmd.SectionID, []string{cmd.ID})
	case "delete":
		var snap SectionSnapshot
		snap, err = b.svc.DeleteSection(cmd.ID)
		if err == nil {
			snapshot = &dshapi.DshbotSectionSnapshot{
				Section:   dshapi.DshbotContactSection{ID: snap.Section.ID, Name: snap.Section.Name, CreatedAt: snap.Section.CreatedAt, UpdatedAt: snap.Section.UpdatedAt},
				Index:     snap.Index,
				MemberIDs: snap.MemberIDs,
			}
		}
	case "restore":
		if cmd.Snapshot == nil {
			return dshapi.DshbotContactResult{}, errors.New("no section snapshot")
		}
		err = b.svc.RestoreSection(SectionSnapshot{
			Section:   Section{ID: cmd.Snapshot.Section.ID, Name: cmd.Snapshot.Section.Name, CreatedAt: cmd.Snapshot.Section.CreatedAt, UpdatedAt: cmd.Snapshot.Section.UpdatedAt},
			Index:     cmd.Snapshot.Index,
			MemberIDs: append([]string(nil), cmd.Snapshot.MemberIDs...),
		})
	default:
		return dshapi.DshbotContactResult{}, errors.New("unsupported contacts action")
	}
	if err != nil {
		return dshapi.DshbotContactResult{}, err
	}
	return dshapi.DshbotContactResult{
		Attempted: true,
		Catalog:   b.contactCatalog(),
		Snapshot:  snapshot,
	}, nil
}

// createSectionWithID preserves the caller-chosen identity of the wire
// contract (the UI correlates outcomes by it).
func (b *Backend) createSectionWithID(id, name string) error {
	return b.svc.CreateSectionWithID(id, name)
}

func (b *Backend) moveSectionByDelta(id string, delta int) error {
	sections := b.svc.Sections()
	for i, section := range sections {
		if section.ID != id {
			continue
		}
		target := i + delta
		if target < 0 || target >= len(sections) {
			return errors.New("section is already at the boundary")
		}
		return b.svc.MoveSection(id, target)
	}
	return wrapSentinel(ErrNotFound, "section %s", id)
}

// DshbotSetVisibility is the catalog/items visibility write.
func (b *Backend) DshbotSetVisibility(ctx context.Context, cmd dshapi.DshbotVisibilityCommand) (dshapi.DshbotVisibilityResult, error) {
	item, err := b.findItem(cmd.ID)
	if err != nil {
		return dshapi.DshbotVisibilityResult{}, err
	}
	if strings.TrimSpace(cmd.SessionID) != "" && cmd.SessionID != item.SessionID {
		return dshapi.DshbotVisibilityResult{}, errors.New("bot canonical identity differs; refresh the roster")
	}
	if err := b.svc.SetVisibility([]VisibilityPatch{{ID: cmd.ID, Hidden: cmd.Hidden, Pinned: item.Pinned, PinOrder: item.PinOrder}}); err != nil {
		return dshapi.DshbotVisibilityResult{}, err
	}
	updated, _ := b.svc.Item(cmd.ID)
	return dshapi.DshbotVisibilityResult{
		Attempted: true,
		Catalog:   b.botCatalog(),
		Item:      dshapi.DshbotBotItem{DshbotCatalogItem: catalogItemOf(&updated), Profile: rawProfile(&updated)},
	}, nil
}

// DshbotMarkRead confirms read markers (data-only port of bot/mark-read).
func (b *Backend) DshbotMarkRead(ctx context.Context, marks []pluginrpc.DshbotReadMark) (dshapi.DshbotSettingsView, error) {
	native := make([]ReadMark, 0, len(marks))
	for _, mark := range marks {
		native = append(native, ReadMark{ID: mark.ID, ThroughSeq: mark.ThroughSeq})
	}
	if err := b.svc.MarkRead(native); err != nil {
		return dshapi.DshbotSettingsView{}, err
	}
	return b.svc.SettingsView(), nil
}

// DshbotObtainRoutineTriggerToken is the host-directory-wide webhook token;
// generation is consent-gated upstream exactly like the plugin.
func (b *Backend) DshbotObtainRoutineTriggerToken(ctx context.Context) ([]byte, error) {
	token, err := b.svc.ObtainTriggerToken()
	if err != nil {
		return nil, err
	}
	return []byte(token), nil
}
