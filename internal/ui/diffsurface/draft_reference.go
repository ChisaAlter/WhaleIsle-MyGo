package diffsurface

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

const maxDiffReferenceLines = 200

type patchDraftLine struct {
	number int
	before bool
	marker byte
	text   string
}

func unifiedDraftLine(line diffLine) patchDraftLine {
	switch line.Kind {
	case diffLineAdd:
		return patchDraftLine{line.NewNumber, false, '+', line.Text}
	case diffLineDel:
		return patchDraftLine{line.OldNumber, true, '-', line.Text}
	case diffLineContext:
		if line.NewNumber > 0 {
			return patchDraftLine{line.NewNumber, false, ' ', line.Text}
		}
		return patchDraftLine{line.OldNumber, true, ' ', line.Text}
	default:
		return patchDraftLine{}
	}
}

func splitDraftLine(raw string, number int, before bool) patchDraftLine {
	if len(raw) == 0 || !strings.ContainsRune(" +-", rune(raw[0])) {
		return patchDraftLine{}
	}
	return patchDraftLine{number, before, raw[0], raw[1:]}
}

func (line patchDraftLine) path(file *patchFile) string {
	if file == nil {
		return ""
	}
	if line.before && file.OldPath != "" {
		return file.OldPath
	}
	return file.Path
}

type patchDraftAnchor struct {
	file string
	hunk int
	line patchDraftLine
}

type patchDraftReference struct {
	owner, root string
	anchor      *patchDraftAnchor
	status      string
	failed      bool
}

func (ref *patchDraftReference) clear() {
	ref.anchor, ref.status, ref.failed = nil, "", false
}

func (ref *patchDraftReference) bind(m Model) {
	owner := m.DraftReferenceOwner
	if m.OnReferenceToDraft == nil {
		owner = ""
	}
	if ref.owner != owner || ref.root != m.WorkspaceRoot {
		ref.clear()
		ref.owner, ref.root = owner, m.WorkspaceRoot
	}
}

func (ref *patchDraftReference) notify(status string, failed bool) {
	ref.status, ref.failed = status, failed
}

func (ref *patchDraftReference) choose(m Model, item patchListItem, line patchDraftLine, startRange bool) {
	if ref.owner == "" || ref.owner != m.DraftReferenceOwner || ref.root != m.WorkspaceRoot || m.OnReferenceToDraft == nil || item.file == nil {
		return
	}
	if ref.anchor == nil && startRange {
		ref.anchor = &patchDraftAnchor{item.file.Path, item.hunk, line}
		ref.notify(word("已选起点，点击同一片段、同一侧的终点。", "Start selected. Choose the end in the same hunk and side."), false)
		return
	}
	lines := []patchDraftLine{line}
	if anchor := ref.anchor; anchor != nil {
		if anchor.file != item.file.Path || anchor.hunk != item.hunk || anchor.line.before != line.before {
			ref.notify(word("请选择同一文件、同一片段、同一侧的行。", "Choose a line on the same side of the same hunk and file."), true)
			return
		}
		lo, hi := min(anchor.line.number, line.number), max(anchor.line.number, line.number)
		if hi-lo >= maxDiffReferenceLines {
			ref.notify(word("每次最多可加入 200 行。", "Add at most 200 lines at a time."), true)
			return
		}
		lines = patchDraftRange(item.file.Rows, item.hunk, lo, hi, line.before)
		if len(lines) == 0 {
			ref.notify(word("这些差异行已不连续，请重新选择。", "Those diff lines are no longer contiguous. Select them again."), true)
			return
		}
	}
	fragment := formatPatchDraftReference(line.path(item.file), lines)
	if err := m.OnReferenceToDraft(fragment); err != nil {
		ref.notify(errcopy.Sentence(err), true)
		return
	}
	ref.anchor = nil
	ref.notify(word("差异行已加入对话草稿", "Diff reference added to the chat draft"), false)
}

func patchDraftRange(rows []patchRow, hunk, lo, hi int, before bool) []patchDraftLine {
	var lines []patchDraftLine
	index := -1
	for _, row := range rows {
		if strings.HasPrefix(row.Meta, "@@") {
			index++
			if index > hunk {
				break
			}
			continue
		}
		if index != hunk {
			continue
		}
		line := splitDraftLine(row.New, row.NewNumber, false)
		if before {
			line = splitDraftLine(row.Old, row.OldNumber, true)
		}
		if line.number >= lo && line.number <= hi {
			if line.number != lo+len(lines) {
				return nil
			}
			lines = append(lines, line)
		}
	}
	if len(lines) != hi-lo+1 {
		return nil
	}
	return lines
}

func fenceForDiffReference(text string, minimum int) string {
	longest, run := 0, 0
	for _, ch := range text {
		if ch == '\x60' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("\x60", max(minimum, longest+1))
}

func formatPatchDraftReference(path string, lines []patchDraftLine) string {
	first, last := lines[0], lines[len(lines)-1]
	numbers := strconv.Itoa(first.number)
	if last.number != first.number {
		numbers += "–" + strconv.Itoa(last.number)
	}
	var code strings.Builder
	for _, line := range lines {
		code.WriteByte(line.marker)
		code.WriteString(strings.ReplaceAll(line.text, "\r", "\\r"))
		code.WriteByte('\n')
	}
	body := code.String()
	side := word("变更后", "after")
	if first.before {
		side = word("变更前", "before")
	}
	if strings.ContainsAny(path, "\r\n\t") {
		path = strconv.Quote(path)
	}
	inline := fenceForDiffReference(path, 1)
	if strings.HasPrefix(path, "\x60") || strings.HasSuffix(path, "\x60") || strings.TrimSpace(path) != path {
		path = " " + path + " "
	}
	fence := fenceForDiffReference(body, 3)
	return "L" + numbers + " " + inline + path + inline + " (" + side + ")\n\n" + fence + "diff\n" + body + fence
}

const diffDraftRefWidth float32 = 20

func patchReferenceControl(c *ui.Context, m Model, view *patchViewState, item patchListItem, line patchDraftLine) func() {
	if view.draftReference.owner == "" || m.OnReferenceToDraft == nil || item.file == nil || item.hunk < 0 || line.number <= 0 || !safePatchPath(line.path(item.file)) {
		return nil
	}
	source := view.source
	return func() {
		ref := &view.draftReference
		label := fmt.Sprintf(word("将变更后第 %d 行加入草稿", "Add after line %d to draft"), line.number)
		if line.before {
			label = fmt.Sprintf(word("将变更前第 %d 行加入草稿", "Add before line %d to draft"), line.number)
		}
		tip := label + "\n" + word("按住 Shift 选择范围起点，或使用右键菜单。", "Shift-click to start a range, or use the context menu.")
		button := coss.Button(c, "+", coss.ButtonOptions{
			Variant: coss.ButtonGhost, Size: coss.ButtonIconXS, Label: label,
			Key: struct{ Before bool }{line.before},
		}).Size(diffDraftRefWidth, diffDraftRefWidth).Padding(0).Shrink(0).Unselectable().Tooltip(tip)
		startByKey := button.Shortcut(ui.Shift, ui.KeyEnter)
		if startByKey || button.Clicked() {
			ref.choose(m, item, line, startByKey || button.ClickModifiers()&ui.Shift != 0)
		}
		button.ContextMenu(func(menu *ui.Menu) {
			if source == view.source && ref.anchor == nil && menu.Item(word("从此行开始选择范围", "Start range at this line")).Chosen() {
				ref.choose(m, item, line, true)
			}
		})
	}
}

func paintDraftReferenceStatus(c *ui.Context, ref *patchDraftReference) {
	if ref.status == "" {
		return
	}
	color := c.Theme().TextMuted
	if ref.failed {
		color = c.Theme().Danger
	}
	ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).Padding(0, design.Sp(3), design.Sp(1), design.Sp(3)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, ref.status).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Role(ui.RoleStatus).TextColor(color).Tooltip(ref.status)
		if ref.anchor != nil && coss.Button(c, word("取消选区", "Cancel range"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Shrink(0).Clicked() {
			ref.clear()
		}
	})
}
