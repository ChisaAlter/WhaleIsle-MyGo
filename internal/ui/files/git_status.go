package files

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// GitFileStatus is the presentation-layer Git status for a single workspace file.
// Higher enum values indicate higher display priority when aggregating status.
type GitFileStatus uint8

const (
	GitStatusNone GitFileStatus = iota
	GitStatusUntracked
	GitStatusCopied
	GitStatusRenamed
	GitStatusAdded
	GitStatusModified
	GitStatusDeleted
	GitStatusConflict
)

// ParseGitFileStatus maps a single-byte Git status code into GitFileStatus.
func ParseGitFileStatus(code byte) GitFileStatus {
	switch code {
	case 'U', '?':
		return GitStatusUntracked
	case 'C':
		return GitStatusCopied
	case 'R':
		return GitStatusRenamed
	case 'A':
		return GitStatusAdded
	case 'M', 'T':
		return GitStatusModified
	case 'D':
		return GitStatusDeleted
	case '!':
		return GitStatusConflict
	default:
		return GitStatusNone
	}
}

// Letter returns the compact single-letter badge shown in file tree rows.
func (s GitFileStatus) Letter() string {
	switch s {
	case GitStatusModified:
		return "M"
	case GitStatusAdded:
		return "A"
	case GitStatusUntracked:
		return "U"
	case GitStatusDeleted:
		return "D"
	case GitStatusRenamed:
		return "R"
	case GitStatusCopied, GitStatusConflict:
		return "C"
	default:
		return ""
	}
}

// Tooltip returns the localized human-readable description for s.
func (s GitFileStatus) Tooltip() string {
	switch s {
	case GitStatusModified:
		return FilesLocale("git.status.modified")
	case GitStatusAdded:
		return FilesLocale("git.status.added")
	case GitStatusUntracked:
		return FilesLocale("git.status.untracked")
	case GitStatusDeleted:
		return FilesLocale("git.status.deleted")
	case GitStatusRenamed:
		return FilesLocale("git.status.renamed")
	case GitStatusCopied:
		return FilesLocale("git.status.copied")
	case GitStatusConflict:
		return FilesLocale("git.status.conflict")
	default:
		return ""
	}
}

// Color resolves s using semantic theme and design tokens only.
func (s GitFileStatus) Color(c *ui.Context, colors theme.Colors) ui.Color {
	tokens := design.For(c)
	switch s {
	case GitStatusModified:
		return tokens.WarningForeground
	case GitStatusAdded, GitStatusUntracked:
		return tokens.SuccessForeground
	case GitStatusDeleted, GitStatusConflict:
		return chrome.Color(colors.Danger)
	case GitStatusRenamed, GitStatusCopied:
		return chrome.Color(colors.Accent)
	default:
		return chrome.Color(colors.Muted)
	}
}

// GitStatusMap is an immutable, O(1)-lookup projection of file-level Git
// statuses and precomputed ancestor dirty-directory markers for the file tree.
type GitStatusMap struct {
	files     map[string]GitFileStatus
	dirtyDirs map[string]GitFileStatus
}

// NewGitStatusMap constructs a GitStatusMap from workspace-relative path codes
// and precomputes all ancestor dirty directories. Returns nil when raw is empty.
func NewGitStatusMap(raw map[string]byte) *GitStatusMap {
	if len(raw) == 0 {
		return nil
	}
	filesMap := make(map[string]GitFileStatus, len(raw))
	dirtyDirs := make(map[string]GitFileStatus)
	for rawPath, code := range raw {
		st := ParseGitFileStatus(code)
		if st == GitStatusNone {
			continue
		}
		rel := normalizeTreeRel(rawPath)
		if rel == "" {
			continue
		}
		if prev := filesMap[rel]; st > prev {
			filesMap[rel] = st
		}
		for dir := treeParentDir(rel); dir != ""; dir = treeParentDir(dir) {
			if prev := dirtyDirs[dir]; st > prev {
				dirtyDirs[dir] = st
			}
		}
	}
	if len(filesMap) == 0 {
		return nil
	}
	return &GitStatusMap{
		files:     filesMap,
		dirtyDirs: dirtyDirs,
	}
}

// File returns the GitFileStatus for workspace-relative file path rel in O(1).
func (g *GitStatusMap) File(rel string) GitFileStatus {
	if g == nil || len(g.files) == 0 {
		return GitStatusNone
	}
	return g.files[rel]
}

// DirDirty reports whether workspace-relative directory rel contains any
// modified, added, deleted, renamed, copied, conflicted, or untracked descendant.
func (g *GitStatusMap) DirDirty(rel string) bool {
	return g.DirStatus(rel) != GitStatusNone
}

// DirStatus returns the highest-priority descendant status under directory rel.
func (g *GitStatusMap) DirStatus(rel string) GitFileStatus {
	if g == nil || len(g.dirtyDirs) == 0 {
		return GitStatusNone
	}
	return g.dirtyDirs[rel]
}

// Len returns the number of tracked or untracked changed files in the map.
func (g *GitStatusMap) Len() int {
	if g == nil {
		return 0
	}
	return len(g.files)
}

func normalizeTreeRel(rel string) string {
	p := strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.Trim(p, "/")
	return p
}

func treeParentDir(rel string) string {
	if idx := strings.LastIndexByte(rel, '/'); idx > 0 {
		return rel[:idx]
	}
	return ""
}

func paintGitFileStatusBadge(c *ui.Context, m Model, rel string, colors theme.Colors) {
	if m.HostOnly || m.GitStatus == nil {
		return
	}
	st := m.GitStatus.File(rel)
	if st == GitStatusNone {
		return
	}
	letter := st.Letter()
	if letter == "" {
		return
	}
	tip := st.Tooltip()
	badgeColor := st.Color(c, colors)
	ui.Box(c).Width(16).Height(16).Shrink(0).Center().Label(tip).Tooltip(tip).Children(func() {
		ui.Text(c, letter).FontSize(theme.InterfaceSize(11)).Bold().TextColor(badgeColor).SingleLine()
	})
}

func paintGitDirDirtyDot(c *ui.Context, m Model, rel string, colors theme.Colors) {
	if m.HostOnly || m.GitStatus == nil {
		return
	}
	st := m.GitStatus.DirStatus(rel)
	if st == GitStatusNone {
		return
	}
	tip := FilesLocale("git.dirDirty")
	dotColor := st.Color(c, colors)
	ui.Box(c).Width(14).Height(16).Shrink(0).Center().Label(tip).Tooltip(tip).Children(func() {
		ui.Box(c).Width(6).Height(6).Radius(design.RadiusFull).Background(dotColor)
	})
}
