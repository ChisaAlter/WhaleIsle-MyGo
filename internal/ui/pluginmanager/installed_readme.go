package pluginmanager

import (
	"github.com/egoist/mygo/ui"
	manager "whaleisle/internal/pluginmanager"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/pagekit"
)

func installedReadmeSection(c *ui.Context, p *page, pkg manager.Package) {
	if !p.s.CanReadInstalledReadme(pkg) {
		return
	}
	r := p.s.Readme
	pagekit.Section(c, copyText("已安装包的 README", "Installed package README"), nil, func() {
		busy := p.s.Loading || p.s.ActionBusy(pkg.Name) || r.Status == "reading"
		label := copyText("读取本地 README", "Read local README")
		if r.Status != "" && r.Status != "reading" {
			label = copyText("重新读取本地 README", "Read local README again")
		}
		if coss.Button(c, label, coss.ButtonOptions{
			Key: "plugin-readme-local", Variant: coss.ButtonOutline, Size: coss.ButtonSM,
			Icon: coss.IconFile, Disabled: busy, Loading: r.Status == "reading",
		}).Clicked() {
			p.a.ReadInstalledReadme(pkg.Name, pkg.Version)
		}
		notice := ""
		switch r.Status {
		case "ready":
			pagekit.Caption(c, r.Filename+copyText(" · 仅显示文本", " · plain text only")).FillWidth()
			pagekit.Body(c, r.Text).FillWidth().MinWidth(0).Selectable()
		case "reading":
			notice = copyText("正在读取本机已安装插件…", "Reading this installed plugin on the computer…")
		case "none":
			notice = copyText("此已安装包没有 README。", "This installed package has no README.")
		case "too_large":
			notice = copyText("README 超出本地显示大小限制。", "The README exceeds the local display size limit.")
		case "unavailable":
			notice = copyText("无法从当前已安装包安全读取 README。不查找在线版本。", "Could not safely read the README from this installed package. No online version was requested.")
		}
		if notice != "" {
			pagekit.Caption(c, notice).Role(ui.RoleStatus).FillWidth()
		}
	})
}
