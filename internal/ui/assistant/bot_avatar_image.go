package assistant

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
)

func botAvatarImageImportBlock(c *ui.Context, m BotAvatarModel, eligible bool, fg, muted, accent ui.Color) {
	p := m.State.ImageImport
	if aButton(c, i18n.T(i18n.KeyMiscAssistantChooseLocalAvatarImage), !eligible || p.Busy || p.Ready || m.OnChooseImage == nil).Clicked() {
		m.OnChooseImage()
	}
	ui.Text(c, i18n.T(i18n.KeyW4AssistantOnlyAManuallyChosenLocalJpegPngIsUse)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	if p.Error != nil {
		ui.Text(c, p.Error.SentenceText()).TextColor(accent)
	}
	if !p.Busy && !p.Ready {
		return
	}
	ui.Column(c.Key("avatar-image-crop")).Border(1, accent).Radius(design.RadiusMD).Padding(design.Sp(2.5)).Gap(design.Sp(1.5)).Children(func() {
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantLocalImageCrop)).Bold().TextColor(fg)
		if p.Ready {
			ui.Text(c, fmt.Sprintf("%s · %s · %d bytes · %d×%d", p.Name, p.Format, p.Bytes, p.Width, p.Height)).TextColor(fg).Selectable()
			value := pluginrpc.DshbotAvatarValues{Kind: "image", DataURL: p.Preview, Crop: p.Crop.Shape}
			_ = botAvatarUncachedPreview(c.Key("crop-preview"), value, 192, i18n.T(i18n.KeyMiscAssistantLocalCropPreview), fg, muted)
			ui.Text(c, i18n.T(i18n.KeyW4AssistantUseTheZoomAndXYSlidersThisPassRepla)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			crop := p.Crop
			changed := false
			ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantZoomPercent), crop.Zoom)).TextColor(fg)
			changed = ui.StepSlider(c.Key("crop-zoom"), &crop.Zoom, 1, 3, .01).Label(i18n.Pick("头像裁剪缩放", "Avatar crop zoom")).Disabled(!eligible).Changed() || changed
			ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantHorizontalOffset), crop.X)).TextColor(fg)
			changed = ui.StepSlider(c.Key("crop-x"), &crop.X, 0, 1, .01).Label(i18n.Pick("头像裁剪 X", "Avatar crop X")).Disabled(!eligible).Changed() || changed
			ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantVerticalOffset), crop.Y)).TextColor(fg)
			changed = ui.StepSlider(c.Key("crop-y"), &crop.Y, 0, 1, .01).Label(i18n.Pick("头像裁剪 Y", "Avatar crop Y")).Disabled(!eligible).Changed() || changed
			for _, shape := range []string{"circle", "square"} {
				if aChoice(c, i18n.T(i18n.KeyMiscAssistantCrop)+shape, crop.Shape == shape, !eligible).Clicked() {
					crop.Shape = shape
					changed = true
				}
			}
			if changed && m.OnImageCropChange != nil {
				m.OnImageCropChange(crop)
			}
			if aPrimary(c, i18n.T(i18n.KeyMiscAssistantApplyCropToDraft), !eligible || p.Error != nil || m.OnApplyImageCrop == nil).Clicked() {
				m.OnApplyImageCrop()
			}
		}
		if aButton(c, i18n.T(i18n.KeyMiscAssistantCancelImageSelection), m.OnCancelImageCrop == nil).Clicked() {
			m.OnCancelImageCrop()
		}
	})
}

// Draft/crop/review-after images have no process-wide thumbnail cache. Cancel
// or hide releases their model/source references; only saved images use cache.
func botAvatarUncachedPreview(c *ui.Context, v pluginrpc.DshbotAvatarValues, size float32, label string, fg, muted ui.Color) error {
	if v.Kind != "image" {
		return botAvatarPreview(c, v, size, label, fg, muted)
	}
	bmp, err := botAvatarFrom(draftAvatarMedia, v)
	if err != nil {
		return err
	}
	radius := size * 10 / 64
	if v.Crop == "circle" {
		radius = size / 2
	}
	if bmp == nil {
		ui.Box(c).Size(size, size).Radius(radius).Background(muted.Alpha(.12)).Label(label)
		return nil
	}
	ui.Image(c, bmp).Size(size, size).Fit(ui.Cover).Radius(radius).Label(label)
	return nil
}
