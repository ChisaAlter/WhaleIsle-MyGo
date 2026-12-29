package bots

import (
	"sort"
	"strings"

	dshapi "whaleisle/internal/dsh/api"
)

// Read model adapters. The existing desktop stack consumes the plugin's
// describe payload through the DTOs in internal/dsh/api; these adapters
// produce the same shapes from the native catalog so phase 6b can switch
// callers with minimal UI churn.
//
// Mapping notes:
//   - ns is the plugin's projection namespace "dsh-bot"; the native owner
//     keeps it so existing consumers cannot tell the difference.
//   - revision maps to the service Version (mutation epoch), a strictly
//     better currency than the plugin's whole-catalog CAS counter.
//   - value.items carries the wire subset the desktop reads today
//     (internal/dsh/api DshbotCatalogItem): identity, visibility, unread
//     markers, memberships. Profile-heavy detail flows read through the
//     typed Service accessors instead.

// SettingsView projects the native catalog as the plugin-compatible settings
// view consumed by roster caching and visibility flows.
func (s *Service) SettingsView() dshapi.DshbotSettingsView {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]dshapi.DshbotCatalogItem, 0, len(s.itemOrder))
	for _, id := range s.itemOrder {
		item := s.items[id]
		if item == nil {
			continue
		}
		notify := item.Notify
		items = append(items, dshapi.DshbotCatalogItem{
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
		})
	}
	sections := make([]dshapi.DshbotSection, 0, len(s.sectionOrder))
	for _, id := range s.sectionOrder {
		sec := s.sections[id]
		if sec == nil {
			continue
		}
		sections = append(sections, dshapi.DshbotSection{ID: sec.ID, Name: sec.Name})
	}
	return dshapi.DshbotSettingsView{
		NS:       "dsh-bot",
		Revision: int(s.version.Load()),
		Value: dshapi.DshbotCatalogValue{
			Items:    items,
			Sections: sections,
		},
	}
}

// RosterRows builds the sorted roster projection — the exact ordering of
// pluginrpc.RosterRowsFromDescribe (pinned first, bots before rooms, then
// case-insensitive name) — so store/dshbot can cache native rows unchanged.
func (s *Service) RosterRows(includeHidden bool) []dshapi.DshbotRosterRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]dshapi.DshbotRosterRow, 0, len(s.itemOrder))
	for _, id := range s.itemOrder {
		item := s.items[id]
		if item == nil {
			continue
		}
		if item.Hidden && !includeHidden {
			continue
		}
		kind := strings.TrimSpace(item.Kind)
		if kind == "" {
			kind = "bot"
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = item.ID
		}
		title := strings.TrimSpace(item.Title)
		label := name
		if kind == "bot" && title != "" {
			label = name + " · " + title
		}
		rows = append(rows, dshapi.DshbotRosterRow{
			ID:           item.ID,
			Kind:         kind,
			Name:         name,
			Title:        title,
			SessionID:    strings.TrimSpace(item.SessionID),
			Hidden:       item.Hidden,
			Pinned:       item.Pinned,
			MemberCount:  len(item.MemberBotIDs),
			MemberBotIDs: append([]string(nil), item.MemberBotIDs...),
			SectionID:    item.SectionID,
			DisplayLabel: label,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Pinned != rows[j].Pinned {
			return rows[i].Pinned && !rows[j].Pinned
		}
		if rows[i].Kind != rows[j].Kind {
			if rows[i].Kind == "bot" {
				return true
			}
			if rows[j].Kind == "bot" {
				return false
			}
		}
		return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
	})
	return rows
}
