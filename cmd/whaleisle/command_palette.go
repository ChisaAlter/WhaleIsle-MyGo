package main

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/shortcuts"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
)

const commandPaletteMaxRecent = 6

func (s *mainState) toggleCommandPalette(c *ui.Context) {
	s.mu.Lock()
	quitting := s.quitting
	s.mu.Unlock()
	if quitting || s.shortcutInputCaptured() {
		s.commandPaletteOpen = false
		s.commandPaletteQuery = ""
		return
	}
	s.commandPaletteOpen = !s.commandPaletteOpen
	s.commandPaletteQuery = ""
	if c != nil {
		c.Invalidate()
	}
}

func (s *mainState) recordCommandPaletteRecent(id string) {
	if id == "" || id == "commandPalette.open" {
		return
	}
	next := make([]string, 0, min(len(s.commandPaletteRecent)+1, commandPaletteMaxRecent))
	next = append(next, id)
	for _, existing := range s.commandPaletteRecent {
		if existing == id {
			continue
		}
		if len(next) >= commandPaletteMaxRecent {
			break
		}
		next = append(next, existing)
	}
	s.commandPaletteRecent = next
}

func commandPaletteGroupLabel(group shortcuts.CommandGroup) string {
	switch group {
	case shortcuts.GroupConversation:
		return i18n.T(i18n.KeyCmdPaletteGroupConvo)
	case shortcuts.GroupWorkspace:
		return i18n.T(i18n.KeyCmdPaletteGroupWorkspace)
	case shortcuts.GroupTerminal:
		return i18n.T(i18n.KeyCmdPaletteGroupTerminal)
	case shortcuts.GroupSettings:
		return i18n.T(i18n.KeyCmdPaletteGroupSettings)
	case shortcuts.GroupWindow:
		return i18n.T(i18n.KeyCmdPaletteGroupWindow)
	default:
		return i18n.T(i18n.KeyCmdPaletteGroupSettings)
	}
}

func commandPaletteIcon(id string, group shortcuts.CommandGroup) coss.Icon {
	switch id {
	case "session.new", "workspace.add", "terminal.new":
		return coss.IconPlus
	case "session.search", "terminal.find", "commandPalette.open":
		return coss.IconSearch
	case "session.rename":
		return coss.IconPencil
	case "session.archive":
		return coss.IconTrash
	case "session.previous":
		return coss.IconArrowUp
	case "session.next":
		return coss.IconArrowDown
	case "sessions.refresh", "page.refresh", "harness.restart", "window.refresh":
		return coss.IconRefresh
	case "page.close":
		return coss.IconX
	case "workspace.files", "workspace.open":
		return coss.IconFile
	case "workspace.openLocal", "browser.open":
		return coss.IconExternalLink
	case "market.open", "settings.mcp", "settings.skills":
		return coss.IconPuzzle
	case "schedule.open":
		return coss.IconCalendar
	case "assistant.open":
		return coss.IconSmile
	case "settings.about":
		return coss.IconInfo
	case "window.zoomIn":
		return coss.IconPlus
	case "window.zoomOut":
		return coss.IconMinus
	}
	switch group {
	case shortcuts.GroupConversation:
		return coss.IconMessage
	case shortcuts.GroupWorkspace:
		return coss.IconChevronsRight
	case shortcuts.GroupTerminal:
		return coss.IconPlay
	case shortcuts.GroupSettings:
		return coss.IconCircleDot
	case shortcuts.GroupWindow:
		return coss.IconExternalLink
	default:
		return coss.IconCircleDot
	}
}

func (s *mainState) commandPaletteEnabled(frameModel *frame.Model, id string) bool {
	if frameModel != nil && frame.PageCommandEnabled(frameModel, id) {
		return true
	}
	return applicationMenuActionIDs[id]
}

// commandPaletteItems builds the deduplicated, dynamically-formatted command list
// across page-level and application-level commands.
func (s *mainState) commandPaletteItems(frameModel *frame.Model, query string) []coss.CommandItem {
	sc := s.pageShortcutState()
	cmds := shortcuts.Commands()

	recentRank := make(map[string]int, len(s.commandPaletteRecent))
	for i, id := range s.commandPaletteRecent {
		if _, exists := recentRank[id]; !exists {
			recentRank[id] = i + 1
		}
	}

	byID := make(map[string]coss.CommandItem, len(cmds))
	grouped := make(map[shortcuts.CommandGroup][]string, len(shortcuts.CommandGroupOrder))
	seen := make(map[string]bool, len(cmds))

	for _, cmd := range cmds {
		if seen[cmd.ID] || !s.commandPaletteEnabled(frameModel, cmd.ID) {
			continue
		}
		seen[cmd.ID] = true
		meta := shortcuts.CommandMetadata(cmd.ID)
		shortcutLabel := ""
		if raw := strings.TrimSpace(sc.values[cmd.ID]); raw != "" {
			shortcutLabel = shortcuts.FormatDisplay(raw)
		}
		item := coss.CommandItem{
			ID:         cmd.ID,
			Label:      i18n.Pick(cmd.ZH, cmd.EN),
			Group:      commandPaletteGroupLabel(meta.Group),
			Icon:       commandPaletteIcon(cmd.ID, meta.Group),
			Shortcut:   shortcutLabel,
			Keywords:   strings.TrimSpace(cmd.ZH + " " + cmd.EN + " " + meta.Keywords),
			RecentRank: recentRank[cmd.ID],
		}
		byID[cmd.ID] = item
		grouped[meta.Group] = append(grouped[meta.Group], cmd.ID)
	}

	out := make([]coss.CommandItem, 0, len(byID))
	emitted := make(map[string]bool, len(byID))

	// When the search box is empty, project available recent commands into the top "Recent" group.
	if strings.TrimSpace(query) == "" && len(s.commandPaletteRecent) > 0 {
		recentGroup := i18n.T(i18n.KeyCmdPaletteGroupRecent)
		for _, id := range s.commandPaletteRecent {
			item, ok := byID[id]
			if !ok || emitted[id] {
				continue
			}
			item.Group = recentGroup
			out = append(out, item)
			emitted[id] = true
		}
	}

	for _, group := range shortcuts.CommandGroupOrder {
		for _, id := range grouped[group] {
			if emitted[id] {
				continue
			}
			out = append(out, byID[id])
			emitted[id] = true
		}
	}
	// Include any command whose group was not in CommandGroupOrder.
	for _, cmd := range cmds {
		if !emitted[cmd.ID] {
			if item, ok := byID[cmd.ID]; ok {
				out = append(out, item)
				emitted[cmd.ID] = true
			}
		}
	}
	return out
}

func (s *mainState) dispatchCommandPaletteAction(c *ui.Context, frameModel *frame.Model, id string) bool {
	s.commandPaletteOpen = false
	s.commandPaletteQuery = ""
	if id == "" {
		return false
	}
	if id == "commandPalette.open" {
		return true
	}
	s.recordCommandPaletteRecent(id)
	if frameModel != nil && frame.PageCommandEnabled(frameModel, id) {
		return frame.DispatchPageCommand(c, frameModel, id)
	}
	if run := s.applicationMenuActions(c)[id]; run != nil {
		run()
		return true
	}
	return false
}

func (s *mainState) renderCommandPalette(c *ui.Context, frameModel *frame.Model) {
	s.mu.Lock()
	quitting := s.quitting
	s.mu.Unlock()
	if quitting || s.shortcutInputCaptured() {
		s.commandPaletteOpen = false
		s.commandPaletteQuery = ""
		return
	}
	if !s.commandPaletteOpen {
		return
	}
	items := s.commandPaletteItems(frameModel, s.commandPaletteQuery)
	chosen := coss.CommandPalette(c, &s.commandPaletteOpen, &s.commandPaletteQuery, items, coss.CommandOptions{
		Placeholder: i18n.T(i18n.KeyCmdPalettePlaceholder),
		Empty:       i18n.T(i18n.KeyCmdPaletteEmpty),
		Footer: func() {
			ui.Text(c, i18n.T(i18n.KeyCmdPaletteFooterHints))
		},
		Key: "global-command-palette",
	})
	if chosen != "" {
		s.dispatchCommandPaletteAction(c, frameModel, chosen)
		c.Invalidate()
	}
}

// commandPaletteRecentCopy returns a defensive copy of the session MRU list for tests.
func (s *mainState) commandPaletteRecentCopy() []string {
	return slices.Clone(s.commandPaletteRecent)
}
