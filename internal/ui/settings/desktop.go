package settings

import (
	"whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/config"
	"whaleisle/internal/shortcuts"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

// DesktopFields is the editable subset of internal/config shown in the 桌面 section.
type DesktopFields struct {
	HarnessAutoRestart        *bool
	HarnessRestartMaxAttempts *string
	HarnessRestartBaseDelayMs *string
	Workspace                 *string
	Port                      *string
	Theme                     *string
	Locale                    *string
	CloseToTray               *bool
	OpenAtLogin               *bool
	WallpaperPath             *string
	// WallpaperChoices are absolute image paths for the gallery Select
	// (first option is empty = none).
	WallpaperChoices []string
}

// DesktopAccess reads and writes local config.json via callbacks from main.
type DesktopAccess struct {
	Host                  *BodySettingsAccess
	Shortcuts             *shortcuts.Editor
	Preferences           *theme.Editor
	Version               string
	AutoStartDesktop      *bool
	ApprovalNotifications *bool
	PreferencesPending    bool
	PreferenceSaveErr     string
	OnRetryPreferences    func()
	// These immediate setters return the accepted stored value. On failure the
	// selector restores that value instead of changing the separate form draft.
	OnSetLocale                func(string) (string, error)
	OnSetCloseToTray           func(bool) (bool, error)
	OnSetAutoStartDesktop      func(bool) (bool, error)
	OnSetApprovalNotifications func(bool) (bool, error)
	OnSetRestartPreference     func(string, string) (config.RestartPreferences, error)
	// RestartPolicy is the committed snapshot, separate from the editable draft.
	RestartPolicy *config.RestartPreferences
	Fields        DesktopFields
	// DataLocation is the 数据位置 block: current directory, change, open and
	// restore default. Nil hides it, as in the headless fixtures.
	DataLocation                                                                   *DataLocationAccess
	OnSave                                                                         func()
	OnDetectElectron                                                               func()
	OnCheckUpdates                                                                 func()
	UpdateBusy                                                                     bool
	OnBrowseWorkspace                                                              func()
	OnOpenComponents, OnOpenImport, OnOpenHostDiagnostics, OnOpenUpdatePreferences func()
	LastAction                                                                     string
	Err                                                                            string
}

func hasDesktopDiagnostics(d *DesktopAccess) bool {
	if d == nil {
		return false
	}
	f := d.Fields
	return f.Workspace != nil || f.Port != nil || f.OpenAtLogin != nil || f.HarnessAutoRestart != nil || d.OnDetectElectron != nil || d.OnCheckUpdates != nil
}

func desktopPane(c *ui.Context, m Model, fg, muted ui.Color) {
	if m.Desktop == nil {
		return
	}
	d := m.Desktop
	bodyHostState(c, d.Host, muted)
	settingsAlert(c, "desktop:61", d.Err != "", providerCopy("没能读取桌面设置，请重试。", "Desktop settings could not be read. Try again."), d.Err)
	settingsNotice(c, "desktop:64", d.LastAction != "" && !d.PreferencesPending, func() string { return settingsActionText(d.LastAction) })
	if d.PreferencesPending && d.PreferenceSaveErr == "" {
		message := providerCopy("设置已应用，正在保存。", "Preferences applied; saving…")
		ui.Row(c).FillWidth().Role(ui.RoleStatus).Label(message).Children(func() {
			kText(c, message, design.TextXS, design.WeightNormal, muted)
		})
	}
	settingsAlert(c, "desktop:preferences-unsaved", d.PreferenceSaveErr != "", providerCopy("设置已应用但未保存。", "Preferences applied but not saved."), d.PreferenceSaveErr)
	if d.PreferenceSaveErr != "" && d.OnRetryPreferences != nil {
		if kButton(c, providerCopy("重试保存", "Retry saving")).Clicked() {
			d.OnRetryPreferences()
		}
	}
	// 0.3.13 General: language, coding view, shortcuts, close, launch,
	// performance, session log, Harness version and auto-recovery. The
	// permission, send-behaviour, work-step and link rows moved to 对话.
	if d.Fields.Locale != nil {
		// The reference labels this row simply "语言" and keeps the
		// explanation in the select's own label.
		localeFailure := ui.Local(c.Root(), "desktop-locale-failure", func() settingsRefusal { return settingsRefusal{} })
		bodyPreferenceRow(c, "general-language", providerCopy("语言", "Language"), "", fg, muted, func() {
			lang := "中文"
			if i18n.Language(*d.Fields.Locale) == "en" {
				lang = "English"
			}
			if settingsPreferenceSelect(c, &lang, []string{"中文", "English"}).Disabled(d.OnSetLocale == nil).Label(providerCopy("语言", "Language")).Changed() {
				if lang == "English" {
					*d.Fields.Locale = "en"
				} else {
					*d.Fields.Locale = "zh"
				}
				if d.OnSetLocale != nil {
					accepted, err := d.OnSetLocale(*d.Fields.Locale)
					*d.Fields.Locale = accepted
					localeFailure.refuse(err)
				}
			}
		})
		settingsAlert(c, "desktop-locale", localeFailure.failed(), localeFailure.sentence, localeFailure.detail)
	}
	bodyHostPreference(c, d.Host, "ui-settings", "enabled", providerCopy("显示代码工作视图", "Show coding view"), providerCopy("开启后显示轨迹、本轮代码差异，新对话中的 Agent 预设切换", "Show trajectory, this turn's code diff, and the Agent preset switch for new conversations."), fg, muted)
	if d.Shortcuts != nil {
		bodyShortcutPreference(c, d.Shortcuts, fg, muted)
	}
	if d.Fields.CloseToTray != nil {
		bodyPreferenceRow(c, "general-close", providerCopy("关闭窗口时", "When closing the window"), providerCopy("点标题栏关闭时：最小化到托盘，或退出并停止本机 Harness 服务。", "The title-bar close button can hide the app in the tray, or quit and stop the local Harness service."), fg, muted, func() {
			options := []string{providerCopy("最小化到托盘", "Minimize to tray"), providerCopy("直接退出", "Quit")}
			choice := options[1]
			if *d.Fields.CloseToTray {
				choice = options[0]
			}
			control := settingsPreferenceSelect(c, &choice, options).Disabled(d.OnSetCloseToTray == nil && d.OnSave == nil).Label(providerCopy("关闭窗口时", "When closing the window"))
			desktopImmediateBool(c, control, d.Fields.CloseToTray, &choice, options[0], d.OnSetCloseToTray)
		})
	}
	if d.AutoStartDesktop != nil {
		bodyPreferenceRow(c, "general-autostart", providerCopy("启动时", "On launch"), providerCopy("自动启动时，主窗口先显示加载页；关闭后，在工作台手动启动 Host。", "With automatic start on, the main window shows the loading page first. Otherwise, start Host from the workbench."), fg, muted, func() {
			options := []string{providerCopy("自动启动 Host", "Start Host automatically"), providerCopy("手动启动 Host", "Start Host manually")}
			choice := options[1]
			if *d.AutoStartDesktop {
				choice = options[0]
			}
			control := settingsPreferenceSelect(c, &choice, options).Disabled(d.OnSetAutoStartDesktop == nil && d.OnSave == nil).Label(providerCopy("启动时", "On launch"))
			desktopImmediateBool(c, control, d.AutoStartDesktop, &choice, options[0], d.OnSetAutoStartDesktop)
		})
	}
	if d.ApprovalNotifications != nil {
		title := providerCopy("后台审批通知", "Background approval notifications")
		bodyPreferenceRow(c, "general-approval-notifications", title, providerCopy(
			"仅在应用不在前台时提醒，不显示请求内容。仍需回到应用审批，由系统通知权限控制。",
			"Reminds you in the background without showing request details. Review in the app; system notification permissions still apply."), fg, muted, func() {
			options := []string{providerCopy("开启", "On"), providerCopy("关闭", "Off")}
			choice := options[1]
			if *d.ApprovalNotifications {
				choice = options[0]
			}
			control := settingsPreferenceSelect(c, &choice, options).Disabled(d.OnSetApprovalNotifications == nil).Label(title)
			desktopImmediateBool(c, control, d.ApprovalNotifications, &choice, options[0], d.OnSetApprovalNotifications)
		})
	}
	dataLocationRow(c, d.DataLocation, fg, muted)
	bodyHostPreference(c, d.Host, "ui-chat", "performanceUsage", providerCopy("性能与用量", "Performance and usage"), providerCopy("选择性能与用量信息展示的详细程度", "Choose how detailed the performance and usage information is"), fg, muted)
	bodyHostPreference(c, d.Host, "session-log-deepseek", "enabled", providerCopy("在使用官方模型 API 时上传 Session Log", "Upload Session Log when using the official model API"), providerCopy("帮助改进 DeepSeek 模型与产品", "Help improve DeepSeek models and products"), fg, muted)
	if d.Version != "" {
		// CurrentVersionRow is one full-width line, not a Setting-Cell's
		// fixed-width selector column: long build versions must remain readable.
		ui.Text(c.Key("general-version"), providerCopy("Harness 版本：", "Harness version: ")+d.Version).FillWidth().MinWidth(0).Padding(design.Sp(4), 0).FontSize(theme.InterfaceSize(14)).FixedLineHeight(theme.InterfaceSize(22)).Tooltip(d.Version).TextColor(fg)
	}
	harnessAutoRecoveryRow(c, d, fg, muted)
	for _, action := range []struct {
		id, label string
		run       func()
	}{
		{"components", providerCopy("组件管理", "Components"), d.OnOpenComponents},
		{"import", providerCopy("导入数据", "Import data"), d.OnOpenImport},
		{"host-diagnostics", providerCopy("启动诊断", "Startup diagnostics"), d.OnOpenHostDiagnostics},
		{"update-preferences", providerCopy("更新偏好与卸载", "Update preferences and uninstall"), d.OnOpenUpdatePreferences},
	} {
		if action.run != nil {
			bodyPreferenceRow(c, action.id, action.label, "", fg, muted, func() {
				if kButton(c, providerCopy("打开", "Open")).Label(action.label).Clicked() {
					action.run()
				}
			})
		}
	}
}

// desktopDiagnostics is the developer-facing remainder of the old General
// page: local runtime paths, the Electron/update probes, the verbose restart
// policy form and its explicit save. It is not part of the installed 鲸屿, so
// it lives behind a disclosure at the end of 关于.
func desktopDiagnostics(c *ui.Context, d *DesktopAccess, fg, muted ui.Color) {
	if d == nil {
		return
	}
	bodyLocalToggle(c, "general-login", i18n.T(i18n.KeySettingsDesktopOpenAtLogin), "", d.Fields.OpenAtLogin, d.OnSave == nil, fg, muted, nil)
	bodyDisclosure(c, "general-local-runtime", providerCopy("本地运行与诊断", "Local runtime and diagnostics"), func() {
		bodyHeading(c, i18n.T(i18n.KeySettingsDesktopTitle), i18n.T(i18n.KeySettingsDesktopHint), fg, muted)
		ui.Row(c).Wrap().Gap(design.Sp(2)).Children(func() {
			if d.OnDetectElectron != nil {
				if kButton(c, i18n.T(i18n.KeySettingsDesktopDetectElectron)).Clicked() {
					d.OnDetectElectron()
				}
			}
			if d.OnCheckUpdates != nil {
				if kButtonDisabled(c, i18n.T(i18n.KeySettingsDesktopCheckUpdates), d.UpdateBusy).Clicked() {
					d.OnCheckUpdates()
				}
			}
		})
		desktopRow(c, i18n.T(i18n.KeySettingsDesktopWorkspace), func() {
			if d.Fields.Workspace == nil {
				return
			}
			ui.Row(c).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				kInputRow(c, d.Fields.Workspace, coss.InputOptions{Label: i18n.T(i18n.KeySettingsDesktopWorkspace)})
				if d.OnBrowseWorkspace != nil {
					if kButton(c, i18n.T(i18n.KeySettingsDesktopBrowseWorkspace)).Clicked() {
						d.OnBrowseWorkspace()
					}
				}
			})
		}, fg, muted)
		desktopRow(c, i18n.T(i18n.KeySettingsDesktopPort), func() {
			if d.Fields.Port == nil {
				return
			}
			kInput(c, d.Fields.Port, coss.InputOptions{Label: i18n.T(i18n.KeySettingsDesktopPort)})
		}, fg, muted)
		harnessRestartPane(c, d, fg, muted)
	})
	// Theme/wallpaper → Appearance; locale/tray/login → Interface (ui-settings partition).
	save := kPrimary(c, i18n.T(i18n.KeySettingsSave), d.OnSave == nil).Label("save-desktop-config").AlignSelf(ui.Start)
	if save.Clicked() && d.OnSave != nil {
		d.OnSave()
	}
}

// desktopImmediateBool keeps independent selectors separate from the local
// runtime form. A nil setter retains the handcrafted form's explicit-save path.
func desktopImmediateBool(c *ui.Context, control ui.Element, value *bool, choice *string, trueChoice string, save func(bool) (bool, error)) {
	failure := ui.Local(control, "immediate-save-error", func() settingsRefusal { return settingsRefusal{} })
	if control.Changed() {
		next := *choice == trueChoice
		if save == nil {
			*value = next
		} else {
			accepted, err := save(next)
			*value = accepted
			failure.refuse(err)
			if err == nil && accepted != next {
				failure.say(providerCopy("设置未能保存，请重试。", "The setting was not saved; retry."))
			}
		}
	}
	settingsAlert(c, "desktop:206", failure.failed(), failure.sentence, failure.detail)
}

func desktopRow(c *ui.Context, label string, body func(), fg, muted ui.Color) {
	row := ui.Column(c.Key("desktop-row-" + label)).Gap(design.Sp(1))
	settingsSearchTarget(c, "desktop-row-"+label, label, row)
	row.Children(func() {
		ui.Text(c, label).FontSize(theme.InterfaceSize(12)).TextColor(fg)
		body()
	})
	_ = muted
}
