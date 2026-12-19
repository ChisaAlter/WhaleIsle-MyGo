package files

import (
	"fmt"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

const (
	quickOpenLineJumpID    = "\x00quick-open-line-jump"
	quickOpenListHeight    = 280
	quickOpenMaxResults    = 100
	quickOpenMRUBoostBase  = 160
	quickOpenMRUBoostDecay = 3
)

var quickOpenLineOnlyPattern = regexp.MustCompile(`(?i)^(?::([1-9][0-9]*)(?::[1-9][0-9]*)?|#L([1-9][0-9]*)(?:-L?[1-9][0-9]*)?)$`)

// QuickOpenQuery is the parsed representation of a Quick Open input string.
type QuickOpenQuery struct {
	Raw      string
	Path     string
	Line     int
	HasLine  bool
	LineOnly bool
}

// ParseQuickOpenQuery splits optional `:line`, `:line:col`, or `#Lline`
// suffixes from a Quick Open query. Pure `:line` or `#Lline` queries set
// LineOnly=true with an empty Path.
func ParseQuickOpenQuery(raw string) QuickOpenQuery {
	trimmed := strings.TrimSpace(raw)
	q := QuickOpenQuery{Raw: raw}
	if trimmed == "" {
		return q
	}
	if match := quickOpenLineOnlyPattern.FindStringSubmatch(trimmed); len(match) == 3 {
		value := match[1]
		if value == "" {
			value = match[2]
		}
		if line, err := strconv.Atoi(value); err == nil && line > 0 {
			q.Line = line
			q.HasLine = true
			q.LineOnly = true
			return q
		}
	}
	if base, line, hasLine := PresentedPath(trimmed); hasLine {
		q.Path = strings.TrimSpace(base)
		q.Line = line
		q.HasLine = true
		return q
	}
	q.Path = trimmed
	return q
}

// QuickOpenView renders the native global Quick Open overlay when State.Open is true.
func QuickOpenView(c *ui.Context, m QuickOpenModel) {
	st := m.State
	if st == nil || !st.Open {
		return
	}
	root := strings.TrimSpace(m.WorkspaceRoot)
	parsed := ParseQuickOpenQuery(st.Query)
	recent := quickOpenRecentPaths(m, root)
	recentRank := make(map[string]int, len(recent))
	for i, rel := range recent {
		recentRank[rel] = i
	}
	openFiles, dirtyFiles := mergeQuickOpenStatuses(m, root)

	var (
		items       []coss.CommandItem
		emptyMsg    string
		searchError string
	)

	switch {
	case root == "":
		ensureQuickOpenSearch(c, m, "", "")
		emptyMsg = i18n.T(i18n.KeyQuickOpenNoWorkspace)
	case parsed.LineOnly:
		ensureQuickOpenSearch(c, m, root, "")
		if m.ActiveFile != "" {
			items = []coss.CommandItem{{
				ID:       quickOpenLineJumpID,
				Label:    fmt.Sprintf(i18n.T(i18n.KeyQuickOpenJumpLineTitle), parsed.Line),
				Subtitle: m.ActiveFile,
				Icon:     coss.IconFile,
			}}
		} else {
			emptyMsg = i18n.T(i18n.KeyQuickOpenJumpLineNoFile)
		}
	case parsed.Path == "":
		ensureQuickOpenSearch(c, m, root, "")
		items = buildQuickOpenItems(recent, i18n.T(i18n.KeyQuickOpenRecentGroup), openFiles, dirtyFiles)
		if len(items) == 0 {
			emptyMsg = i18n.T(i18n.KeyQuickOpenEmpty)
		}
	default:
		ensureQuickOpenSearch(c, m, root, parsed.Path)
		snap := st.Search.View()
		ranked := rankQuickOpenPaths(snap.Paths, snap.Folders, parsed.Path, recentRank)
		if len(ranked) == 0 && snap.Busy {
			// Show instant MRU matches while the debounced workspace walk/search runs.
			ranked = rankQuickOpenPaths(recent, nil, parsed.Path, recentRank)
		}
		items = buildQuickOpenItems(ranked, i18n.T(i18n.KeyQuickOpenResultsGroup), openFiles, dirtyFiles)
		if snap.Problem != nil {
			searchError = errcopy.Sentence(snap.Problem)
		}
		if len(items) == 0 {
			switch {
			case searchError != "":
				emptyMsg = searchError
			case snap.Busy:
				emptyMsg = i18n.T(i18n.KeyQuickOpenSearching)
			default:
				emptyMsg = i18n.T(i18n.KeyQuickOpenEmpty)
			}
		}
	}

	footerLeft := ""
	switch {
	case st.Error != "":
		footerLeft = st.Error
	case parsed.HasLine:
		footerLeft = fmt.Sprintf(i18n.T(i18n.KeyQuickOpenFooterLine), parsed.Line)
	case searchError != "":
		footerLeft = searchError
	}
	footerHints := i18n.T(i18n.KeyQuickOpenFooterHints)

	chosen := coss.CommandPalette(c, &st.Open, &st.Query, items, coss.CommandOptions{
		Key:            "workspace-quick-open",
		Placeholder:    i18n.T(i18n.KeyQuickOpenPlaceholder),
		Empty:          emptyMsg,
		ExternalFilter: true,
		ListHeight:     quickOpenListHeight,
		Footer: func() {
			ui.Text(c, footerLeft).FontSize(design.TextXS.Size).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(c, footerHints).FontSize(design.TextXS.Size).Shrink(0).SingleLine()
		},
	})
	if chosen == "" {
		return
	}
	st.Error = ""
	if chosen == quickOpenLineJumpID {
		if m.OnJumpLine != nil {
			if err := m.OnJumpLine(parsed.Line); err != nil {
				st.Error = errcopy.Sentence(err)
				st.Open = true
			}
		}
		return
	}
	if !quickOpenValidRelPath(chosen) {
		return
	}
	if m.OnOpenFile != nil {
		if err := m.OnOpenFile(chosen, parsed.Line); err != nil {
			st.Error = errcopy.Sentence(err)
			st.Open = true
		}
	}
}

func quickOpenRecentPaths(m QuickOpenModel, root string) []string {
	if root == "" {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	add := func(rel string) {
		rel = strings.TrimSpace(rel)
		if rel == "" || rel == "." || seen[rel] || !quickOpenValidRelPath(rel) {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	if m.Tabs != nil {
		for _, rel := range m.Tabs.RecentPaths(root) {
			add(rel)
		}
	}
	if m.ActiveFile != "" {
		add(m.ActiveFile)
	}
	if len(m.OpenFiles) > 0 {
		extra := make([]string, 0, len(m.OpenFiles))
		for rel, ok := range m.OpenFiles {
			if ok && !seen[rel] {
				extra = append(extra, rel)
			}
		}
		sort.Strings(extra)
		for _, rel := range extra {
			add(rel)
		}
	}
	return out
}

func mergeQuickOpenStatuses(m QuickOpenModel, root string) (open map[string]bool, dirty map[string]bool) {
	open = make(map[string]bool, len(m.OpenFiles))
	dirty = make(map[string]bool, len(m.DirtyFiles))
	if m.Tabs != nil && root != "" {
		tOpen, tDirty := m.Tabs.OpenFileStatuses(root)
		for rel, ok := range tOpen {
			if ok {
				open[rel] = true
			}
		}
		for rel, ok := range tDirty {
			if ok {
				dirty[rel] = true
			}
		}
	}
	for rel, ok := range m.OpenFiles {
		if ok {
			open[rel] = true
		}
	}
	for rel, ok := range m.DirtyFiles {
		if ok {
			dirty[rel] = true
		}
	}
	return open, dirty
}

type scoredQuickOpenPath struct {
	path  string
	score int
}

func rankQuickOpenPaths(paths []string, folders map[string]bool, query string, recentRank map[string]int) []string {
	if len(paths) == 0 {
		return nil
	}
	scored := make([]scoredQuickOpenPath, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, rel := range paths {
		if rel == "" || seen[rel] || folders[rel] || !quickOpenValidRelPath(rel) {
			continue
		}
		seen[rel] = true
		score, ok := quickOpenScorePath(rel, query)
		if !ok {
			continue
		}
		if rank, isRecent := recentRank[rel]; isRecent {
			boost := quickOpenMRUBoostBase - rank*quickOpenMRUBoostDecay
			if boost > 0 {
				score += boost
			}
		}
		scored = append(scored, scoredQuickOpenPath{path: rel, score: score})
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if len(scored[i].path) != len(scored[j].path) {
			return len(scored[i].path) < len(scored[j].path)
		}
		return scored[i].path < scored[j].path
	})
	if len(scored) > quickOpenMaxResults {
		scored = scored[:quickOpenMaxResults]
	}
	out := make([]string, len(scored))
	for i, item := range scored {
		out[i] = item.path
	}
	return out
}

func buildQuickOpenItems(paths []string, group string, openFiles, dirtyFiles map[string]bool) []coss.CommandItem {
	if len(paths) == 0 {
		return nil
	}
	items := make([]coss.CommandItem, 0, len(paths))
	openBadge := i18n.T(i18n.KeyQuickOpenBadgeOpen)
	dirtyBadge := i18n.T(i18n.KeyQuickOpenBadgeDirty)
	for _, rel := range paths {
		norm := strings.ReplaceAll(rel, `\`, "/")
		base := filepath.Base(norm)
		dir := pathpkg.Dir(norm)
		if dir == "." || dir == "/" {
			dir = ""
		}
		badge := ""
		switch {
		case dirtyFiles[rel]:
			badge = dirtyBadge
		case openFiles[rel]:
			badge = openBadge
		}
		items = append(items, coss.CommandItem{
			ID:       rel,
			Label:    base,
			Subtitle: dir,
			Group:    group,
			Icon:     coss.IconFile,
			Shortcut: badge,
		})
	}
	return items
}
