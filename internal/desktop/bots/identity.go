package bots

import (
	"fmt"
	"strings"
)

// Server-owned Bot identity rules ported from vendor/dshbot/lib/bot-identity.js:
// `name` is the stable address; `title` is display-only and never participates
// in routing, uniqueness checks, or mention parsing.

// StableBotName is the routing address of a bot (bot-identity.js:14).
func StableBotName(bot *Item) string {
	if bot == nil {
		return ""
	}
	return strings.TrimSpace(bot.Name)
}

// BotDisplayName resolves the display label; rooms have no independent title
// in the server contract (bot-identity.js:22).
func BotDisplayName(bot *Item, fallback string) string {
	if fallback == "" {
		fallback = "Bot"
	}
	name := StableBotName(bot)
	if bot != nil && bot.Kind != "room" {
		if title := strings.TrimSpace(bot.Title); title != "" {
			return title
		}
	}
	if name != "" {
		return name
	}
	return fallback
}

// DisplayNameForBotID resolves a catalog id to its display name
// (bot-identity.js:36).
func DisplayNameForBotID(items []Item, id, fallback string) string {
	if fallback == "" {
		fallback = "Bot"
	}
	for i := range items {
		if items[i].ID == id {
			return BotDisplayName(&items[i], fallback)
		}
	}
	if strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return fallback
}

// DirectoryBotLabel keeps the stable address visible whenever a custom title
// could otherwise be mistaken for the routing name (bot-identity.js:46).
func DirectoryBotLabel(bot *Item) string {
	id := ""
	if bot != nil {
		id = strings.TrimSpace(bot.ID)
	}
	display := BotDisplayName(bot, id)
	if display == "" {
		display = "Bot"
	}
	name := StableBotName(bot)
	if id == "" {
		id = name
	}
	if display != name && name != "" {
		return fmt.Sprintf("%s (name: %s; id: %s)", display, name, id)
	}
	return fmt.Sprintf("%s (id: %s)", display, id)
}
