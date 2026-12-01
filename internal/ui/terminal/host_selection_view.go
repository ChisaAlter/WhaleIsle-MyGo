package terminal

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/store/hostterminal"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/widgets"
)

func (h *HostState) selectionActions(c *ui.Context, store *hostterminal.Store, v hostterminal.View, session string, actions HostActions) {
	text, selected := h.terminal.SelectionText()
	if !selected || text == "" {
		return
	}
	term, attachment := h.terminal, h.attachment
	valid := func() bool {
		if h.terminal != term || h.attachment != attachment || !store.CanCopySelection(v.Owner, session, v.ActiveID, attachment) {
			return false
		}
		current, ok := term.SelectionText()
		return ok && current == text
	}
	run := func(action func(string) error) {
		if err := ApplyHostSelection(text, valid, action); err != nil {
			h.selectionNotice = errcopy.Sentence(err)
		} else {
			h.selectionNotice = terminalLabel("选区操作已提交", "Selection action requested")
		}
	}
	ui.Row(c).Gap(design.Sp(1)).Children(func() {
		if coss.Button(c, terminalLabel("加入对话", "Add to chat"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Key: "host-quote:" + v.ActiveID + text, Disabled: !actions.CanAddToChat || actions.AddToChat == nil}).Clicked() {
			run(func(text string) error { return actions.AddToChat(FormatSelection(text)) })
		}
		if target, ok := FirstSelectionTarget(text); ok {
			label := terminalLabel("打开路径", "Open path")
			if target.URL {
				label = terminalLabel("打开链接", "Open link")
			}
			if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Key: "host-target:" + v.ActiveID + text, Disabled: actions.OpenTarget == nil}).Clicked() {
				run(func(text string) error { return actions.OpenTarget(text, v.Info.Cwd) })
			}
		}
	})
	widgets.AckLine(c, "host_selection_view:43", h.selectionNotice)
}
