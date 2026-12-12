package remote

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/state"
	"whaleisle/internal/store/phonedevices"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

// PhoneDevicesModel is the render-ready phone-pairing status. It contains no
// tokens, pairing secrets, online state, or wire-revoke action.
type PhoneDevicesModel struct {
	Loaded        bool
	Status        phonedevices.PhonePairingStatus
	Error         *state.Fault
	Notice        string
	NoticeKey     string
	OnForgetLocal func(id string)
}

// PhoneDeviceEditor owns the transient local-forget confirmation state.
type PhoneDeviceEditor struct {
	PendingForget string
}

// PhoneForgetLocalNotice is the success copy for the only supported mutation:
// a local credentials edit, never a live revoke.
func PhoneForgetLocalNotice() string {
	return label(
		"已忘记本机记录。此更改只影响本机凭据，不会断开任何手机。",
		"Local record forgotten. This change only affects this computer's credentials and does not disconnect any phone.")
}

func viewConnectionSecurityCard(c *ui.Context, m Model, border ui.Color) {
	explanation := NativeTransportExplanation()
	muted := c.Theme().TextMuted
	toolsCard(c, "remote-connection-security-card", border, func() {
		cardTitle(c, explanation.Title, nil)
		for _, text := range []string{explanation.SSHChannel, explanation.PairingBoundary, explanation.SSHDeletion} {
			ui.Text(c, text).FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
		}

		phone := m.PhoneDevices
		if phone.Error != nil {
			ui.Text(c, phone.Error.SentenceText()).FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).TextColor(c.Theme().Danger)
		}
		noticeKey := ""
		if phone.Notice != "" {
			noticeKey = phone.NoticeKey
			if noticeKey == "" {
				noticeKey = phone.Notice
			}
		}
		widgets.AckLineKeyed(c, "phone_card:notice", noticeKey, phone.Notice)
		if !phone.Loaded && phone.Error == nil {
			ui.Text(c, label("正在读取本机遗留记录…", "Reading local leftover records…")).FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			return
		}
		leftovers := phone.Status.Leftovers
		if len(leftovers) == 0 {
			ui.Text(c, label("没有本机遗留记录。", "There are no leftover local records.")).FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			return
		}

		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Children(func() {
			ui.Text(c, label("本地遗留记录", "Leftover local records")).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600)
			ui.Text(c, label(
				"这些记录来自以前的手机配对，只保存在本机凭据中；它们不是在线会话。忘记记录只删除本机条目，不会断开仍绑定到其他桌面配对服务的手机。",
				"These records come from earlier phone pairing and are stored only in this computer's credentials; they are not online sessions. Forgetting a record removes only the local entry and does not disconnect a phone still bound to another desktop's pairing service.")).
				FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
		})
		for index, device := range leftovers {
			index, device := index, device
			viewPhoneLeftoverRow(c, m, device, index, muted)
			if m.PhoneEditor != nil && m.PhoneEditor.PendingForget == device.ID && device.ID != "" {
				forgetPhoneRecordConfirm(c, m, device, index, muted)
			}
		}
	})
}

func viewPhoneLeftoverRow(c *ui.Context, m Model, device phonedevices.PublicPhoneDevice, index int, muted ui.Color) {
	key := device.ID
	if key == "" {
		key = fmt.Sprintf("unnamed-%d", index)
	}
	ui.Row(c.Key("remote-phone-leftover-"+key)).FillWidth().MinWidth(0).Gap(design.Sp(2)).Padding(design.Sp(1.5), 0).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				title := phoneDeviceDisplayName(device, index)
				ui.Text(c, title).MinWidth(0).SingleLine().Tooltip(title).FontSize(fonttheme.InterfaceSize(13)).FontWeight(600)
				if device.Revoked {
					ui.Text(c, label("已撤销", "Revoked")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				}
			})
			if device.Name != "" && device.ID != "" && device.ID != device.Name {
				ui.Text(c, device.ID).MinWidth(0).SingleLine().Font("monospace").FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			}
		})
		if !device.Revoked && device.ID != "" && m.PhoneDevices.OnForgetLocal != nil {
			if coss.Button(c, label("忘记本机记录", "Forget local record"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM}).Clicked() && m.PhoneEditor != nil {
				m.PhoneEditor.PendingForget = device.ID
			}
		}
	})
}

func phoneDeviceDisplayName(device phonedevices.PublicPhoneDevice, index int) string {
	if name := strings.TrimSpace(device.Name); name != "" {
		return name
	}
	if id := strings.TrimSpace(device.ID); id != "" {
		return id
	}
	return fmt.Sprintf("#%d", index+1)
}

func forgetPhoneRecordConfirm(c *ui.Context, m Model, device phonedevices.PublicPhoneDevice, index int, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	title := phoneDeviceDisplayName(device, index)
	open := true
	ui.DialogBaseWithOptions(c.Key("forget-phone-local-record"), &open, ui.DialogOptions{OnDismiss: func() {
		if m.PhoneEditor != nil {
			m.PhoneEditor.PendingForget = ""
		}
	}}, func(backdrop, panel ui.Element) {
		_, height := c.Size()
		chrome.DialogSurface(c, backdrop, panel, colors, 440, 20).MaxHeight(height - 24).Gap(design.Sp(3.5)).Children(func() {
			ui.Text(c, label("忘记本机记录？", "Forget local record?")).Bold()
			ui.Text(c, label(
				"这只会从本机凭据中删除「"+title+"」的遗留记录；它不会断开手机，也不会吊销其他桌面配对服务里的绑定。",
				"This only removes the leftover record for \""+title+"\" from this computer's credentials. It does not disconnect the phone and does not revoke a binding in another desktop's pairing service.")).
				FillWidth().MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			ui.Row(c).FillWidth().Gap(design.Sp(2)).Justify(ui.End).Children(func() {
				if coss.Button(c, label("取消", "Cancel"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM}).Clicked() && m.PhoneEditor != nil {
					m.PhoneEditor.PendingForget = ""
				}
				if coss.Button(c, label("忘记本机记录", "Forget local record"), coss.ButtonOptions{Variant: coss.ButtonDestructive, Size: coss.ButtonSM}).Clicked() {
					if m.PhoneDevices.OnForgetLocal != nil {
						m.PhoneDevices.OnForgetLocal(device.ID)
					}
					if m.PhoneEditor != nil {
						m.PhoneEditor.PendingForget = ""
					}
				}
			})
		})
	})
}
