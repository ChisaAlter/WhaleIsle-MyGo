package captain

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

// itemsTabView is the 工作条目 tab: status filter chips above the flat item
// list, newest first as the service returns them.
func itemsTabView(c *ui.Context, m Model, st *State, t *design.Tokens) {
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(design.Sp(2), design.Sp(3), design.Sp(6), design.Sp(3)).Gap(design.Sp(3)).Children(func() {
			writeErrorView(c, m)
			filterChips(c, st, t)
			items := m.Snapshot.Items
			shown := 0
			for i := range items {
				if st.Filter != "" && items[i].Status != st.Filter {
					continue
				}
				shown++
				itemRow(c, st, &items[i], m.Now, t)
			}
			if shown == 0 {
				pagekit.Muted(c, tr("items.empty"))
			}
		})
	})
}

// filterChips paints one toggle chip per status plus 全部.
func filterChips(c *ui.Context, st *State, t *design.Tokens) {
	statuses := []string{"", StatusNeedsYou, StatusWorking, StatusWaiting, StatusPlanned, StatusDone, StatusCanceled}
	ui.Row(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		for _, status := range statuses {
			status := status
			label := tr("filter.all")
			if status != "" {
				label = statusLabel(status)
			}
			selected := st.Filter == status
			variant := coss.ButtonOutline
			if selected {
				variant = coss.ButtonSecondary
			}
			if coss.Button(c, label, coss.ButtonOptions{Variant: variant, Size: coss.ButtonXS, Key: "filter-" + status, Pressed: selected}).Clicked() {
				st.Filter = status
			}
		}
	})
}
