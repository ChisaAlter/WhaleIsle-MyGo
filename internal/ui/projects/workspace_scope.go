package projects

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// WorkspaceScope belongs to one rendered Project conversation. A nil return
// action means there is no verified ordinary conversation to switch to.
type WorkspaceScope struct {
	SessionID, WorkspaceTitle string
	OnReturn                  func()
}

func ConversationWorkspaceScope(c *ui.Context, m Model, sessionID string, width float32) {
	scope := m.WorkspaceScope
	if scope == nil || sessionID == "" || scope.SessionID != sessionID {
		return
	}
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	layout := ui.Row(c.Key("project-workspace-scope")).AlignItems(ui.Center)
	if width < 440 {
		layout = ui.Column(c.Key("project-workspace-scope-narrow")).AlignItems(ui.Start)
	}
	layout.FillWidth().MinWidth(0).Shrink(0).Gap(design.Sp(1.5)).Padding(design.Sp(2), design.Sp(4)).Children(func() {
		ui.Column(c).Grow(1).FillWidth().MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
			ui.Text(c, tr("Project 资料", "Project materials")).FontSize(theme.InterfaceSize(13)).FontWeight(design.WeightMedium).TextColor(chrome.Color(colors.FG))
			hint := tr("此处显示独立的项目资料，不是工作区的文件。", "These Project materials are separate from your workspace files.")
			if scope.OnReturn == nil {
				hint = tr("此处仅显示项目资料。未找到对应的工作区会话，可以从侧栏选择工作区。", "Only Project materials are shown here. No matching workspace conversation is available. Choose a workspace in the sidebar.")
			}
			ui.Text(c, hint).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(12)).TextColor(chrome.Color(colors.Muted))
		})
		if scope.OnReturn == nil {
			return
		}
		button := coss.Button(c, tr("返回工作区", "Back to Workspace"), coss.ButtonOptions{
			Key: "project-return-to-workspace", Variant: coss.ButtonOutline, Size: coss.ButtonSM,
		}).Shrink(0)
		if scope.WorkspaceTitle != "" {
			button.Tooltip(scope.WorkspaceTitle)
		}
		if button.Clicked() {
			scope.OnReturn()
		}
	})
}
