package bots

import (
	"fmt"
	"strings"
)

// Pure resolution rules ported from vendor/dshbot/lib/capabilities.js and
// model-policy.js — data-only in this package; enforcement hooks are phase 6b.

// IsMcpTool mirrors isMcp (capabilities.js:9): MCP tools are named `mcp__*`.
func IsMcpTool(name string) bool {
	return strings.HasPrefix(name, "mcp__")
}

func groupSelected(group CapabilityGroup, name string) bool {
	if group.Mode != "selected" {
		return true
	}
	return containsString(group.Names, name)
}

// CapabilityDenial returns the denial reason for one tool call under a bot's
// capability policy, or "" when allowed (capabilities.js capabilityDenial:11).
// The `skill` tool's target skill is checked against the skills group.
func CapabilityDenial(item Item, toolName, skillArgName string) string {
	policy := item.Capabilities
	group := policy.Tools
	if IsMcpTool(toolName) {
		group = policy.MCP
	}
	if !groupSelected(group, toolName) {
		return fmt.Sprintf("Bot capability denied: %s", toolName)
	}
	if toolName == "skill" && !groupSelected(policy.Skills, skillArgName) {
		return fmt.Sprintf("Bot skill denied: %s", skillArgName)
	}
	return ""
}

// ModelSelection resolves the effective model for one bot
// (model-policy.js botModelSelection:4): the bot's own provider+model when
// both are set, otherwise the application default selection. An error results
// when neither provides a complete pair.
func ModelSelection(bot Item, defaultSelection func() Model) (Model, error) {
	selected := defaultSelection()
	if bot.Model.Provider != "" && bot.Model.Model != "" {
		selected = bot.Model
	}
	if selected.Provider == "" || selected.Model == "" {
		return Model{}, fmt.Errorf("no application default model is configured for this Bot")
	}
	out := Model{Provider: selected.Provider, Model: selected.Model}
	if selected.ReasoningEffort != "" {
		out.ReasoningEffort = selected.ReasoningEffort
	}
	return out, nil
}
