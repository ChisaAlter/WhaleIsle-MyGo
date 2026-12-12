package browserpreview

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	desktop "whaleisle/internal/desktop/webview"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

var browserBackIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="m9.5 4-4 4 4 4" stroke="currentColor" stroke-width="1.05" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
var browserForwardIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="m6.5 4 4 4-4 4" stroke="currentColor" stroke-width="1.05" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
var browserReloadIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="M13 7a5 5 0 1 0-.6 3.5M13 3v4H9" stroke="currentColor" stroke-width="1.05" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
var browserStopIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="m4.5 4.5 7 7m0-7-7 7" stroke="currentColor" stroke-width="1.05" stroke-linecap="round"/></svg>`))
var browserGoIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="M3.5 8h9m-4-4 4 4-4 4" stroke="currentColor" stroke-width="1.05" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
var browserMoreIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16"><circle cx="4" cy="8" r="1" fill="currentColor"/><circle cx="8" cy="8" r="1" fill="currentColor"/><circle cx="12" cy="8" r="1" fill="currentColor"/></svg>`))

func browserChromeTool(c *ui.Context, key any, label string, icon *ui.SVG) ui.Element {
	return coss.Button(c, "", coss.ButtonOptions{
		Variant: coss.ButtonGhost,
		Size:    coss.ButtonIconSM,
		Label:   label,
		Key:     key,
		Content: func() {
			ui.Icon(c, icon).Size(16, 16).PassThrough()
		},
	}).Tooltip(label).Shrink(0).Radius(design.RadiusMD)
}

func browserWebTab(t *Tab) bool {
	return t != nil && t.source == nil && t.Document == nil && t.HTML == nil && t.Media == nil
}

type browserNavLayout uint8

const (
	browserNavFull browserNavLayout = iota
	browserNavCompact
	browserNavTight

	browserDeviceRowHeight = 32
)

type browserChromeLayout struct {
	nav               browserNavLayout
	twoDeviceRows     bool
	leftPad, rightPad float32
}

func browserLayout(width, leftPad, rightPad float32) browserChromeLayout {
	inner := max(float32(0), width-leftPad-rightPad)
	layout := browserChromeLayout{leftPad: leftPad, rightPad: rightPad, twoDeviceRows: inner < 384}
	// At full width the address bar follows up to seven 28 DIP actions.
	// Below the longer row's budget, keep Back/Reload first. On especially
	// narrow dock splits, only Go and the complete overflow menu stay visible.
	if inner < 260 {
		layout.nav = browserNavTight
	} else if inner < 384 {
		layout.nav = browserNavCompact
	}
	return layout
}

func (b *Controller) chromeLayout(c *ui.Context, width float32) browserChromeLayout {
	left, right := design.Sp(2), design.Sp(2)
	if !b.docked && c != nil {
		left, right = chrome.TitleBarSafeHorizontalPadding(c.TitleBar(), design.Sp(2))
	}
	return browserLayout(width, left, right)
}

func (b *Controller) chromeHeight(layout browserChromeLayout) int {
	height := BrowserChromeHeight
	if b.docked {
		height = BrowserResourceChromeHeight
	}
	// Optional rows and the browser's normal chrome share the same 4 DIP
	// column gap; reserve it too so a native guest cannot cover the status.
	extraRowGap := int(design.Sp(1))
	if t := b.current(); browserWebTab(t) && t.toolsExpanded {
		height += 30 + extraRowGap
	}
	if t := b.current(); browserWebTab(t) && t.tools.settings.Device {
		height += browserDeviceRowHeight + extraRowGap
		if layout.twoDeviceRows {
			height += browserDeviceRowHeight
		}
	}
	return height
}

func (b *Controller) View(c *ui.Context, themeID string, dark bool, onClose func()) {
	b.docked = false
	b.viewSeat(c, themeID, dark, onClose)
}

func (b *Controller) viewSeat(c *ui.Context, themeID string, dark bool, onClose func()) {
	b.frameContext = c
	seat := ui.Column(c).Key("browser-resource-seat").Fill().MinWidth(0).MinHeight(0)
	r := seat.Bounds()
	width := r.W
	if width <= 0 {
		width, _ = c.Size()
	}
	layout := b.chromeLayout(c, width)
	height := b.chromeHeight(layout)
	b.viewport = &mygo.Rectangle{X: int(r.X), Y: int(r.Y) + height, Width: int(r.W), Height: max(0, int(r.H)-height)}
	seat.ObserveLayout(func(next ui.Rect) {
		if next != r {
			c.Invalidate()
		}
	})
	seat.Children(func() { b.view(c, themeID, dark, layout, height, onClose) })
}

func (b *Controller) view(c *ui.Context, themeID string, dark bool, layout browserChromeLayout, height int, onClose func()) {
	b.rendered = true
	b.markShown()
	b.PruneActions()
	b.resumeCurrent()
	if b.current() == nil {
		b.NewTab("")
	}
	t := b.current()
	b.cancelTabReclaim(t)
	b.resumeReclaimedTab(t)
	if browserWebTab(t) && t.toolsExpanded {
		b.resumeLocalDiscovery(t)
	} else {
		b.stopLocalDiscovery()
	}
	colors := theme.Resolve(themeID).ActiveFor(c, dark)
	state := desktop.State{}
	if t.Host != nil {
		state = t.Host.State()
		if state.Title != "" {
			t.resumeTitle = state.Title
		}
		t.Host.SyncBounds()
		b.showHost(t.Host)
	}
	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(ui.Transparent).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Height(float32(height)).Shrink(0).
			Padding(design.Sp(1.5), layout.rightPad, design.Sp(1.5), layout.leftPad).Gap(design.Sp(1)).Children(func() {
			// DockKit owns the tabs and close control in a workspace resource seat.
			// The standalone browser keeps its own tab strip.
			if !b.docked {
				b.browserTabs(c, onClose)
			}
			ui.Row(c).FillWidth().MinWidth(0).Height(32).Shrink(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
				switch {
				case t.Media != nil:
					b.mediaControls(c, t)
				case t.Document != nil:
					b.documentControls(c, t)
				case t.HTML != nil:
					b.htmlControls(c, t, dark)
				case t.source != nil:
					b.documentSourceControls(c, t)
				default:
					b.browserNavigation(c, t, state, layout.nav, onClose)
				}
			})
			if browserWebTab(t) && t.toolsExpanded {
				b.localServerControls(c, t)
			}
			if browserWebTab(t) {
				b.toolControls(c, t, state, layout.twoDeviceRows)
			}
			status := t.ActionMessage
			if status == "" {
				status = state.URL
			}
			if status == "" && t.source != nil {
				status = t.source.Path
			}
			problem := t.Error
			if problem == "" && state.Error != "" {
				problem = errcopy.SentenceText(state.Error)
			}
			ink := chrome.Color(colors.Muted)
			if problem != "" {
				status, ink = problem, design.For(c).Destructive
			} else if state.Loading {
				status = browserChromeLabel("正在打开…", "Loading…")
			}
			ui.Text(c, status).FillWidth().Height(18).MinWidth(0).SingleLine().Ellipsis("…").FontSize(theme.InterfaceSize(12)).TextColor(ink).Tooltip(status)
		})
		canvasBg := chrome.Color(colors.Field)
		if design.For(c).Glass || chrome.BackdropActive() {
			canvasBg = ui.Transparent
		}
		canvas := ui.Box(c).Key("browser-device-canvas").FillWidth().Grow(1).MinWidth(0).MinHeight(0).Background(canvasBg)
		canvas.Children(func() {
			if t.Host == nil {
				b.browserPlaceholder(c, t, chrome.Color(colors.Muted))
			}
			b.deviceResizeRails(c, t, canvas, chrome.Color(colors.Border))
		})
		if browserWebTab(t) {
			b.browserDataDialog(c, t, state)
		}
	})
}

type browserHistoryAction struct {
	key, label string
	icon       *ui.SVG
	run        func()
	enabled    bool
}

func (b *Controller) browserHistory(t *Tab, state desktop.State) [3]browserHistoryAction {
	clear := func() {
		b.CancelAction()
		t.Error, t.ActionMessage = "", ""
	}
	reload := browserHistoryAction{"browser-reload", browserChromeLabel("刷新", "Reload"), browserReloadIcon,
		b.RefreshCurrent, t.Host != nil || t.resumeURL != ""}
	if state.Loading {
		reload = browserHistoryAction{"browser-stop", browserChromeLabel("停止加载", "Stop loading"), browserStopIcon,
			func() { b.CancelAction(); t.Host.Stop() }, t.Host != nil}
	}
	return [3]browserHistoryAction{
		{"browser-back", browserChromeLabel("后退", "Back"), browserBackIcon, func() { clear(); t.Host.Back() }, t.Host != nil && state.CanBack},
		{"browser-forward", browserChromeLabel("前进", "Forward"), browserForwardIcon, func() { clear(); t.Host.Forward() }, t.Host != nil && state.CanForward},
		reload,
	}
}

func browserShowsHistory(layout browserNavLayout, index int) bool {
	return layout == browserNavFull || layout == browserNavCompact && index != 1
}

func (b *Controller) browserNavigation(c *ui.Context, t *Tab, state desktop.State, layout browserNavLayout, onClose func()) {
	history := b.browserHistory(t, state)
	for i, action := range history {
		if browserShowsHistory(layout, i) && browserChromeTool(c, action.key, action.label, action.icon).Disabled(!action.enabled).Clicked() && action.enabled {
			action.run()
		}
	}
	t.observeAddress(state.URL)
	var address ui.Element
	ui.Box(c.Key("browser-address-seat")).Grow(1).MinWidth(0).Children(func() {
		address = coss.Input(c, &t.Draft, coss.InputOptions{
			Size:        coss.InputSM,
			Label:       browserChromeLabel("网页地址", "Web address"),
			Placeholder: browserChromeLabel("输入 HTTP(S) 地址", "Enter an HTTP(S) address"),
			Key:         "browser-address",
		}).MinWidth(0).FillWidth()
	})
	goButton := browserChromeTool(c, "browser-go", browserChromeLabel("前往", "Go"), browserGoIcon)
	if !t.handleAddressInput(c, address, goButton) && (address.Submitted() && !address.Composing() || goButton.Clicked()) {
		b.Navigate(t.Draft)
	}
	currentURL := state.URL
	if currentURL == "" {
		currentURL = t.Draft
	}
	openExternal := func(url string) error {
		if err := desktop.OpenExternal(url); err != nil {
			t.fail("", err)
			return err
		}
		t.Error, t.ActionMessage = "", browserChromeLabel("已在系统浏览器打开", "Opened in the system browser")
		return nil
	}
	miniLabel := browserPreviewText("miniOpen")
	if b.mini != nil {
		miniLabel = browserPreviewText("miniRestore")
	}
	toggleMini := func() {
		if b.mini != nil {
			b.restoreMiniPlayer()
		} else {
			b.openMiniPlayer(t)
		}
	}
	if layout == browserNavFull {
		externalOpenButton(c, currentURL, openExternal)
		if b.onMiniRestore != nil && browserChromeTool(c, "browser-mini", miniLabel, previewMiniIcon).Disabled(t.Host == nil).Clicked() {
			toggleMini()
		}
	}
	browserChromeTool(c, struct {
		kind string
		tab  int
	}{"browser-options", t.ID}, browserChromeLabel("浏览器选项", "Browser options"), browserMoreIcon).Menu(func(menu *ui.Menu) {
		if b.current() != t {
			return
		}
		if layout != browserNavFull {
			for i, action := range history {
				if !browserShowsHistory(layout, i) && menu.Item(action.label).Disabled(!action.enabled).Chosen() && action.enabled {
					action.run()
				}
			}
			url := NormalizeURL(currentURL)
			if menu.Item(browserChromeLabel("在外部打开", "Open externally")).Disabled(url == "").Chosen() && url != "" {
				_ = openExternal(url)
			}
			if b.onMiniRestore != nil && menu.Item(miniLabel).Disabled(t.Host == nil).Chosen() && t.Host != nil {
				toggleMini()
			}
			menu.Separator()
		}
		if menu.Item(browserChromeLabel("复制链接", "Copy URL")).Disabled(strings.TrimSpace(currentURL) == "").Chosen() {
			mygo.Clipboard.WriteText(currentURL)
		}
		b.browserToolsMenu(menu, t, state)
		b.savedBrowserTabsMenu(menu)
		menu.Separator()
		menu.Item(browserChromeLabel("浏览器分区：", "Browser profile: ") + t.browserWorkspaceLabel()).Disabled(true)
		if onClose != nil && menu.Item(browserChromeLabel("关闭页面", "Close page")).Chosen() {
			b.Hide()
			onClose()
		}
	})
}

func (b *Controller) documentHeader(c *ui.Context, t *Tab, name string, externalPath func() (string, error), dark bool) {
	ui.Text(c, name).FontSize(theme.InterfaceSize(12)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(name)
	if browserChromeTool(c, "document-float", browserChromeLabel("独立窗口预览", "Preview in separate window"), externalLinkIcon).Disabled(t.Host == nil || !t.Host.Alive()).Clicked() {
		b.openFloatingDocument(t)
	}
	browserChromeTool(c, "document-options", browserChromeLabel("文档选项", "Document options"), browserMoreIcon).Key(t).Menu(func(menu *ui.Menu) {
		if b.current() != t {
			return
		}
		if externalPath != nil {
			if menu.Item(browserChromeLabel("系统打开", "Open externally")).Chosen() {
				path, err := externalPath()
				if err == nil {
					err = mygo.Shell.OpenPath(path)
				}
				if err != nil {
					t.fail("", err)
				}
			}
			if menu.Item(browserChromeLabel("复制文件路径", "Copy file path")).Chosen() {
				path, err := externalPath()
				if err != nil {
					t.fail("", err)
				} else {
					mygo.Clipboard.WriteText(path)
				}
			}
		}
		if t.source != nil && menu.Item(documentPreviewText("reload")).Disabled(t.sourceRead != nil).Chosen() {
			b.retryDocument(t)
		}
		if t.HTML != nil && t.HTML.CanRunScripts() {
			b.interactiveHTMLMenu(menu, t, dark)
		}
		b.savedBrowserTabsMenu(menu)
	})
}

// Recovery may contain multiple pages from the earlier standalone browser.
func browserTabDisplayTitle(tab *Tab, preferDraft bool) string {
	if tab == nil {
		return browserChromeLabel("新标签", "New tab")
	}
	if tab.source != nil && !preferDraft {
		return filepath.Base(tab.source.Path)
	}
	if tab.Host != nil && tab.Host.State().Title != "" {
		return tab.Host.State().Title
	}
	if tab.resumeTitle != "" {
		return tab.resumeTitle
	}
	if (preferDraft || tab.reclaimed) && tab.Draft != "" {
		return tab.Draft
	}
	return browserChromeLabel("新标签", "New tab")
}

// Docked resources omit the nested strip but keep those pages reachable.
func (b *Controller) savedBrowserTabsMenu(menu *ui.Menu) {
	if len(b.Tabs) < 2 {
		return
	}
	menu.Submenu(browserChromeLabel("已打开的页面", "Open pages"), func(sub *ui.Menu) {
		for index, tab := range b.Tabs {
			title := browserTabDisplayTitle(tab, true)
			if sub.Item(title).Checked(index == b.Active).Chosen() {
				b.Select(index)
			}
		}
	})
}

func (b *Controller) browserTabs(c *ui.Context, onClose func()) {
	ui.Row(c.Key("browser-tabs")).FillWidth().MinWidth(0).Height(32).Shrink(0).Gap(design.Sp(1)).AlignItems(ui.Center).DragWindow().Children(func() {
		if onClose != nil && browserChromeTool(c, "browser-return", browserChromeLabel("返回工作区", "Back to workspace"), browserBackIcon).Clicked() {
			b.Hide()
			onClose()
		}
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(design.Sp(1)).Children(func() {
				for i, tab := range b.Tabs {
					title := browserTabDisplayTitle(tab, false)
					variant := coss.ButtonGhost
					if i == b.Active {
						variant = coss.ButtonSecondary
					}
					button := coss.Button(c, truncate(title, 24), coss.ButtonOptions{
						Variant: variant,
						Size:    coss.ButtonSM,
						Pressed: i == b.Active,
						Key:     tab.ID,
					}).MaxWidth(180).Shrink(0).Tooltip(title)
					if button.Clicked() {
						b.Select(i)
					}
				}
			})
		})
		if coss.Button(c, browserChromeLabel("新标签", "New tab"), coss.ButtonOptions{
			Variant: coss.ButtonOutline,
			Size:    coss.ButtonSM,
			Icon:    coss.IconPlus,
			Key:     "browser-new-tab",
		}).Shrink(0).Clicked() {
			b.NewTab("")
		}
		if browserChromeTool(c, "browser-close-tab", browserChromeLabel("关闭标签", "Close tab"), browserStopIcon).Clicked() {
			b.CloseTab(b.Active)
		}
	})
}

func (b *Controller) browserPlaceholder(c *ui.Context, t *Tab, muted ui.Color) {
	ui.Column(c).Fill().MinWidth(0).MinHeight(0).AlignItems(ui.Center).Justify(ui.Center).Padding(design.Sp(6)).Gap(design.Sp(3)).Children(func() {
		switch {
		case t.resumeURL != "":
			ui.Text(c, browserChromeLabel("上次打开", "Restore the previous page")).FontSize(theme.InterfaceSize(14))
			ui.Text(c, t.resumeURL).FillWidth().MinWidth(0).SingleLine().Ellipsis("…").FontSize(theme.InterfaceSize(12)).TextColor(muted).Tooltip(t.resumeURL)
			if coss.Button(c, browserChromeLabel("恢复页面", "Restore page"), coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonSM, Key: "browser-restore"}).Clicked() {
				b.restoreBrowserAddress(t)
			}
		case t.source != nil:
			message := documentPreviewText("loading")
			if t.Error != "" {
				message = t.Error
			}
			ui.Text(c, message).FillWidth().FontSize(theme.InterfaceSize(12)).TextColor(muted)
			if t.Error != "" && coss.Button(c, browserChromeLabel("重试", "Retry"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Key: "browser-retry"}).Clicked() {
				b.retryDocument(t)
			}
		default:
			ui.Text(c, browserChromeLabel("输入 HTTP(S) 地址开始浏览", "Enter an address to start browsing")).FontSize(theme.InterfaceSize(14)).TextColor(muted)
		}
	})
}
