package files

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/filelink"
)

const treeDragAutoExpandDelay = 600 * time.Millisecond

// treeDirDrag is a package-private drag payload for workspace directories.
// Keeping it distinct from filelink.Reference prevents directories from being
// accidentally dropped into the chat composer as @file mentions.
type treeDirDrag struct {
	BindingID     string
	WorkspaceRoot string
	Rel           string
}

func dirDragPayload(m Model, rel string) treeDirDrag {
	return treeDirDrag{
		BindingID:     m.BindingID,
		WorkspaceRoot: m.WorkspaceRoot,
		Rel:           rel,
	}
}

func extractTreeDragSource(m Model, payload any) (rel string, isDir bool, ok bool) {
	switch v := payload.(type) {
	case filelink.Reference:
		if v.BindingID != m.BindingID || v.WorkspaceRoot != m.WorkspaceRoot {
			return "", false, false
		}
		clean := normalizeTreeRel(v.Path)
		if clean == "" {
			return "", false, false
		}
		return clean, false, true
	case treeDirDrag:
		if v.BindingID != m.BindingID || v.WorkspaceRoot != m.WorkspaceRoot {
			return "", false, false
		}
		clean := normalizeTreeRel(v.Rel)
		if clean == "" {
			return "", false, false
		}
		return clean, true, true
	default:
		return "", false, false
	}
}

// canMoveTreeEntry pre-validates whether dragging oldRel onto targetDirRel
// represents a meaningful, non-cyclic move.
func canMoveTreeEntry(oldRel, targetDirRel string) bool {
	src := normalizeTreeRel(oldRel)
	dst := normalizeTreeRel(targetDirRel)
	if src == "" {
		return false
	}
	if treeParentDir(src) == dst {
		return false
	}
	if dst == src || strings.HasPrefix(dst, src+"/") {
		return false
	}
	return true
}

func beginTreeDragFrame(m Model) {
	if m.Tabs != nil {
		m.Tabs.dragHoverSeen = false
	}
}

func endTreeDragFrame(m Model) {
	if m.Tabs != nil && !m.Tabs.dragHoverSeen {
		m.Tabs.dragHoverDir = ""
		m.Tabs.dragHoverSince = time.Time{}
	}
}

func clearTreeDragHover(m Model) {
	if m.Tabs != nil {
		m.Tabs.dragHoverDir = ""
		m.Tabs.dragHoverSince = time.Time{}
		m.Tabs.dragHoverSeen = false
	}
}

func trackTreeDragHoverExpand(c *ui.Context, m Model, dirRel string) {
	if m.Tabs == nil || dirRel == "" || isExpanded(m, dirRel) {
		return
	}
	now := c.Now()
	m.Tabs.dragHoverSeen = true
	if m.Tabs.dragHoverDir != dirRel {
		m.Tabs.dragHoverDir = dirRel
		m.Tabs.dragHoverSince = now
		c.After(treeDragAutoExpandDelay)
		return
	}
	elapsed := now.Sub(m.Tabs.dragHoverSince)
	if elapsed >= treeDragAutoExpandDelay {
		ensureExpandedAncestors(m, dirRel)
		m.Tabs.dragHoverDir = ""
		m.Tabs.dragHoverSince = time.Time{}
		return
	}
	c.After(treeDragAutoExpandDelay - elapsed)
}

// wireTreeDropTarget binds dual-payload (filelink.Reference + treeDirDrag)
// drag-over and drop handling on target for targetDirRel ("" means workspace
// root). It returns true when a valid draggable entry is currently hovering
// over target.
func wireTreeDropTarget(c *ui.Context, m Model, target ui.Element, targetDirRel string, accent ui.Color, allowAutoExpand bool) bool {
	if !canMutateWorkspace(m) {
		return false
	}
	if raw, ok := ui.Drop[any](target); ok {
		clearTreeDragHover(m)
		if oldRel, _, valid := extractTreeDragSource(m, raw); valid && canMoveTreeEntry(oldRel, targetDirRel) {
			moveTreeEntry(m, oldRel, targetDirRel)
		}
	}
	if raw, ok := ui.DragOver[any](target); ok {
		if oldRel, _, valid := extractTreeDragSource(m, raw); valid && canMoveTreeEntry(oldRel, targetDirRel) {
			target.Border(1.5, accent).Background(accent.Alpha(0.12))
			if allowAutoExpand && targetDirRel != "" && !isExpanded(m, targetDirRel) {
				trackTreeDragHoverExpand(c, m, targetDirRel)
			}
			return true
		}
	}
	return false
}
