package launcher

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/update"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// UpdateProxyModel is fed only by the native update preferences, not by
// account, Host, system, or component settings.
type UpdateProxyModel struct {
	Saved string
	Save  func(canonicalAddress string) error
}

type updateProxyDraft struct {
	saved, address, message string
	manual, invalid, failed bool
}

func newUpdateProxyDraft(saved string) updateProxyDraft {
	manual := saved != ""
	address, err := update.UpdateProxyPreference(manual, saved)
	return updateProxyDraft{saved: saved, address: address, manual: manual, invalid: err != nil}
}

func updateProxyPanel(c *ui.Context, pal launcherPalette, m UpdateProxyModel) {
	if m.Save == nil {
		return
	}
	block := ui.Column(c.Key("update-proxy-preferences")).FillWidth().MinWidth(0).Gap(design.Sp(2)).
		Padding(design.Sp(3.5), 0).BorderWidth(0, 0, 1, 0).BorderColor(pal.borderL1)
	d := ui.Local(block, "draft", func() updateProxyDraft { return newUpdateProxyDraft(m.Saved) })
	if d.saved != m.Saved {
		*d = newUpdateProxyDraft(m.Saved)
	}
	block.Children(func() {
		ui.Text(c, releaseText("更新专用代理", "Update proxy")).FillWidth().FontSize(theme.InterfaceSize(14)).
			FontWeight(600).TextColor(pal.primary)
		ui.Text(c, releaseText(
			"仅用于应用更新。若设置了 WHALEISLE_UPDATE_PROXY，它优先；专用代理失败时不会改为直连。",                                                                                         // raw-ok: documented update proxy environment variable
			"Only affects app updates. WHALEISLE_UPDATE_PROXY takes priority when set. An explicit proxy failure will not fall back to a direct connection.", // raw-ok: documented update proxy environment variable
		)).FillWidth().FontSize(theme.InterfaceSize(12)).TextColor(pal.tertiary)
		ui.Row(c).Wrap().Gap(design.Sp(2)).Children(func() {
			mode := func(manual bool, label, key string) {
				variant := coss.ButtonGhost
				if d.manual == manual {
					variant = coss.ButtonSecondary
				}
				if coss.Button(c.Key(key), label, coss.ButtonOptions{
					Variant: variant, Size: coss.ButtonSM, Pressed: d.manual == manual,
				}).Clicked() && d.manual != manual {
					d.manual, d.invalid, d.failed, d.message = manual, false, false, ""
					if !manual {
						d.address = ""
					}
				}
			}
			mode(false, releaseText("系统／环境", "System / environment"), "update-proxy-system")
			mode(true, releaseText("手工专用", "Manual proxy"), "update-proxy-manual")
		})
		invalid := releaseText("请输入不含凭据、路径或查询参数的 HTTP 主机和端口。", "Enter an HTTP host and port without credentials, a path, or a query.")
		if d.manual {
			fieldError := ""
			if d.invalid {
				fieldError = invalid
			}
			coss.Input(c.Key("update-proxy-address"), &d.address, coss.InputOptions{
				Label: releaseText("更新代理地址", "Update proxy address"), Placeholder: "proxy.example:8080",
				Error: fieldError, Invalid: d.invalid,
			}).OnChange(func() { d.invalid, d.failed, d.message = false, false, "" })
			if d.invalid {
				ui.Text(c, invalid).FillWidth().FontSize(theme.InterfaceSize(12)).TextColor(pal.danger)
			}
		}
		if coss.Button(c.Key("update-proxy-save"), releaseText("保存代理", "Save proxy"), coss.ButtonOptions{
			Variant: coss.ButtonDefault, Size: coss.ButtonSM,
		}).Clicked() {
			next, err := update.UpdateProxyPreference(d.manual, d.address)
			if err != nil {
				d.invalid, d.failed, d.message = true, false, ""
			} else if err := m.Save(next); err != nil {
				d.failed = true
				d.message = releaseText("未能保存更新代理。当前设置未改变。", "Could not save the update proxy. The current setting has not changed.")
			} else {
				*d = newUpdateProxyDraft(next)
				d.message = releaseText("已保存；新的更新操作将重新选路。", "Saved. New update operations will select their route again.")
			}
		}
		if d.message != "" {
			color := pal.secondary
			if d.failed {
				color = pal.danger
			}
			ui.Text(c, d.message).FillWidth().FontSize(theme.InterfaceSize(12)).TextColor(color)
		}
	})
}
