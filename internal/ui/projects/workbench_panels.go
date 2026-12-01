package projects

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
	fonttheme "whaleisle/internal/ui/theme"
)

func workbenchLibraryView(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ui.Text(c, tr("资料", "Library")).Padding(12, 12).FontSize(fonttheme.InterfaceSize(14))
}

func workbenchMemoryView(c *ui.Context, m Model, o *ObserverState, p projectflow.Project) {
	ui.Text(c, tr("记忆", "Memory")).Padding(12, 12).FontSize(fonttheme.InterfaceSize(14))
}
