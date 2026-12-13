package assistant

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/avatarimage"
	"whaleisle/internal/desktop/pluginrpc"
	dshbotstore "whaleisle/internal/store/dshbot"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

func botAvatarAcknowledgement() string {
	return i18n.T(i18n.KeyMiscAssistantIUnderstandAvatarReplacementPresenta)
}

type BotAvatarModel struct {
	OnChooseImage, OnApplyImageCrop, OnCancelImageCrop            func()
	OnImageCropChange                                             func(avatarimage.Crop)
	State                                                         dshbotstore.AvatarSnapshot
	HostLabel                                                     string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard, OnAdopt func()
	OnChange                                                      func(pluginrpc.DshbotAvatarValues)
	OnAcknowledge                                                 func(bool)
}

func botAvatarBlock(c *ui.Context, m BotAvatarModel, blocked bool, fg, muted, accent ui.Color) {
	if m.OnRefresh == nil {
		return
	}
	s := m.State
	blocked = blocked || s.Busy
	ui.Column(c.Key("bot-avatar")).Gap(design.Sp(1.75)).Children(func() {
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantPersonalBotAvatar)).FontSize(fonttheme.InterfaceSize(13)).Bold().TextColor(fg)
		ui.Text(c, i18n.T(i18n.KeyW4AssistantTheOriginalEightShapesByElevenColours)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		if aButton(c, i18n.T(i18n.KeyMiscAssistantRefreshAvatar), blocked || s.Scope.BotID == "" || s.ImageImport.Busy || s.ImageImport.Ready).Clicked() {
			m.OnRefresh()
		}
		if s.Error != nil {
			ui.Text(c, s.Error.SentenceText()).TextColor(accent).Selectable()
		}
		widgets.AckLine(c, "bot_avatar:43", s.Notice)
		for _, warning := range s.Warnings {
			ui.Text(c, i18n.Pick("Host 警告：", "Host warning: ")+warning).TextColor(accent).Selectable()
		}
		if !s.Loaded {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantReadBackBeforeSaving)).TextColor(muted)
		}
		if s.Status.Bot.ID == "" {
			return
		}
		current, err := pluginrpc.DshbotAvatarValue(s.Status)
		if err != nil {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantUnsupportedAvatarUseBotWeb)).TextColor(accent)
			return
		}
		ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantSavedAvatarDetail), m.HostLabel, s.Status.Bot.ID, s.Status.Bot.SessionID, s.Status.Revision, botAvatarSummary(current))).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
		previewErr := botAvatarPreview(c.Key("saved-avatar"), current, 64, i18n.T(i18n.KeyMiscAssistantSavedAvatarPreview), fg, muted)
		if previewErr != nil {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantExistingImageUnavailablePreservedUse)).TextColor(accent)
		}
		if !s.Writable {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantWriteAuthorityUnavailable)).TextColor(accent)
		}
		if s.Status.WriteError != "" {
			ui.Text(c, s.Status.WriteError).TextColor(accent).Selectable()
		}
		editable := !blocked && s.Loaded && s.Writable && s.Status.WriteError == "" && !s.Uncertain && s.Review == nil && previewErr == nil
		botAvatarImageImportBlock(c.Key("image-import"), m, editable, fg, muted, accent)
		editable = editable && !s.ImageImport.Busy && !s.ImageImport.Ready
		if current.Kind == "image" {
			ui.Text(c, i18n.T(i18n.KeyW4AssistantTheExistingImageStaysUnchangedAReplace)).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent)
		}
		draft := s.Draft
		color, shape := "ink", "circle"
		if draft.Kind == "blob" {
			color, shape = draft.Color, draft.Shape
		}
		shapes := pluginrpc.DshbotAvatarShapes()
		for row := 0; row < len(shapes); row += 4 {
			ui.Row(c.Key(fmt.Sprintf("shapes-%d", row))).Gap(design.Sp(1.5)).Children(func() {
				for _, choice := range shapes[row:min(row+4, len(shapes))] {
					v := pluginrpc.DshbotAvatarValues{Kind: "blob", Shape: choice, Color: color}
					ui.Column(c.Key("shape-" + choice)).Gap(design.Sp(0.5)).Children(func() {
						botAvatarDrawBlob(c, v, 40, "shape preview "+choice, fg, muted)
						if aChoice(c, i18n.T(i18n.KeyMiscAssistantShape)+choice, draft.Kind == "blob" && draft.Shape == choice, !editable).Clicked() && m.OnChange != nil {
							m.OnChange(v)
						}
					})
				}
			})
		}
		colors := pluginrpc.DshbotAvatarColors()
		for row := 0; row < len(colors); row += 4 {
			ui.Row(c.Key(fmt.Sprintf("colors-%d", row))).Gap(design.Sp(1.5)).Children(func() {
				for _, choice := range colors[row:min(row+4, len(colors))] {
					v := pluginrpc.DshbotAvatarValues{Kind: "blob", Shape: shape, Color: choice}
					ui.Column(c.Key("color-" + choice)).Gap(design.Sp(0.5)).Children(func() {
						botAvatarDrawBlob(c, v, 32, "color preview "+choice, fg, muted)
						if aChoice(c, i18n.T(i18n.KeyMiscAssistantColor)+choice, draft.Kind == "blob" && draft.Color == choice, !editable).Clicked() && m.OnChange != nil {
							m.OnChange(v)
						}
					})
				}
			})
		}
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantDraft)+botAvatarSummary(draft)).TextColor(fg).Selectable()
		_ = botAvatarUncachedPreview(c.Key("draft-avatar"), draft, 64, i18n.T(i18n.KeyMiscAssistantDraftAvatarPreview), fg, muted)
		if draft.Kind == "image" {
			for _, crop := range []string{"circle", "square"} {
				if aChoice(c, i18n.T(i18n.KeyMiscAssistantDraftImageCrop)+crop, draft.Crop == crop, !editable).Clicked() && m.OnChange != nil {
					next := draft
					next.Crop = crop
					m.OnChange(next)
				}
			}
		}
		if aButton(c, i18n.T(i18n.KeyMiscAssistantDiscardAvatarDraft), !editable || !s.Dirty).Clicked() && m.OnDiscard != nil {
			m.OnDiscard()
		}
		if aPrimary(c, i18n.T(i18n.KeyMiscAssistantReviewAvatar), !editable || !s.Dirty).Clicked() && m.OnReview != nil {
			m.OnReview()
		}
		if s.Candidate && aPrimary(c, i18n.T(i18n.KeyMiscAssistantAdoptMatchingAvatarReadback), blocked || previewErr != nil).Clicked() && m.OnAdopt != nil {
			m.OnAdopt()
		}
		if s.Review == nil {
			return
		}
		r := s.Review
		cmd := r.Command
		before, _ := pluginrpc.DshbotAvatarValue(cmd.Expected)
		ui.Column(c.Key("bot-avatar-confirmation")).Border(1, accent).Radius(design.RadiusMD).Padding(design.Sp(2.5)).Gap(design.Sp(1.5)).Children(func() {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantConfirmAvatarReplacement)).Bold().TextColor(fg)
			ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantBeforeAvatarDetail), m.HostLabel, cmd.Expected.Bot.ID, cmd.Expected.Bot.SessionID, cmd.Expected.Revision, botAvatarSummary(before))).TextColor(fg).Selectable()
			beforeErr := botAvatarPreview(c.Key("before-avatar"), before, 72, i18n.T(i18n.KeyMiscAssistantBeforeAvatarPreview), fg, muted)
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantAfter)+botAvatarSummary(cmd.Values)).TextColor(fg).Selectable()
			afterErr := botAvatarUncachedPreview(c.Key("after-avatar"), cmd.Values, 72, i18n.T(i18n.KeyMiscAssistantAfterAvatarPreview), fg, muted)
			if before.Kind == "image" && cmd.Values.Kind == "blob" {
				ui.Text(c, i18n.T(i18n.KeyW4AssistantTheBlobAboveReplacesTheCurrentInlineI)).TextColor(accent)
			}
			if cmd.Values.Kind == "image" {
				ui.Text(c, i18n.T(i18n.KeyW4AssistantAfterYouConfirmTheSaveTheInlineDataU)+m.HostLabel+i18n.T(i18n.KeyW4AssistantANewlyImportedImageBecomesA192pxJpeg)).TextColor(accent).Selectable()
			}
			ui.Text(c, i18n.T(i18n.KeyW4AssistantBotUpdateWritesAuditRecordsUpdatesThe)).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent)
			ui.Text(c, i18n.T(i18n.KeyW4AssistantABusyOrColdSessionMaySyncAtALaterI2)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyW4AssistantKeepsTheNameTitleDescriptionModelWorks), botCapabilityProfileText(cmd.Expected, "workspaceId"), botCapabilityProfileText(cmd.Expected, "model"))).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
			ack := r.Acknowledged
			if aCheckbox(c, &ack, botAvatarAcknowledgement(), blocked).Changed() && m.OnAcknowledge != nil {
				m.OnAcknowledge(ack)
			}
			if aButton(c, i18n.T(i18n.KeyMiscAssistantCancelAvatarSave), blocked).Clicked() && m.OnDismiss != nil {
				m.OnDismiss()
			}
			if aPrimary(c, i18n.T(i18n.KeyMiscAssistantConfirmAvatarSave), blocked || !s.Loaded || !s.Writable || !r.Acknowledged || beforeErr != nil || afterErr != nil).Clicked() && m.OnConfirm != nil {
				m.OnConfirm()
			}
		})
	})
}
