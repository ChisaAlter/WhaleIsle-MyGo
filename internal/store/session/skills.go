package session

import (
	"context"
	"errors"
	"fmt"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

func isSessionNotFoundError(err error) bool {
	var remote *dsh.Error
	return errors.As(err, &remote) && remote.Code == "session/not-found"
}

// SkillOption is one row in the composer skills picker.
type SkillOption struct {
	Name        string
	Path        string // source-owned preview path; empty when the catalog cannot open it
	Description string
	UserOnly    bool // modelInvocable false (disable-model-invocation skills)
}

func flattenSkillList(list api.SkillListValue) []SkillOption {
	out := make([]SkillOption, 0, len(list.Skills))
	for _, sk := range list.Skills {
		if sk.Name == "" {
			continue
		}
		desc := sk.Description
		if sk.WhenToUse != nil && *sk.WhenToUse != "" && desc == "" {
			desc = *sk.WhenToUse
		}
		path := ""
		if sk.Path != nil {
			path = *sk.Path
		}
		out = append(out, SkillOption{
			Path:        path,
			Name:        sk.Name,
			Description: desc,
			UserOnly:    !sk.ModelInvocable,
		})
	}
	return out
}

// ListSkills calls skills/list for the selected session when a client is attached.
func (s *Store) ListSkills(ctx context.Context) []SkillOption {
	s.mu.Lock()
	client := s.client
	sessionID := s.selectedID
	owner := s.captureSkillOptionsScopeLocked()
	cached := s.currentSkillOptionsLocked()
	s.mu.Unlock()
	if client == nil || sessionID == "" {
		return cached
	}
	var out api.SkillListValue
	err := client.Call(ctx, "skills/list", map[string]any{
		"request": map[string]any{"sessionId": sessionID},
	}, &out)
	s.mu.Lock()
	current := s.skillOptionsScopeCurrentLocked(owner)
	if current && err == nil && ctx.Err() == nil {
		s.skillOptions = flattenSkillList(out)
		s.skillOptionsOwner = owner
		s.setSkillsErrLocked(nil)
	}
	s.mu.Unlock()
	if !current || ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return cached
	}
	s.fire()
	return flattenSkillList(out)
}

// RefreshSkills loads skills/list for the composer skills menu.
// Falls back to skillInventory/list when session skills/list is unavailable.
func (s *Store) RefreshSkills(ctx context.Context) {
	s.refreshSkillsForOwner(ctx, nil)
}

func (s *Store) refreshSkillsForOwner(ctx context.Context, expected *workspaceSelectedOwner) {
	invDone, invSid, invCwd, invStarted := s.refreshSkillCatalogForOwnerWithResult(ctx, expected)
	s.mu.Lock()
	if ctx.Err() != nil || (expected != nil && !expected.currentLocked(s)) {
		s.mu.Unlock()
		return
	}
	client := s.client
	sessionID := s.selectedID
	cwd := s.cwd
	s.skillOptionsEpoch++
	owner := s.captureSkillOptionsScopeLocked()
	s.mu.Unlock()
	if client == nil {
		return
	}
	shareCatalog := invStarted && invSid == sessionID && invCwd == cwd
	go func() {
		var out api.SkillListValue
		var err error
		if sessionID != "" {
			err = client.Call(ctx, "skills/list", map[string]any{
				"request": map[string]any{"sessionId": sessionID},
			}, &out)
		} else {
			err = fmt.Errorf("no session")
		}
		opts := flattenSkillList(out)
		if err != nil || len(opts) == 0 {
			if shareCatalog {
				res, ok := <-invDone
				if !ok {
					return
				}
				if res.err == nil {
					opts = flattenSkillInventory(res.inv)
					err = nil
				} else if err == nil || sessionID == "" {
					err = res.err
				}
			} else {
				if expected != nil || ctx.Err() != nil {
					s.mu.Lock()
					valid := (expected == nil || expected.currentLocked(s)) && s.skillOptionsScopeCurrentLocked(owner) && ctx.Err() == nil
					s.mu.Unlock()
					if !valid {
						return
					}
				}
				scope := api.SkillInventoryScope{}
				if sessionID != "" {
					scope.SessionId = &sessionID
				}
				if cwd != "" {
					scope.Cwd = &cwd
				}
				var inv api.SkillInventorySnapshot
				if invErr := client.Call(ctx, "skillInventory/list", map[string]any{"request": scope}, &inv); invErr == nil {
					opts = flattenSkillInventory(inv)
					err = nil
				} else if sessionID != "" || cwd != "" {
					// Mirror skill_groups.go: when a session is not yet attached (such as
					// selecting the sidebar Whale assistant before FollowSelected attaches
					// it), fall back to the global skill inventory instead of surfacing a
					// transient session/not-found error.
					s.mu.Lock()
					valid := (expected == nil || expected.currentLocked(s)) && s.skillOptionsScopeCurrentLocked(owner) && ctx.Err() == nil
					s.mu.Unlock()
					if !valid {
						return
					}
					var globalInv api.SkillInventorySnapshot
					if globalErr := client.Call(ctx, "skillInventory/list", map[string]any{"request": api.SkillInventoryScope{}}, &globalInv); globalErr == nil {
						opts = flattenSkillInventory(globalInv)
						err = nil
					} else if err == nil {
						err = globalErr
					}
				} else if err == nil {
					err = invErr
				}
			}
		}
		s.mu.Lock()
		if !s.skillOptionsScopeCurrentLocked(owner) || ctx.Err() != nil || (expected != nil && !expected.currentLocked(s)) {
			s.mu.Unlock()
			return
		}
		if err != nil {
			if isSessionNotFoundError(err) {
				s.mu.Unlock()
				return
			}
			s.setSkillsErrLocked(err)
			s.mu.Unlock()
			s.fire()
			return
		}
		s.setSkillsErrLocked(nil)
		s.skillOptions = opts
		s.skillOptionsOwner = owner
		s.mu.Unlock()
		s.fire()
	}()
}

func flattenSkillInventory(inv api.SkillInventorySnapshot) []SkillOption {
	out := make([]SkillOption, 0, len(inv.Skills))
	for _, sk := range inv.Skills {
		if sk.Name == "" || !sk.UserInvocable {
			continue
		}
		path := ""
		if sk.Path != nil {
			path = *sk.Path
		}
		out = append(out, SkillOption{
			Path:        path,
			Name:        sk.Name,
			Description: sk.Description,
			UserOnly:    !sk.ModelInvocable,
		})
	}
	return out
}
