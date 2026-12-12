package browserpreview

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	desktop "whaleisle/internal/desktop/webview"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

type browserTools struct {
	resize       *browserViewportDrag
	settings     browserToolSettings
	operation    *browserToolOperation
	confirmation *browserDataConfirmation[*desktop.Host]
}
type browserToolOperation struct {
	host   *desktop.Host
	epoch  uint64
	ctx    context.Context
	cancel context.CancelFunc
}

func (b *Controller) browserToolsCurrent(t *Tab, h *desktop.Host, epoch uint64) bool {
	return t != nil && b.current() == t && t.Document == nil && t.HTML == nil && t.Media == nil && t.Host == h && h != nil && h.Alive() && h.BrowserPageVersion() == epoch
}
func (b *Controller) cancelBrowserTools() {
	for _, t := range b.Tabs {
		b.cancelBrowserResize(t, true)
		t.tools.confirmation = nil
		if op := t.tools.operation; op != nil {
			op.cancel()
			t.tools.operation = nil
			t.ActionMessage = ""
		}
	}
}
func (b *Controller) pruneBrowserTools() {
	for _, t := range b.Tabs {
		if drag := t.tools.resize; drag != nil && !b.browserResizeCurrent(t, drag) {
			b.cancelBrowserResize(t, true)
		}
		if op := t.tools.operation; op != nil && (!b.browserToolsCurrent(t, op.host, op.epoch) || op.ctx.Err() != nil) {
			op.cancel()
			t.tools.operation = nil
			t.ActionMessage = ""
		}
		if confirm := t.tools.confirmation; confirm != nil && !b.browserToolsCurrent(t, confirm.host, confirm.epoch) {
			t.tools.confirmation = nil
		}
	}
}
func (b *Controller) startBrowserTool(t *Tab, kind, scheme string) {
	if t == nil || b.current() != t || t.Host == nil || t.tools.operation != nil || b.parent == nil {
		return
	}
	h, epoch := t.Host, t.Host.BrowserPageVersion()
	if kind != "scheme" && !isBrowserDataClear(kind) {
		return
	}
	if isBrowserDataClear(kind) && !takeBrowserDataConfirmation(&t.tools.confirmation, kind, h, epoch) {
		return
	}
	b.CancelAction()
	if !b.browserToolsCurrent(t, h, epoch) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	op := &browserToolOperation{h, epoch, ctx, cancel}
	t.tools.operation = op
	t.Error = ""
	t.ActionMessage = browserChromeLabel("正在应用网页外观…", "Applying webpage appearance…")
	if kind == "cache" {
		t.ActionMessage = browserChromeLabel("正在清除当前分区「", "Clearing current profile “") + t.browserWorkspaceLabel() + browserChromeLabel("」的 HTTP 缓存…", "” HTTP cache…")
	} else if kind == "cookies" {
		t.ActionMessage = browserChromeLabel("正在清除当前分区「", "Clearing current profile “") + t.browserWorkspaceLabel() + browserChromeLabel("」的登录 Cookie…", "” sign-in cookies…")
	} else if kind == "site-data" {
		t.ActionMessage = browserChromeLabel("正在清除当前分区「", "Clearing current profile “") + t.browserWorkspaceLabel() + browserChromeLabel("」的五类站点数据…", "” five site-data categories…")
	}
	b.update()
	h.StartBrowserTool(ctx, kind, scheme, epoch, func(err error) {
		b.parent.Update(func() {
			if t.tools.operation != op {
				return
			}
			t.tools.operation = nil
			op.cancel()
			t.ActionMessage = ""
			if !b.browserToolsCurrent(t, h, epoch) {
				return
			}
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					t.fail("", err)
					if kind == "site-data" {
						t.fail(browserChromeLabel("五类站点数据清理未确认完成，可能已部分生效；不会自动重试", "Completion of the five-category site-data clear was not confirmed; it may be partially applied and will not retry automatically"), err)
					}
				}
				return
			}
			if kind == "cache" {
				t.ActionMessage = browserChromeLabel("当前分区 HTTP 缓存已清除；Cookies 和站点数据保留，其他工作区/插件不受影响", "Current profile HTTP cache cleared; cookies and site data retained. Other workspaces/plugins are unaffected.")
			} else if kind == "cookies" {
				t.ActionMessage = browserChromeLabel("当前分区全部 Cookie（含登录 Cookie）已清除；站点存储、Service Worker、HTTP 缓存保留，其他工作区/插件不受影响", "All cookies in this profile, including sign-in cookies, were cleared; site storage, service workers and HTTP cache retained. Other workspaces/plugins are unaffected.")
			} else if kind == "site-data" {
				t.ActionMessage = browserChromeLabel("当前分区五类站点数据已清除；HTTP 缓存、CacheStorage 等其他数据保留，其他工作区/插件不受影响。活跃站点可能再次创建数据。", "Five site-data categories cleared in this profile; HTTP cache, CacheStorage and other data retained. Other workspaces/plugins are unaffected. Active sites may recreate data.")
			} else {
				t.tools.settings.Scheme = scheme
				t.ActionMessage = browserChromeLabel("网页 prefers-color-scheme 已更新", "Webpage prefers-color-scheme updated")
			}
		})
	})
}
func (b *Controller) updateBrowserDevice(t *Tab, w, h int, preset string) {
	if b.current() != t || !validBrowserDimensions(w, h) {
		return
	}
	b.CancelAction()
	t.tools.settings.setSize(w, h, preset)
	t.tools.settings.Device = true
	t.Error = ""
	if t.Host != nil {
		b.showHost(t.Host)
	}
	b.update()
}
func (b *Controller) changeBrowserZoom(t *Tab, zoom float64) {
	if b.current() != t || t.Host == nil {
		return
	}
	b.CancelAction()
	if err := t.Host.SetBrowserZoom(zoom); err != nil {
		t.fail("", err)
		return
	}
	t.Error = ""
	b.showHost(t.Host)
	b.update()
}

// browserDeviceViewport derives a fresh seat each frame; it never changes the
// original dock seat or applies settings from one tab to another Host.
func (b *Controller) browserDeviceViewport(h *desktop.Host) *mygo.Rectangle {
	t := b.current()
	if t == nil || t.Host != h || t.Document != nil || t.HTML != nil || t.Media != nil || !t.tools.settings.Device {
		return b.viewport
	}
	var seat mygo.Rectangle
	if b.viewport != nil {
		seat = *b.viewport
	} else {
		if b.parent == nil || b.parent.IsDestroyed() {
			return b.viewport
		}
		bounds := b.parent.ContentBounds()
		height := b.chromeHeight(b.chromeLayout(b.frameContext, float32(bounds.Width)))
		seat = mygo.Rectangle{Y: chrome.TitleBarHeight + height, Width: bounds.Width, Height: max(0, bounds.Height-chrome.TitleBarHeight-height)}
	}
	s := t.tools.settings
	x, y, w, height, _ := browserDeviceLayout(seat.Width, seat.Height, s.Width, s.Height, h.BrowserZoom())
	return &mygo.Rectangle{X: seat.X + x, Y: seat.Y + y, Width: w, Height: height}
}

func (b *Controller) toolControls(c *ui.Context, t *Tab, state desktop.State, twoRows bool) {
	if !browserWebTab(t) || !t.tools.settings.Device {
		return
	}
	disabled := t.Host == nil || state.Loading || t.tools.operation != nil || b.operation != nil || b.recording != nil
	b.renderDeviceControls(c, t, disabled, twoRows)
}

func (b *Controller) renderDeviceControls(c *ui.Context, t *Tab, disabled, twoRows bool) {
	s := &t.tools.settings
	preset := func() {
		label := s.Preset
		if label == "" {
			label = browserPreviewText("viewportResponsive")
		}
		selectPreset := ui.MenuButton(c, label, func(menu *ui.Menu) {
			for _, p := range browserDevicePresets {
				if menu.Item(fmt.Sprintf("%s · %d × %d", p.Name, p.Width, p.Height)).Checked(s.Preset == p.Name).Chosen() && !disabled {
					b.updateBrowserDevice(t, p.Width, p.Height, p.Name)
				}
			}
		}).Label(browserPreviewText("viewportPreset")).Tooltip(label).Height(28).MinWidth(0).Disabled(disabled)
		if twoRows {
			selectPreset.Grow(1)
		} else {
			selectPreset.MaxWidth(220).Shrink(1)
		}
	}
	dimensions := func() {
		buildInput := func(draft *string, label string) bool {
			submitted := false
			ui.Box(c).Width(58).MinWidth(0).Shrink(1).Children(func() {
				input := coss.Input(c, draft, coss.InputOptions{Size: coss.InputSM, Label: label, Disabled: disabled})
				submitted = input.Submitted() && !input.Composing()
			})
			return submitted
		}
		widthSubmitted := buildInput(&s.WidthDraft, browserPreviewText("viewportWidth"))
		ui.Text(c, "×").FontSize(11).Shrink(0)
		heightSubmitted := buildInput(&s.HeightDraft, browserPreviewText("viewportHeight"))
		apply := browserChromeLabel("应用尺寸", "Apply dimensions")
		if (coss.Button(c, "↵", coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Disabled: disabled}).
			Size(28, 28).Shrink(0).Padding(0).Label(apply).Tooltip(apply).Clicked() || widthSubmitted || heightSubmitted) && !disabled {
			w, h, err := s.dimensions(s.WidthDraft, s.HeightDraft)
			if err != nil {
				t.fail("", err)
			} else {
				b.updateBrowserDevice(t, w, h, "")
			}
		}
		rotate := browserPreviewText("viewportRotate")
		if coss.Button(c, "↻", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM, Disabled: disabled}).
			Size(28, 28).Shrink(0).Padding(0).Label(rotate).Tooltip(rotate).Clicked() {
			b.updateBrowserDevice(t, s.Height, s.Width, s.Preset)
		}
	}
	closeToolbar := func() {
		closeLabel := browserPreviewText("deviceToolbarHide")
		if coss.Button(c, "×", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM}).
			Size(28, 28).Shrink(0).Padding(0).Label(closeLabel).Tooltip(closeLabel).Clicked() {
			s.Device = false
			if t.Host != nil {
				b.showHost(t.Host)
			}
			b.update()
		}
	}
	row := func() ui.Element {
		return ui.Row(c).FillWidth().MinWidth(0).Height(browserDeviceRowHeight).Gap(design.Sp(1)).AlignItems(ui.Center)
	}
	if twoRows {
		ui.Column(c.Key("device-toolbar")).FillWidth().MinWidth(0).Height(2 * browserDeviceRowHeight).
			Label(browserPreviewText("deviceToolbarAria")).Children(func() {
			row().Children(func() { preset(); closeToolbar() })
			row().Children(dimensions)
		})
		return
	}
	row().Label(browserPreviewText("deviceToolbarAria")).Children(func() {
		preset()
		dimensions()
		ui.Box(c).Grow(1).MinWidth(0)
		closeToolbar()
	})
}
