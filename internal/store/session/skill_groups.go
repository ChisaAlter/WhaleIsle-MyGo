package session

import (
	"context"
	"fmt"
	"strings"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// SkillCatalog retains inventory permissions and groups independently of the
// composer skills/list result, which intentionally has a smaller wire shape.
type SkillCatalog struct {
	Skills              []api.SkillInventorySnapshotSkillsItem
	Err, Notice, Action string
	Errors              map[string]string
	Busy                bool
	invocationScope     skillCatalogInvocationScope
}

type skillCatalogInvocationScope struct {
	client              *dsh.Client
	sessionID, cwd      string
	generation, version uint64
}

// SkillInvocationMember identifies one displayed catalog entry, not a group name.
type SkillInvocationMember struct {
	Name, Source, Path string
}

func skillInvocationMember(sk api.SkillInventorySnapshotSkillsItem) SkillInvocationMember {
	member := SkillInvocationMember{Name: sk.Name, Source: sk.Source}
	if sk.Path != nil {
		member.Path = *sk.Path
	}
	return member
}

func (c SkillCatalog) clone() SkillCatalog {
	c.Skills = append([]api.SkillInventorySnapshotSkillsItem(nil), c.Skills...)
	for i := range c.Skills {
		c.Skills[i].Groups = append([]string(nil), c.Skills[i].Groups...)
	}
	errors := make(map[string]string, len(c.Errors))
	for k, v := range c.Errors {
		errors[k] = v
	}
	c.Errors = errors
	return c
}

func NormalizeSkillGroups(groups []string) []string {
	out := make([]string, 0, len(groups))
	seen := map[string]bool{}
	for _, group := range groups {
		group = strings.TrimSpace(group)
		if group != "" && !seen[group] {
			out = append(out, group)
			seen[group] = true
		}
	}
	return out
}

func (s *Store) RefreshSkillCatalog(ctx context.Context) {
	s.refreshSkillCatalogForOwner(ctx, nil)
}

// skillAgentAvailableRefreshLocked captures the selected reader before an
// availability notification can re-enter navigation. session/follow publishes
// its cold snapshot before promoting the Agent; only this later event confirms
// the preset-scoped inventory service is ready. Its new read also fences a
// pending global fallback from the earlier cold request.
func (s *Store) skillAgentAvailableRefreshLocked(events *EventsOwner, sessionID string) func() {
	if !s.eventsOwnerCurrentLocked(events) || sessionID == "" || sessionID != s.selectedID {
		return nil
	}
	owner := workspaceSelectedOwner{client: events.client, hostGeneration: events.generation, composerGeneration: s.composerHostGeneration,
		followGeneration: s.followGeneration, sessionID: sessionID, cwd: s.cwd}
	return func() { s.refreshSkillsForOwner(events.ctx, &owner) }
}

type skillInventoryResult struct {
	inv api.SkillInventorySnapshot
	err error
}

func (s *Store) refreshSkillCatalogForOwner(ctx context.Context, owner *workspaceSelectedOwner) {
	_, _, _, _ = s.refreshSkillCatalogForOwnerWithResult(ctx, owner)
}

func (s *Store) refreshSkillCatalogForOwnerWithResult(ctx context.Context, owner *workspaceSelectedOwner) (<-chan skillInventoryResult, string, string, bool) {
	s.mu.Lock()
	if ctx.Err() != nil || (owner != nil && !owner.currentLocked(s)) {
		s.mu.Unlock()
		return nil, "", "", false
	}
	client, sid, cwd := s.client, s.selectedID, s.cwd
	if client == nil || (s.skillCatalog.Busy && s.skillCatalogClient == client && s.skillCatalogSession == sid && s.skillCatalogCwd == cwd) {
		s.mu.Unlock()
		return nil, "", "", false
	}
	if s.skillCatalogClient != client || s.skillCatalogSession != sid || s.skillCatalogCwd != cwd {
		s.skillCatalog = SkillCatalog{}
	}
	s.skillRefreshOnEventsReady = true
	s.skillCatalogClient, s.skillCatalogLoading = client, true
	s.skillCatalogSession, s.skillCatalogCwd = sid, cwd
	s.skillCatalogVersion++
	version := s.skillCatalogVersion
	generation := s.eventsGeneration
	s.invalidateViewLocked()
	s.mu.Unlock()
	resCh := make(chan skillInventoryResult, 1)
	go func() {
		defer close(resCh)
		current := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return ctx.Err() == nil && (owner == nil || owner.currentLocked(s)) && s.eventsGeneration == generation && s.skillCatalogCurrentLocked(client, sid, cwd, version)
		}
		retire := func() {
			s.mu.Lock()
			retired := s.retireSkillCatalogReadLocked(version)
			s.mu.Unlock()
			if retired {
				s.fire()
			}
		}
		if !current() {
			retire()
			return
		}
		scope := api.SkillInventoryScope{}
		if sid != "" {
			scope.SessionId = &sid
		}
		if cwd != "" {
			scope.Cwd = &cwd
		}
		var inv api.SkillInventorySnapshot
		err := client.Call(ctx, "skillInventory/list", map[string]any{"request": scope}, &inv)
		notice := ""
		if err != nil && (sid != "" || cwd != "") {
			if !current() {
				retire()
				return
			}
			scope = api.SkillInventoryScope{}
			err = client.Call(ctx, "skillInventory/list", map[string]any{"request": scope}, &inv)
			if err == nil {
				notice = "Scoped skill catalog unavailable; showing global skills."
			}
		}
		resCh <- skillInventoryResult{inv: inv, err: err}
		s.mu.Lock()
		// Retire the matching read before checking its workspace/Host owner.
		// A cwd change need not advance the version; a newer read always does.
		retired := s.retireSkillCatalogReadLocked(version)
		if ctx.Err() != nil || (owner != nil && !owner.currentLocked(s)) || s.eventsGeneration != generation || !s.skillCatalogCurrentLocked(client, sid, cwd, version) {
			s.mu.Unlock()
			if retired {
				s.fire()
			}
			return
		}
		if err != nil {
			s.skillCatalog.Err = faultText("skillGroups.list", err)
		} else {
			s.skillCatalog.Skills = inv.Skills
			s.skillCatalog.Err = ""
			s.skillCatalog.Notice = notice
			s.skillCatalogScope = scope
			s.skillCatalog.invocationScope = skillCatalogInvocationScope{client, sid, cwd, generation, version}
		}
		s.invalidateViewLocked()
		s.mu.Unlock()
		s.fire()
	}()
	return resCh, sid, cwd, true
}

func (s *Store) skillCatalogCurrentLocked(client *dsh.Client, sid, cwd string, version uint64) bool {
	return client != nil && s.client == client && s.skillCatalogClient == client &&
		s.selectedID == sid && s.cwd == cwd && s.skillCatalogSession == sid && s.skillCatalogCwd == cwd && s.skillCatalogVersion == version
}

// Loading belongs to a read version, not the currently selected workspace.
func (s *Store) retireSkillCatalogReadLocked(version uint64) bool {
	if s.skillCatalogVersion != version || !s.skillCatalogLoading {
		return false
	}
	s.skillCatalogLoading = false
	s.invalidateViewLocked()
	return true
}

func (s *Store) retireSkillCatalogMutationLocked(version uint64) {
	if s.skillCatalogVersion == version && s.skillCatalog.Busy {
		s.skillCatalog.Busy = false
		s.invalidateViewLocked()
	}
}

func (s *Store) GetCatalogSkillDetail(ctx context.Context, name string) (api.SkillInventoryDetail, error) {
	s.mu.Lock()
	client, scope := s.client, s.skillCatalogScope
	s.mu.Unlock()
	if client == nil {
		return api.SkillInventoryDetail{}, fmt.Errorf("harness not ready")
	}
	req := map[string]any{"name": name}
	if scope.SessionId != nil {
		req["sessionId"] = *scope.SessionId
	}
	if scope.Cwd != nil {
		req["cwd"] = *scope.Cwd
	}
	var doc api.SkillInventoryDetail
	err := client.Call(ctx, "skillInventory/get", map[string]any{"request": req}, &doc)
	return doc, err
}

func (s *Store) SetSkillGroupInvocation(ctx context.Context, group string, enabled bool) {
	s.setCatalogInvocation(ctx, func(sk api.SkillInventorySnapshotSkillsItem) bool {
		groups := NormalizeSkillGroups(sk.Groups)
		if group == "" {
			return len(groups) == 0
		}
		for _, g := range groups {
			if g == group {
				return true
			}
		}
		return false
	}, enabled)
}

func (s *Store) SetCatalogSkillInvocation(ctx context.Context, name string, enabled bool) {
	s.setCatalogInvocation(ctx, func(sk api.SkillInventorySnapshotSkillsItem) bool { return sk.Name == name }, enabled)
}

// SetVisibleSkillGroupInvocation updates only the exact displayed members of the
// captured catalog. SetSkillGroupInvocation keeps its existing whole-group API.
func (s *Store) SetVisibleSkillGroupInvocation(ctx context.Context, catalog SkillCatalog, members []SkillInvocationMember, enabled bool) error {
	selected := make(map[SkillInvocationMember]bool, len(members))
	for _, member := range members {
		selected[member] = true
	}
	return s.setCatalogInvocationScoped(ctx, func(sk api.SkillInventorySnapshotSkillsItem) bool {
		return selected[skillInvocationMember(sk)]
	}, enabled, &catalog.invocationScope, selected)
}

func (s *Store) setCatalogInvocation(ctx context.Context, matches func(api.SkillInventorySnapshotSkillsItem) bool, enabled bool) {
	_ = s.setCatalogInvocationScoped(ctx, matches, enabled, nil, nil)
}

func (s *Store) setCatalogInvocationScoped(ctx context.Context, matches func(api.SkillInventorySnapshotSkillsItem) bool, enabled bool, expected *skillCatalogInvocationScope, members map[SkillInvocationMember]bool) error {
	s.mu.Lock()
	client, scope := s.client, s.skillCatalogScope
	sid, cwd, generation := s.selectedID, s.cwd, s.eventsGeneration
	if ctx.Err() != nil || !s.skillCatalogCurrentLocked(client, sid, cwd, s.skillCatalogVersion) || s.skillCatalogLoading || s.skillCatalog.Busy {
		s.mu.Unlock()
		return fmt.Errorf("Skill catalog changed; refresh before changing group invocation")
	}
	if expected != nil {
		current := skillCatalogInvocationScope{client, sid, cwd, generation, s.skillCatalogVersion}
		if *expected != current {
			s.mu.Unlock()
			return fmt.Errorf("Skill catalog changed; refresh before changing group invocation")
		}
		found := map[SkillInvocationMember]bool{}
		for _, sk := range s.skillCatalog.Skills {
			member := skillInvocationMember(sk)
			if members[member] && sk.Writable {
				found[member] = true
			}
		}
		if len(found) != len(members) {
			s.mu.Unlock()
			return fmt.Errorf("Displayed Skill members changed; refresh before changing group invocation")
		}
	}
	var targets []api.SkillInventorySnapshotSkillsItem
	for i, sk := range s.skillCatalog.Skills {
		if sk.Writable && matches(sk) && sk.ModelInvocable != enabled {
			targets = append(targets, sk)
			s.skillCatalog.Skills[i].ModelInvocable = enabled
		}
	}
	if len(targets) == 0 {
		s.mu.Unlock()
		return nil
	}
	s.skillCatalogVersion++
	version := s.skillCatalogVersion
	s.skillCatalog.invocationScope = skillCatalogInvocationScope{client, sid, cwd, generation, version}
	s.skillCatalog.Busy = true
	s.skillCatalog.Errors = map[string]string{}
	s.skillCatalog.Action = ""
	s.invalidateViewLocked()
	s.mu.Unlock()
	s.fire()
	go func() {
		failures := map[string]string{}
		for _, sk := range targets {
			s.mu.Lock()
			current := ctx.Err() == nil && s.eventsGeneration == generation && s.skillCatalogCurrentLocked(client, sid, cwd, version)
			s.mu.Unlock()
			if !current {
				break
			}
			req := api.SkillInventoryInvocationRequest{Name: sk.Name, ModelInvocable: enabled, UserInvocable: sk.UserInvocable, SessionId: scope.SessionId, Cwd: scope.Cwd}
			var out api.SetInvocationResult
			if err := client.Call(ctx, "skillInventory/setInvocation", map[string]any{"request": req}, &out); err != nil {
				failures[sk.Name] = faultText("skillGroups.invocation", err)
			}
		}
		s.mu.Lock()
		if s.eventsGeneration == generation && s.skillCatalogCurrentLocked(client, sid, cwd, version) {
			s.invalidateViewLocked()
			for _, sk := range targets {
				if ctx.Err() != nil && failures[sk.Name] == "" {
					failures[sk.Name] = faultText("skillGroups.invocation", ctx.Err())
				}
				if failures[sk.Name] != "" {
					for i := range s.skillCatalog.Skills {
						if s.skillCatalog.Skills[i].Name == sk.Name {
							s.skillCatalog.Skills[i].ModelInvocable = sk.ModelInvocable
						}
					}
				} else if s.skillOptionsScopeCurrentLocked(s.skillOptionsOwner) {
					for i := range s.skillOptions {
						if s.skillOptions[i].Name == sk.Name {
							s.skillOptions[i].UserOnly = !enabled
						}
					}
				}
			}
			s.skillCatalog.Errors = failures
			s.skillCatalog.Busy = false
			s.skillCatalog.Action = fmt.Sprintf("Skill invocation: %d updated, %d failed", len(targets)-len(failures), len(failures))
		} else {
			s.retireSkillCatalogMutationLocked(version)
		}
		s.mu.Unlock()
		s.fire()
	}()
	return nil
}

// SaveCatalogSkill sends groups explicitly, including [] to clear all tags.
// The generated API type omits an empty slice, so use an explicit map here.
func (s *Store) SaveCatalogSkill(ctx context.Context, doc api.SkillInventoryDetail) {
	s.mu.Lock()
	client, scope := s.client, s.skillCatalogScope
	sid, cwd, generation := s.selectedID, s.cwd, s.eventsGeneration
	if ctx.Err() != nil || !s.skillCatalogCurrentLocked(client, sid, cwd, s.skillCatalogVersion) || s.skillCatalogLoading || s.skillCatalog.Busy || !doc.Writable || doc.Name == "" {
		s.mu.Unlock()
		return
	}
	found := false
	for _, sk := range s.skillCatalog.Skills {
		if sk.Name == doc.Name && sk.Writable {
			found = true
			doc.ModelInvocable, doc.UserInvocable = sk.ModelInvocable, sk.UserInvocable
			break
		}
	}
	if !found {
		s.mu.Unlock()
		return
	}
	s.skillCatalogVersion++
	version := s.skillCatalogVersion
	s.skillCatalog.Busy = true
	s.skillCatalog.Action = ""
	s.invalidateViewLocked()
	s.mu.Unlock()
	s.fire()
	go func() {
		s.mu.Lock()
		current := ctx.Err() == nil && s.eventsGeneration == generation && s.skillCatalogCurrentLocked(client, sid, cwd, version)
		s.mu.Unlock()
		if !current {
			s.mu.Lock()
			s.retireSkillCatalogMutationLocked(version)
			s.mu.Unlock()
			s.fire()
			return
		}
		req := map[string]any{"name": doc.Name, "description": doc.Description, "content": doc.Content, "groups": NormalizeSkillGroups(doc.Groups), "modelInvocable": doc.ModelInvocable, "userInvocable": doc.UserInvocable}
		if doc.WhenToUse != nil {
			req["whenToUse"] = *doc.WhenToUse
		}
		if scope.SessionId != nil {
			req["sessionId"] = *scope.SessionId
		}
		if scope.Cwd != nil {
			req["cwd"] = *scope.Cwd
		}
		var out api.UpdateResult
		err := client.Call(ctx, "skillInventory/update", map[string]any{"request": req}, &out)
		s.mu.Lock()
		if s.eventsGeneration == generation && s.skillCatalogCurrentLocked(client, sid, cwd, version) {
			s.invalidateViewLocked()
			s.skillCatalog.Busy = false
			if err != nil {
				s.skillCatalog.Action = prefixedFaultText("skillGroups.save", "Skill save failed: ", err)
			} else {
				s.skillCatalog.Action = "Skill saved: " + doc.Name
				for i := range s.skillCatalog.Skills {
					if s.skillCatalog.Skills[i].Name == doc.Name {
						s.skillCatalog.Skills[i].Groups = NormalizeSkillGroups(doc.Groups)
						s.skillCatalog.Skills[i].Description = doc.Description
					}
				}
			}
		} else {
			s.retireSkillCatalogMutationLocked(version)
		}
		s.mu.Unlock()
		s.fire()
	}()
}
