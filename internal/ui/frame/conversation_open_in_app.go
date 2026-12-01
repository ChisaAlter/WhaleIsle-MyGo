package frame

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// WorkspaceOpenInAppState has the original controller's lifetime: availability
// and images survive Session/page changes; the captured Host owns their carrier.
type WorkspaceOpenInAppState struct {
	ctrl *session.OpenInAppController
}

func knownWorkspaceApplication(id string) bool {
	_, ok := workspaceApplicationNames[id]
	return ok
}

func decodeWorkspaceApplicationIcon(data []byte) (any, error) {
	return ui.DecodeBitmap(data)
}

func NewWorkspaceOpenInAppState(choice string, save func(string) error) *WorkspaceOpenInAppState {
	return &WorkspaceOpenInAppState{
		ctrl: session.NewOpenInAppController(choice, knownWorkspaceApplication, decodeWorkspaceApplicationIcon, save),
	}
}

// ObserveHost runs even while the header is absent. A failed catalog read stays
// empty for this Host, matching the once-per-controller source load contract.
func (s *WorkspaceOpenInAppState) ObserveHost(store *session.Store) {
	if s == nil || s.ctrl == nil {
		return
	}
	s.ctrl.ObserveHost(store)
}

// FinishFrame only retires feedback owned by an unmounted initiating control.
// It deliberately keeps the controller's application and icon cache.
func (s *WorkspaceOpenInAppState) FinishFrame(c *ui.Context) {
	_ = c
	if s == nil || s.ctrl == nil {
		return
	}
	s.ctrl.FinishFrame()
}

func (s *WorkspaceOpenInAppState) Close() {
	if s == nil || s.ctrl == nil {
		return
	}
	s.ctrl.Close()
}

// OpenCurrent is the existing workspace.openLocal command's action. Its caller
// retains the original main-conversation/no-active-panel command scope.
func (s *WorkspaceOpenInAppState) OpenCurrent(store *session.Store) bool {
	if s == nil || s.ctrl == nil {
		return false
	}
	return s.ctrl.OpenCurrent(store)
}

func (s *WorkspaceOpenInAppState) launch(sessionID, path, app string, remember bool) bool {
	if s == nil || s.ctrl == nil {
		return false
	}
	return s.ctrl.Launch(sessionID, path, app, remember)
}

func workspaceOpenInAppFailureText(kind session.OpenInAppFailure) string {
	switch kind {
	case session.OpenInAppFailureOpen:
		return archiveText("打开失败，请重试", "Could not open. Try again.")
	case session.OpenInAppFailureSave:
		return archiveText("已打开应用，但无法记住本次选择。", "Application opened, but the choice could not be saved.")
	default:
		return ""
	}
}

func conversationOpenInApp(c *ui.Context, m Model, snap session.ViewState, colors theme.Colors) {
	_ = colors
	s := m.WorkspaceOpenInApp
	if s == nil || s.ctrl == nil || snap.SelectedID == "" || snap.SelectedCwd == "" {
		return
	}
	s.ObserveHost(m.Store)
	view := s.ctrl.BeginView(snap.SelectedCwd, c.Services().Invalidate)
	if view.Closed || len(view.Apps) == 0 {
		return
	}
	preferred, ok := view.Preferred()
	if !ok {
		return
	}
	busy := view.Busy
	failure := workspaceOpenInAppFailureText(view.Failure)
	t := tk(c)
	ink, border := t.Foreground, t.Border
	root := ui.Row(c.Key("workspace-open-in-app:"+snap.SelectedCwd)).Height(27).Shrink(0).Radius(design.RadiusMD).Clip().Border(design.BorderWidth/2, border).AlignItems(ui.Center)
	root.Children(func() {
		label := fmt.Sprintf(archiveText("用 %s 打开", "Open in %s"), workspaceApplicationName(preferred.ID))
		button := ui.ButtonBase(c.Key("workspace-open-in-app-primary")).Label(label).Tooltip(label).Height(26).Padding(0, design.Sp(2.25)).BorderWidth(0).Background(ui.Transparent).Disabled(busy)
		if !busy && (button.Hovered() || button.FocusVisible()) {
			button.Background(t.Accent)
		}
		button.Children(func() {
			if busy {
				ui.Box(c).Size(13, 13)
			} else {
				workspaceApplicationIcon(c, preferred, 14, ink)
			}
		})
		// Disabled toolkit elements dim their descendants. The original pending
		// pill keeps full opacity; its visual seat lives beside the disabled hit
		// target while busy, so keyboard/pointer admission remains disabled.
		if busy {
			ui.Box(c).Absolute().AttachTo(button, ui.AnchorCenter, ui.AnchorCenter).Size(13, 13).Children(func() { coss.Spinner(c, coss.SpinnerOptions{Size: 13}).TextColor(ink) })
		}
		if button.Clicked() {
			s.launch(snap.SelectedID, snap.SelectedCwd, preferred.ID, false)
		}
		if len(view.Apps) <= 1 {
			return
		}
		ui.Box(c).Width(design.BorderWidth / 2).Height(26).Shrink(0).Background(border)
		choice := ui.Local(root, "menu-choice", func() string { return "" })
		wasOpen := ui.Local(root, "menu-open", func() bool { return false })
		parts := ui.SelectBase(c.Key("workspace-open-in-app-menu"), choice)
		parts.Trigger.Label(archiveText("更多打开方式", "More ways to open")).Tooltip(archiveText("更多打开方式", "More ways to open")).Size(24, 26).Padding(0).BorderWidth(0).Background(ui.Transparent).Disabled(busy).Children(func() {
			if busy {
				ui.Box(c).Size(14, 14)
			} else {
				ui.Icon(c, workspaceOpenChevron).Size(10, 10).TextColor(ink)
			}
		})
		if !busy && (parts.Trigger.Hovered() || parts.Trigger.FocusVisible()) {
			parts.Trigger.Background(t.Accent)
		}
		if busy {
			ui.Box(c).Absolute().AttachTo(parts.Trigger, ui.AnchorCenter, ui.AnchorCenter).Size(10, 10).Children(func() { ui.Icon(c, workspaceOpenChevron).Size(10, 10).TextColor(ink) })
		}
		if !busy {
			parts.Popup(func(panel ui.Element) {
				framePopoverPanel(panel.AttachTo(parts.Trigger, ui.AnchorBottomRight, ui.AnchorTopRight).MinWidth(180).MaxHeight(400).Padding(design.Sp(1)), t, design.RadiusSM)
				coss.ScrollArea(c, coss.ScrollAreaOptions{}, func() {
					for _, app := range view.Apps {
						app := app
						name := workspaceApplicationName(app.ID)
						if app.ID == preferred.ID {
							name = fmt.Sprintf(archiveText("%s（默认）", "%s (default)"), name)
						}
						item := parts.Item(app.ID).Label(name).FillWidth().Padding(design.Sp(1.5), design.Sp(2)).Radius(design.RadiusXS * 2)
						if item.Highlighted() {
							item.Background(t.Accent).ScrollIntoView()
						}
						item.Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(design.Sp(2)).Children(func() {
								workspaceApplicationIcon(c, app, 14, ink)
								frameText(c, name, design.TextXS, design.WeightNormal, ink).SingleLine()
							})
						})
					}
				}).FillWidth().MaxHeight(360).MinHeight(0)
			})
		}
		if parts.Open() && !busy && !*wasOpen {
			parts.Highlight(view.Apps[0].ID)
		}
		*wasOpen = parts.Open() && !busy
		if parts.Trigger.Changed() {
			id := *choice
			*choice = ""
			s.launch(snap.SelectedID, snap.SelectedCwd, id, true)
		}
	})
	if failure != "" {
		frameErrorAlert(c, frameAlertOptions{ID: "workspace-open-in-app", Message: failure})
	}
}

func workspaceApplicationIcon(c *ui.Context, app session.OpenInAppEntry, size float32, ink ui.Color) {
	if bmp, ok := app.Icon.(*ui.Bitmap); ok && bmp != nil {
		ui.Image(c, bmp).Size(size, size).Fit(ui.Contain)
	} else {
		ui.Icon(c, workspaceOpenFallback).Size(size, size).TextColor(ink)
	}
}

func workspaceApplicationName(id string) string {
	switch id {
	case "finder":
		return archiveText("访达", "Finder")
	case "explorer":
		return archiveText("文件资源管理器", "File Explorer")
	case "filemanager":
		return archiveText("文件管理器", "Files")
	case "terminal":
		return archiveText("终端", "Terminal")
	}
	return workspaceApplicationNames[id]
}

var workspaceApplicationNames = map[string]string{
	"finder": "Finder", "explorer": "File Explorer", "filemanager": "Files", "cursor": "Cursor", "vscode": "VS Code", "vscodeinsiders": "VS Code Insiders", "windsurf": "Windsurf", "zed": "Zed", "sublimetext": "Sublime Text", "xcode": "Xcode", "androidstudio": "Android Studio", "intellij": "IntelliJ IDEA", "pycharm": "PyCharm", "webstorm": "WebStorm", "phpstorm": "PhpStorm", "goland": "GoLand", "rider": "Rider", "rustrover": "RustRover", "fork": "Fork", "sourcetree": "Sourcetree", "github": "GitHub Desktop", "tower": "Tower", "gitkraken": "GitKraken", "smartgit": "SmartGit", "sublimemerge": "Sublime Merge", "ghostty": "Ghostty", "warp": "Warp", "iterm": "iTerm2", "kitty": "kitty", "terminal": "Terminal", "windowsterminal": "Windows Terminal", "gitbash": "Git Bash", "gnometerminal": "GNOME Terminal", "konsole": "Konsole",
}

var workspaceOpenChevron = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="M4 6L7.29289 9.29289C7.68342 9.68342 8.31658 9.68342 8.70711 9.29289L12 6" stroke="currentColor"/></svg>`))
var workspaceOpenFallback = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none"><path d="M11.7256 2.77441C12.5538 2.77469 13.2256 3.44616 13.2256 4.27441V10.1416H12.2256V4.27441C12.2256 3.99844 12.0015 3.77469 11.7256 3.77441H5.7207V2.77441H11.7256Z" fill="currentColor"/><path d="M2.77441 13.2255L12.3756 3.62427" stroke="currentColor"/></svg>`))
