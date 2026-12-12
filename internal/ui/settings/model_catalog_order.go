package settings

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

// A row's key follows the model, not its array index. Newly drafted rows and
// duplicate IDs still get their own key while the user corrects validation.
type modelCatalogRow struct {
	id  string
	key uint64
}

type modelCatalogOrder struct {
	next  uint64
	slots []modelCatalogRow
}

func modelCatalogRowID(raw any) string {
	id, _ := configurationObjectValue(raw)["id"].(string)
	return id
}

func (o *modelCatalogOrder) bind(rows []any) []modelCatalogRow {
	if len(o.slots) == len(rows) {
		unchanged := true
		for i, row := range rows {
			if o.slots[i].id != modelCatalogRowID(row) {
				unchanged = false
				break
			}
		}
		if unchanged {
			return o.slots
		}
	}
	// A catalog reset, discovery selection or Host refresh can replace the
	// array. Keep the identity of surviving rows without borrowing a deleted
	// row's inputs or focus for an unrelated model.
	keys := make(map[string][]uint64, len(o.slots))
	for _, slot := range o.slots {
		keys[slot.id] = append(keys[slot.id], slot.key)
	}
	next := make([]modelCatalogRow, len(rows))
	for i, raw := range rows {
		id := modelCatalogRowID(raw)
		available := keys[id]
		key := o.next
		if len(available) > 0 {
			key = available[0]
			keys[id] = available[1:]
		} else {
			o.next++
		}
		next[i] = modelCatalogRow{id: id, key: key}
	}
	o.slots = next
	return next
}

func moveModelCatalogRow[T any](rows []T, from, to int) []T {
	next := slices.Clone(rows)
	if from < to {
		copy(next[from:to], next[from+1:to+1])
	} else {
		copy(next[to+1:from+1], next[to:from])
	}
	next[to] = rows[from]
	return next
}

// The in-process drag capability belongs to one mounted catalog. A drag from
// an editor that has been closed or replaced cannot reorder the new editor.
type modelCatalogDrag struct {
	owner *modelCatalogOrder
	key   uint64
}

func modelCatalogDropTarget(row ui.Element, owner *modelCatalogOrder, slots []modelCatalogRow, target int, accent ui.Color, move func(int, int)) {
	location := func(drag modelCatalogDrag, after bool) (int, int, bool) {
		if drag.owner != owner {
			return 0, 0, false
		}
		from := slices.IndexFunc(slots, func(s modelCatalogRow) bool { return s.key == drag.key })
		if from < 0 || from == target {
			return 0, 0, false
		}
		to := target
		if after {
			to++
		}
		if from < to {
			to--
		}
		return from, to, from != to
	}
	if drag, over := ui.DragOver[modelCatalogDrag](row); over {
		_, y, _ := row.PointerPosition()
		after := y >= row.Bounds().H/2
		if _, _, ok := location(drag, after); ok {
			row.DrawOver(func(p *ui.Painter, r ui.Rect) {
				y := r.Y
				if after {
					y += r.H - 2
				}
				p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: 2}, accent, 1)
			})
		}
	}
	if drag, _, y, dropped := ui.DropAt[modelCatalogDrag](row); dropped {
		bounds := row.Bounds()
		if from, to, ok := location(drag, y >= bounds.Y+bounds.H/2); ok {
			move(from, to)
		}
	}
}

var modelCatalogGripIcon = ui.MustParseSVG([]byte("<svg viewBox=\"0 0 16 16\" fill=\"currentColor\"><circle cx=\"5.5\" cy=\"4\" r=\"1.2\"/><circle cx=\"10.5\" cy=\"4\" r=\"1.2\"/><circle cx=\"5.5\" cy=\"8\" r=\"1.2\"/><circle cx=\"10.5\" cy=\"8\" r=\"1.2\"/><circle cx=\"5.5\" cy=\"12\" r=\"1.2\"/><circle cx=\"10.5\" cy=\"12\" r=\"1.2\"/></svg>"))

func modelCatalogReorderGrip(c *ui.Context, rowKey string, drag modelCatalogDrag, id string, index, total int, disabled bool, move func(int, int)) {
	label := fmt.Sprintf(providerCopy("调整模型 %s 的顺序（第 %d 项，共 %d 项）", "Reorder model %s (%d of %d)"), id, index+1, total)
	if id == "" {
		label = fmt.Sprintf(providerCopy("调整未命名模型的顺序（第 %d 项，共 %d 项）", "Reorder unnamed model (%d of %d)"), index+1, total)
	}
	help := providerCopy("拖动或按上下方向键调整顺序；按回车打开移动菜单。", "Drag or press Up and Down to reorder; Enter opens move options.")
	grip := coss.Button(c, "", coss.ButtonOptions{
		Variant: coss.ButtonGhost, Size: coss.ButtonIconSM, Key: rowKey + "/reorder", Label: label, Disabled: disabled,
		Content: func() {
			ui.Icon(c, modelCatalogGripIcon).Size(design.IconSM, design.IconSM).TextColor(tk(c).Foreground).PassThrough()
		},
	}).Shrink(0).Tooltip(help).Description(help)
	open := ui.Local(grip, "move-menu", func() bool { return false })
	if disabled {
		*open = false
		return
	}
	grip.Cursor(ui.CursorGrab).Drag(drag)
	ui.DragEnd[modelCatalogDrag](grip)
	grip.HandleInput(func(ev ui.InputEvent) bool {
		if *open || ev.Kind != ui.InputKeyDown || ev.Mods != 0 {
			return false
		}
		switch ev.Key {
		case ui.KeyUp:
			move(index, index-1)
		case ui.KeyDown:
			move(index, index+1)
		default:
			return false
		}
		return true
	})
	choice := coss.MenuLazy(c, grip, open, func() []coss.MenuItem {
		return []coss.MenuItem{
			{ID: "up", Label: providerCopy("上移", "Move up"), Icon: coss.IconChevronUp, Disabled: index == 0},
			{ID: "down", Label: providerCopy("下移", "Move down"), Icon: coss.IconChevronDown, Disabled: index+1 == total},
		}
	}, coss.MenuOptions{Label: label})
	switch choice {
	case "up":
		grip.Focus()
		move(index, index-1)
	case "down":
		grip.Focus()
		move(index, index+1)
	}
}
