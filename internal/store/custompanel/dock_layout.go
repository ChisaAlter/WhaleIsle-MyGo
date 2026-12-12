package custompanel

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
)

func errDockOrderChanged() error {
	return refuse(ProblemInstanceMissing, "dock panel is no longer at that position")
}

// The persisted key contains no raw path, session ID or Host credential.
// Keep the floating layout apart from the Bot's own saved presentation.
func dockOrderKey(scope Scope, workspace string) string {
	seed := scope.Host + "\x00" + scope.Bot + "\x00" + workspace
	return fmt.Sprintf("%x", sha256.Sum256([]byte(seed)))
}

func dockPanels(d document, scope Scope, key string) []Instance {
	var items []Instance
	for _, item := range d.Instances {
		if item.Scope == scope {
			items = append(items, item)
		}
	}
	if order := d.DockOrders[key]; len(order) > 0 {
		rank := make(map[string]int, len(order))
		for i, id := range order {
			rank[id] = i
		}
		// Only current, scoped instances are rendered. Newly added panels
		// follow in their normal order; an obsolete ID never creates a card.
		get := func(id string) int {
			if n, ok := rank[id]; ok {
				return n
			}
			return len(order)
		}
		slices.SortStableFunc(items, func(a, b Instance) int {
			return cmp.Compare(get(a.Definition.ID), get(b.Definition.ID))
		})
	}
	return items
}

// DockPanels returns immutable instances, ordered for this Host, workspace
// and Bot only. The Bot editor's Snapshot order is unaffected.
func (s *Store) DockPanels(scope Scope, workspace string) []Instance {
	if validScope(scope) != nil || workspace == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return dockPanels(s.data, scope, dockOrderKey(scope, workspace))
}

// MoveDockPanel persists presentation only, against the current list in the
// same transaction as other panel-store writes. It cannot create or edit data.
func (s *Store) MoveDockPanel(scope Scope, workspace, id string, delta int) error {
	if err := validScope(scope); err != nil {
		return err
	}
	if workspace == "" || id == "" || delta != -1 && delta != 1 {
		return errDockOrderChanged()
	}
	key := dockOrderKey(scope, workspace)
	return s.mutate(func(d *document) error {
		items := dockPanels(*d, scope, key)
		i := slices.IndexFunc(items, func(item Instance) bool { return item.Definition.ID == id })
		j := i + delta
		if i < 0 || j < 0 || j >= len(items) {
			return errDockOrderChanged()
		}
		order := make([]string, 0, len(items))
		items[i], items[j] = items[j], items[i]
		for _, item := range items {
			order = append(order, item.Definition.ID)
		}
		d.DockOrders = maps.Clone(d.DockOrders)
		if d.DockOrders == nil {
			d.DockOrders = make(map[string][]string)
		}
		d.DockOrders[key] = order
		return nil
	})
}
