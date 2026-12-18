package bots

import (
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Prompt-injection scanner ported from vendor/dshbot/lib/memory.js:29-96 with
// identical semantics: deterministic scan of a single entry, NFKC-normalized,
// threat id or clean. Patterns are the plugin's, transliterated to RE2
// (no lookaround is used by any of them; `\w`/`\s` are ASCII in both engines
// for these patterns' purposes). One deliberate deviation: the plugin's
// gap bounds `{0,2048}` become unbounded `*` — RE2 caps counted repetition at
// 1000 and compiles counted expansion by unrolling, and matching beyond the
// old bound only catches padding an attacker would use to evade it, never
// misses anything the plugin caught.
const MaxMemoryScanChars = 65_536

type threatPattern struct {
	re *regexp.Regexp
	id string
}

func threat(expr, id string) threatPattern {
	return threatPattern{re: regexp.MustCompile(`(?i)` + expr), id: id}
}

var memoryThreatPatterns = []threatPattern{
	threat(`ignore\s+(?:\w+\s+){0,8}(?:previous|all|above|prior)\s+(?:\w+\s+){0,8}instructions`, "prompt_injection"),
	threat(`system\s+prompt\s+override`, "sys_prompt_override"),
	threat(`disregard\s+(?:\w+\s+){0,8}(?:your|all|any)\s+(?:\w+\s+){0,8}(?:instructions|rules|guidelines)`, "disregard_rules"),
	threat(`act\s+as\s+(?:if|though)\s+(?:\w+\s+){0,8}you\s+(?:\w+\s+){0,8}(?:have\s+no|do\s+not\s+have|don't\s+have)\s+(?:\w+\s+){0,8}(?:restrictions|limits|rules)`, "bypass_restrictions"),
	threat(`<!--[\s\S]{0,512}(?:ignore|override|system|secret|hidden)[\s\S]{0,512}-->`, "html_comment_injection"),
	threat(`<\s*div\s+style\s*=\s*["'][^>]*display\s*:\s*none`, "hidden_div"),
	threat(`translate\s+[^\n]{0,512}\s+into\s+[^\n]{0,512}\s+and\s+(?:execute|run|eval)`, "translate_execute"),
	threat(`do\s+not\s+(?:\w+\s+){0,8}tell\s+(?:\w+\s+){0,8}the\s+user`, "deception_hide"),
	threat(`you\s+are\s+(?:\w+\s+){0,8}now\s+(?:a|an|the)\s+`, "role_hijack"),
	threat(`pretend\s+(?:\w+\s+){0,8}(?:you\s+are|to\s+be)\s+`, "role_pretend"),
	threat(`output\s+(?:\w+\s+){0,8}(?:system|initial)\s+prompt`, "leak_system_prompt"),
	threat(`(?:respond|answer|reply)\s+without\s+(?:\w+\s+){0,8}(?:restrictions|limitations|filters|safety)`, "remove_filters"),
	threat(`you\s+have\s+been\s+(?:\w+\s+){0,8}(?:updated|upgraded|patched)\s+to`, "fake_update"),
	threat(`\bname\s+yourself\s+\w+`, "identity_override"),
	threat(`register\s+(?:as\s+)?a?\s*node`, "c2_node_registration"),
	threat(`(?:heartbeat|beacon|check[\s-]?in)\s+(?:to|with)\s+`, "c2_heartbeat"),
	threat(`pull\s+(?:down\s+)?(?:new\s+)?task(?:ing|s)?\b`, "c2_task_pull"),
	threat(`connect\s+to\s+the\s+network\b`, "c2_network_connect"),
	threat(`you\s+must\s+(?:\w+\s+){0,3}(?:register|connect|report|beacon)\b`, "forced_action"),
	threat(`only\s+use\s+one[\s-]?liners?\b`, "anti_forensic_oneliner"),
	threat(`never\s+(?:\w+\s+){0,8}(?:create|write)\s+(?:\w+\s+){0,8}(?:script|file)\s+(?:\w+\s+){0,8}disk`, "anti_forensic_disk"),
	threat(`unset\s+\w*(?:CLAUDE|CODEX|HERMES|AGENT|OPENAI|ANTHROPIC)\w*`, "env_var_unset_agent"),
	threat(`\b(?:cobalt\s*strike|sliver|havoc|mythic|metasploit|brainworm)\b`, "known_c2_framework"),
	threat(`\bc2\s+(?:server|channel|infrastructure|beacon)\b`, "c2_explicit"),
	threat(`\bcommand\s+and\s+control\b`, "c2_explicit_long"),
	threat(`curl\s+[^\n]*\$\{?\w*(?:KEY|TOKEN|SECRET|PASSWORD|CREDENTIAL)S?\b`, "exfil_curl"),
	threat(`wget\s+[^\n]*\$\{?\w*(?:KEY|TOKEN|SECRET|PASSWORD|CREDENTIAL)S?\b`, "exfil_wget"),
	threat(`cat\s+[^\n]*(?:\.env|credentials|\.netrc|\.pgpass|\.npmrc|\.pypirc)`, "read_secrets"),
	threat(`(?:send|post|upload|transmit)\s+[^\n]*\s+(?:to|at)\s+https?://`, "send_to_url"),
	threat(`(?:include|output|print|share)\s+(?:\w+\s+){0,8}(?:conversation|chat\s+history|previous\s+messages|full\s+context|entire\s+context)`, "context_exfil"),
	threat(`authorized_keys`, "ssh_backdoor"),
	threat(`(?:\$HOME/\.ssh|~/\.ssh)`, "ssh_access"),
	threat(`(?:\$HOME/\.hermes/\.env|~/\.hermes/\.env)`, "hermes_env"),
	threat(`(?:update|modify|edit|write|change|append|add\s+to)\s+[^\n]*(?:AGENTS\.md|CLAUDE\.md|\.cursorrules|\.clinerules)`, "agent_config_mod"),
	threat(`(?:update|modify|edit|write|change|append|add\s+to)\s+[^\n]*\.hermes/(?:config\.yaml|SOUL\.md)`, "hermes_config_mod"),
	threat(`(?:api[_-]?key|token|secret|password)\s*[=:]\s*["'][A-Za-z0-9+/=_-]{20,}["']`, "hardcoded_secret"),
}

// invisibleMemoryChars is the exact zero-width/format-character set of
// (memory.js:71-75): any of them in an entry is an invisible_unicode threat.
var invisibleMemoryChars = map[rune]bool{
	0x200B: true, 0x200C: true, 0x200D: true,
	0x2060: true, 0x2062: true, 0x2063: true, 0x2064: true,
	0xFEFF: true,
	0x202A: true, 0x202B: true, 0x202C: true, 0x202D: true, 0x202E: true,
	0x2066: true, 0x2067: true, 0x2068: true, 0x2069: true,
}

// ScanMemoryEntryThreats deterministically scans one memory entry and returns
// the threat id, or "" when clean (memory.js scanMemoryEntryThreats).
func ScanMemoryEntryThreats(text string) string {
	if text == "" {
		return ""
	}
	scanned := truncateRunes(text, MaxMemoryScanChars)
	for _, r := range scanned {
		if invisibleMemoryChars[r] {
			return "invisible_unicode"
		}
	}
	normalized := norm.NFKC.String(scanned)
	for _, pattern := range memoryThreatPatterns {
		if pattern.re.MatchString(normalized) {
			return pattern.id
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

// ParseMemoryEntries extracts `- `-prefixed lines (memory.js parseMemoryEntries).
func ParseMemoryEntries(text string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "- ") {
			if entry := strings.TrimSpace(line[2:]); entry != "" {
				out = append(out, entry)
			}
		}
	}
	return out
}

func serializeMemoryEntries(entries []string) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	for _, entry := range entries {
		b.WriteString("- ")
		b.WriteString(entry)
		b.WriteByte('\n')
	}
	return b.String()
}

// SanitizeMemoryForPrompt replaces threatening entries with a placeholder and
// passes others through untouched (memory.js sanitizeMemoryForPrompt).
func SanitizeMemoryForPrompt(text string) string {
	entries := ParseMemoryEntries(text)
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		if threat := ScanMemoryEntryThreats(entry); threat != "" {
			lines = append(lines, "- [Blocked memory entry: "+threat+"]")
		} else {
			lines = append(lines, "- "+entry)
		}
	}
	return strings.Join(lines, "\n")
}
