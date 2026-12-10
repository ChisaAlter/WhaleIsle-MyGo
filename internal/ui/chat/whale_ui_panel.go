package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/openui"
	"whaleisle/internal/paths"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

type whalePanelState = openui.PanelState

func whalePanelFor(m Model) *whalePanelState {
	return whalePanelForUI(m, nil)
}

func whalePanelForUI(m Model, invalidate func()) *whalePanelState {
	if m.Snapshot.SelectedID == "" {
		return nil
	}
	scope := "local"
	if m.FeedbackStore != nil && m.FeedbackStore.WhaleUIStorageScope() != "" {
		scope = m.FeedbackStore.WhaleUIStorageScope()
	}
	return openui.DefaultPanels.Get(paths.UserDataDir(), scope, m.Snapshot.SelectedID, invalidate)
}

func whaleUIPanelView(c *ui.Context, m Model) bool {
	p := whalePanelForUI(m, c.Services().Invalidate)
	if p == nil {
		return false
	}
	view := p.View()
	if len(view.Snapshot) == 0 || string(view.Snapshot) == "null" {
		if view.Err != "" {
			ui.Text(c, view.Err).FontSize(12)
			return true
		}
		return false
	}
	palette := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	ui.Row(c).FillWidth().Gap(design.Sp(2)).Children(func() {
		ui.Text(c, whaleLabel("会话面板", "Conversation panel")).FontSize(13)
		if stdButton(c, palette, whaleLabel("折叠 / 展开", "Collapse / expand"), buttonGhost, false).Clicked() {
			p.ToggleCollapsed()
		}
		if stdButton(c, palette, whaleLabel("清空面板", "Clear panel"), buttonGhost, false).Clicked() {
			_ = p.Clear()
		}
	})
	if view.Err != "" {
		ui.Text(c, view.Err).FontSize(12)
	}
	if view.Collapsed {
		return true
	}
	program := "root = Col([Genui(" + string(view.Snapshot) + ")])"
	msg := session.Message{ID: "whale-ui-panel", Role: "assistant"}
	capture := captureWhalePanel(m, p)
	generation := view.Generation
	guarded := func() (*session.ComposerTarget, func() bool, error) {
		target, valid, err := capture()
		if err != nil {
			return nil, nil, err
		}
		return target, func() bool {
			if !valid() {
				return false
			}
			return p.GenerationMatches(generation)
		}, nil
	}
	openUIBlockView(c, m, msg, "whale-ui", program, int(generation), "whale-ui-panel", true, guarded)
	return true
}

func isWhaleAssistantConversation(snap session.ViewState) bool {
	if snap.SelectedID == "" {
		return false
	}
	if strings.HasPrefix(snap.SelectedID, "session-whale-") {
		return true
	}
	for _, item := range snap.Items {
		if item.SessionID == snap.SelectedID {
			return item.Presentation != nil && item.Presentation.Owner == "dsh-whale:assistant"
		}
	}
	return false
}

func whaleEmptyWelcomeView(c *ui.Context, snap session.ViewState, colors theme.Colors, muted ui.Color) {
	title := whaleLabel("鲸鱼娘", "Whale Assistant")
	for _, item := range snap.Items {
		if item.SessionID == snap.SelectedID && item.Presentation != nil && strings.TrimSpace(item.Presentation.Title) != "" {
			title = strings.TrimSpace(item.Presentation.Title)
			break
		}
	}
	subtitle := whaleLabel(
		"我是你的专属桌面助理。在下方输入问题，或让我协助处理工作区任务、定时提醒与工具操作。",
		"Your personal desktop assistant. Ask anything below, or have me help with workspace tasks, schedules, and tools.",
	)
	ui.Column(c.Key("whale-empty-welcome")).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Padding(design.Sp(6)).Gap(design.Sp(2)).Children(func() {
		ui.Text(c, title).FontSize(theme.InterfaceSize(design.TextXL.Size)).FontWeight(design.WeightSemibold).TextColor(theme.Color(colors.FG))
		ui.Text(c, subtitle).FontSize(theme.InterfaceSize(design.TextSM.Size)).TextColor(muted).MaxWidthPercent(70)
	})
}
