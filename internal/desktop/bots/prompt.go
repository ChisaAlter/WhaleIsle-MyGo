package bots

import (
	"fmt"
	"strings"
)

// Prompt-section builders ported from vendor/dshbot/lib so the Host bridge
// stays rule-free: all assembly decisions live here, the bridge only renders
// what these functions return.
//
//   - personaText: catalog.js:247-252
//   - buildAgentDirectoryPrompt: agent-messaging.js:192-228
//   - capabilities section: capabilities.js:47-56

const (
	agentDirectoryPromptLimit  = 12
	directoryDescriptionMaxLen = 200
	sendToAgentToolName        = "send_to_agent"
	delegateToAgentToolName    = "delegate_to_agent"
)

// PersonaText is the base persona of one bot session (catalog.js:247): the
// catalog description, empty for rooms and unknown sessions.
func PersonaText(items []Item, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	for i := range items {
		if items[i].SessionID == sessionID {
			if items[i].Kind == "room" {
				return ""
			}
			return items[i].Description
		}
	}
	return ""
}

func clampLine(text string, max int) string {
	line := strings.Join(strings.Fields(text), " ")
	if len(line) <= max {
		return line
	}
	if max <= 1 {
		return line[:max]
	}
	return line[:max-1] + "…"
}

// BuildAgentDirectoryPrompt is the teammates section body
// (agent-messaging.js:192). Empty when the bot has no teammates and no rooms.
func BuildAgentDirectoryPrompt(items []Item, selfID string) string {
	others := []Item{}
	groups := []Item{}
	for i := range items {
		entry := items[i]
		if entry.Kind != "room" && entry.ID != selfID {
			others = append(others, entry)
		}
		if entry.Kind == "room" && containsString(entry.MemberBotIDs, selfID) {
			groups = append(groups, entry)
		}
	}
	if len(others) == 0 && len(groups) == 0 {
		return ""
	}
	lines := []string{
		"Your teammates: the other bots this user runs. Each is its own assistant with its own chat, persona, and memory.",
		fmt.Sprintf("Messaging is ASYNCHRONOUS: call %s with a target id and your message; it is delivered and returns right away. For work that needs a result, use %s with a task, constraints, and success criteria. Do not wait or poll for a reply — a message or task update arrives later as its own wake. The target can be a single bot or a group room you belong to; posting to a room reaches every member.", sendToAgentToolName, delegateToAgentToolName),
		"Use it with judgment: it is a real side effect that wakes another bot. Message a teammate only when it genuinely helps the user's goal, and never relay the user's unfiltered words verbatim.",
	}
	if len(others) > 0 {
		lines = append(lines, "Teammates you can message right now:")
		for i, bot := range others {
			if i >= agentDirectoryPromptLimit {
				break
			}
			cp := bot
			description := clampLine(bot.Description, directoryDescriptionMaxLen)
			line := "- " + DirectoryBotLabel(&cp)
			if description != "" {
				line += " — " + description
			}
			lines = append(lines, line)
		}
		if len(others) > agentDirectoryPromptLimit {
			lines = append(lines, "…and more on the Bots tab.")
		}
	}
	if len(groups) > 0 {
		lines = append(lines, fmt.Sprintf("Group rooms you are in (%s with the room id posts to all members):", sendToAgentToolName))
		for i, room := range groups {
			if i >= agentDirectoryPromptLimit {
				break
			}
			names := []string{}
			for _, memberID := range room.MemberBotIDs {
				for j := range items {
					if items[j].ID == memberID && items[j].Kind != "room" {
						cp := items[j]
						names = append(names, BotDisplayName(&cp, cp.ID))
					}
				}
			}
			label := strings.TrimSpace(room.Name)
			if label == "" {
				label = room.ID
			}
			line := fmt.Sprintf("- %s (id: %s)", label, room.ID)
			if len(names) > 0 {
				line += " — with " + strings.Join(names, ", ")
			}
			lines = append(lines, line)
		}
		lines = append(lines, "This conversation is your private 1:1 with the user; room members cannot see it. Don't @-mention anyone else here.")
	}
	return strings.Join(lines, "\n")
}

// CapabilitiesSectionText is the dshbot:capabilities prompt section body
// (capabilities.js:47-56): one line per selected-mode group.
func CapabilitiesSectionText(item *Item) string {
	if item == nil {
		return ""
	}
	lines := []string{}
	groups := []struct {
		label  string
		policy CapabilityGroup
	}{
		{"tools", item.Capabilities.Tools},
		{"skills", item.Capabilities.Skills},
		{"mcp", item.Capabilities.MCP},
	}
	for _, group := range groups {
		if group.policy.Mode != "selected" {
			continue
		}
		names := strings.Join(group.policy.Names, ", ")
		if names == "" {
			names = "(none)"
		}
		lines = append(lines, fmt.Sprintf("Allowed %s for %s: %s. Calls outside this selection are denied by the runtime.", group.label, item.Name, names))
	}
	return strings.Join(lines, "\n")
}
