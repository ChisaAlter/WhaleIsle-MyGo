package im

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/imonboard"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// Match the existing standalone IM workspace/preset controls on each original
// channel card, using this page's captured channel scope and Bot identity.
func channelBindingControls(c *ui.Context, m Model, v imonboard.View, b imonboard.Bot, disabled bool, fg, muted ui.Color) {
	s := &m.Store.Onboarding
	disabled = disabled || v.Provision.AttemptID != ""
	ui.Text(c, i18n.T(i18n.KeyMiscImWorkspace)+b.Workspace).TextColor(muted).Selectable()
	workspace := b.Workspace
	if draft, ok := v.WorkspaceDrafts[b.BotID]; ok {
		workspace = draft
	}
	if coss.Input(c.Key("channel-workspace"), &workspace, coss.InputOptions{Label: channelText("工作区路径", "Workspace path"), Disabled: disabled}).Changed() {
		s.EditWorkspace(v.Scope, b.BotID, workspace)
	}
	botWorkspacePicker(c.Key("workspace/"+b.BotID+"/"+fmt.Sprint(v.Scope)), m, v, b, disabled, fg, muted)
	inherit := i18n.T(i18n.KeyMiscImHostDefault)
	labels := []string{inherit}
	ids := map[string]string{inherit: ""}
	selected := inherit
	available := b.AgentPreset == ""
	for i, preset := range v.Presets {
		label := fmt.Sprintf("%d · %s (%s)", i+1, preset.Label, preset.ID)
		labels = append(labels, label)
		ids[label] = preset.ID
		if b.AgentPreset == preset.ID {
			selected, available = label, true
		}
	}
	if !available {
		selected = b.AgentPreset + " / Unavailable"
		labels = append(labels, selected)
		ids[selected] = b.AgentPreset
		ui.Text(c, i18n.T(i18n.KeyMiscImCurrentPresetUnavailable)).TextColor(muted)
	}
	ui.Text(c, channelText("智能体预设", "Agent Preset")).TextColor(fg)
	opts := make([]coss.SelectOption, len(labels))
	for i, label := range labels {
		opts[i] = coss.SelectOption{Value: label, Label: label}
	}
	coss.Select(c.Key("channel-preset"), &selected, opts, coss.SelectOptions{Disabled: disabled}).FillWidth().OnChange(func() {
		if id, ok := ids[selected]; ok && id != b.AgentPreset {
			s.SaveAgentPreset(v.Scope, b.BotID, id)
		}
	})
	ui.Text(c, i18n.T(i18n.KeyMiscImAppliesToNewSessionsSendNewToSwit)).FontSize(theme.InterfaceSize(11)).TextColor(muted)
}
