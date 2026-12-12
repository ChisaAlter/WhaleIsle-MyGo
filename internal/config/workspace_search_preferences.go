package config

import (
	"slices"
	"strings"
)

const WorkspaceSearchRuleLimit = 64

type WorkspaceSearchRule struct {
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
}

type WorkspaceFileSearchPreferences struct {
	// Nil means product defaults; an explicit empty list means exclude none
	// of these optional paths. The Host's mandatory safety boundary remains.
	Rules           []WorkspaceSearchRule `json:"rules"`
	IncludeHidden   bool                  `json:"includeHidden,omitempty"`
	IgnoreGitignore bool                  `json:"ignoreGitignore,omitempty"`
}

func DefaultWorkspaceSearchRules() []WorkspaceSearchRule {
	paths := [...]string{".git", ".hg", ".next", ".pnpm-store", ".svn", ".turbo", ".yarn", "build", "coverage", "dist", "node_modules",
		".DS_Store", ".Spotlight-V100", ".Trashes", ".fseventsd", "Thumbs.db", "desktop.ini", "$RECYCLE.BIN", "System Volume Information"}
	out := make([]WorkspaceSearchRule, 0, len(paths))
	for _, name := range paths {
		out = append(out, WorkspaceSearchRule{Path: name, Enabled: true})
	}
	return out
}

// WorkspaceSearchRulePath accepts a literal workspace-relative name/path, not
// a glob, absolute path or traversal. Rules only exclude; they grant no access.
func WorkspaceSearchRulePath(raw string) (string, bool) {
	v := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for strings.HasPrefix(v, "./") {
		v = strings.TrimSpace(v[2:])
	}
	if v == "" || len(v) > 256 || strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~") ||
		strings.ContainsAny(v, "\x00:*?[]{}!<>|\r\n") {
		return "", false
	}
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == '/' })
	for _, p := range parts {
		if p == "." || p == ".." {
			return "", false
		}
	}
	return strings.Join(parts, "/"), len(parts) != 0
}

func CloneWorkspaceFileSearchPreferences(in map[string]WorkspaceFileSearchPreferences) map[string]WorkspaceFileSearchPreferences {
	if in == nil {
		return nil
	}
	out := make(map[string]WorkspaceFileSearchPreferences, len(in))
	for key, p := range in {
		out[key] = p.Canonical()
	}
	return out
}

func (p WorkspaceFileSearchPreferences) RuleList() []WorkspaceSearchRule {
	if p.Rules == nil {
		return DefaultWorkspaceSearchRules()
	}
	return slices.Clone(p.Rules)
}

func (p WorkspaceFileSearchPreferences) Canonical() WorkspaceFileSearchPreferences {
	if p.Rules == nil {
		return p
	}
	items := make([]WorkspaceSearchRule, 0, min(len(p.Rules), WorkspaceSearchRuleLimit))
	seen := make(map[string]bool)
	for _, item := range p.Rules {
		path, ok := WorkspaceSearchRulePath(item.Path)
		if !ok || seen[path] {
			continue
		}
		seen[path] = true
		items = append(items, WorkspaceSearchRule{Path: path, Enabled: item.Enabled})
		if len(items) == WorkspaceSearchRuleLimit {
			break
		}
	}
	if slices.Equal(items, DefaultWorkspaceSearchRules()) {
		items = nil
	}
	p.Rules = items
	return p
}
