package launcher

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/update"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// UpdateCenter is shared by the real update modal and Versions. Release rows
// stay compact; notes and package details expand only for the selected row.
func UpdateCenter(c *ui.Context, m Model) {
	updateCenter(c, m, false)
}

// UpdateCenterBody leaves download/install actions in the modal's fixed footer.
func UpdateCenterBody(c *ui.Context, m Model) {
	updateCenter(c, m, true)
}

func UpdateCenterFooter(c *ui.Context, m Model) {
	pal := resolveLauncherPalette(m.ThemeID, m.SystemDark)
	releaseStrip(c, pal, m)
}

func updateCenter(c *ui.Context, m Model, fixedFooter bool) {
	pal := resolveLauncherPalette(m.ThemeID, m.SystemDark)
	ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).Children(func() {
		ui.Text(c, releaseText("当前版本：", "Current version: ")+nonempty(m.Version, "dev")).FontSize(theme.InterfaceSize(14)).TextColor(pal.primary)
		ui.Row(c).FillWidth().Gap(design.Sp(3)).AlignItems(ui.Center).Children(func() {
			if m.OnSetAutoDownload != nil {
				enabled := m.ReleaseAutoDownload
				if coss.Checkbox(c, &enabled, releaseText("有新版本时在后台自动下载", "Download new versions automatically in the background"), coss.CheckOptions{}).Grow(1).Changed() {
					m.OnSetAutoDownload(enabled)
				}
			} else {
				ui.Box(c).Grow(1)
			}
			if ghostSmall(c, pal, releaseText("检查更新", "Check for updates")).Disabled(m.ReleaseBusy || m.ReleaseRefreshing).Clicked() && m.OnRefreshReleases != nil {
				m.OnRefreshReleases()
			}
		})
		if !fixedFooter {
			releaseStrip(c, pal, m)
		}
		verdict := update.SummarizeNativeCatalog(m.Releases, m.Version, !m.VendorReady)
		if verdict.Kind == update.CatalogIncompatible {
			reason := m.UpdateIncompatibleReason
			if reason == "" {
				if code := verdict.IncompatibleKind.ErrCopyCode(); code != "" {
					reason = errcopy.SentenceFor(code, "")
				}
			}
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(3)).AlignItems(ui.Center).
				Background(pal.warnBG).Border(1, pal.warnBorder).Radius(theme.ContextRadii(c).LG).
				Padding(design.Sp(2.5), design.Sp(3)).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(design.Sp(1)).Children(func() {
					latestVer := strings.TrimPrefix(strings.TrimSpace(verdict.LatestPublished.Version), "v")
					ui.Text(c, fmt.Sprintf(releaseText("检测到新版本 v%s（需手动更新）", "New version v%s found (manual update)"), latestVer)).
						FontSize(theme.InterfaceSize(13)).FontWeight(600).TextColor(pal.kindFG)
					if reason != "" {
						ui.Text(c, reason).FillWidth().MinWidth(0).MaxLines(3).FontSize(theme.InterfaceSize(12)).TextColor(pal.secondary)
					}
				})
				if m.OnOpenReleasesPage != nil && ghostSmall(c, pal, releaseText("前往发布页", "Open Releases")).Clicked() {
					m.OnOpenReleasesPage()
				}
			})
		}
		latest := verdict.LatestPublished.Version
		if latest == "" {
			for _, release := range m.Releases {
				if !release.Prerelease && (latest == "" || update.CompareVersions(release.Version, latest) > 0) {
					latest = release.Version
				}
			}
		}
		for _, release := range m.Releases {
			r := release
			row := ui.Column(c.Key("release-"+r.PackageKey())).FillWidth().MinWidth(0).Border(1, pal.borderL2).Radius(theme.ContextRadii(c).LG).Clip()
			shouldAutoExpand := verdict.Kind == update.CatalogIncompatible && r.PackageKey() == verdict.LatestPublished.PackageKey()
			expanded := ui.Local(row, "expanded", func() bool {
				return shouldAutoExpand
			})
			lastAuto := ui.Local(row, "autoExpanded", func() bool {
				return shouldAutoExpand
			})
			if shouldAutoExpand && !*lastAuto {
				*expanded = true
			}
			*lastAuto = shouldAutoExpand
			row.Children(func() {
				header := coss.Button(c, "", coss.ButtonOptions{
					Variant: coss.ButtonGhost,
					Size:    coss.ButtonXL,
					Label:   r.Tag,
					Content: func() {
						ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
							ui.Text(c, r.Tag).FontSize(theme.InterfaceSize(14)).FontWeight(600).TextColor(pal.primary)
							if update.CompareVersions(r.Version, m.Version) == 0 {
								releaseBadge(c, pal, releaseText("当前", "Current"))
							}
							if r.Version == latest {
								releaseBadge(c, pal, releaseText("最新", "Latest"))
							}
							if r.Prerelease {
								releaseBadge(c, pal, releaseText("预发布", "Prerelease"))
							}
							if !r.Prerelease && update.CompareVersions(r.Version, m.Version) > 0 &&
								(!r.IsAvailable() || (!m.VendorReady && !r.RuntimeIncluded)) {
								ui.Text(c, releaseText("不可自动安装", "Manual update")).
									FontSize(theme.InterfaceSize(11)).TextColor(pal.kindFG).Background(pal.warnBG).
									Padding(design.Sp(0.5), design.Sp(1.5)).Radius(theme.ContextRadii(c).XS)
							}
							ui.Box(c).Grow(1)
							if r.PublishedAt != "" {
								ui.Text(c, releaseDate(r.PublishedAt)).FontSize(theme.InterfaceSize(11)).TextColor(pal.tertiary)
							}
							arrow := "⌄"
							if *expanded {
								arrow = "⌃"
							}
							ui.Text(c, arrow).TextColor(pal.secondary)
						})
					},
				}).FillWidth().MinWidth(0).Background(chrome.FrostInset(pal.colors, m.SystemDark, pal.sidebar)).Padding(design.Sp(3)).Radius(0).Expanded(*expanded)
				if header.Clicked() {
					*expanded = !*expanded
				}
				if !*expanded {
					return
				}
				ui.Column(c).FillWidth().MinWidth(0).Padding(design.Sp(3)).Gap(design.Sp(2)).Children(func() {
					variant := releaseText("完整安装包", "Full installer")
					if r.IsDelta() {
						variant = releaseText("差量更新", "Delta update")
					}
					if r.RuntimeIncluded {
						variant += releaseText(" · 包含 Host 运行时", " · Includes Host runtime")
					}
					ui.Text(c, fmt.Sprintf("%s · %s/%s · %.1f MiB", variant, r.Platform, r.Arch, float64(r.DownloadBytes())/(1<<20))).FontSize(theme.InterfaceSize(12)).TextColor(pal.secondary)
					if r.Delta != nil {
						ui.Text(c, releaseText("基于版本：", "Base version: ")+r.Delta.BaseVersion).FontSize(theme.InterfaceSize(12)).TextColor(pal.secondary)
					}
					releaseNotes(c, pal, r)
					unavailable := ""
					if r.UnavailableKind != update.IncompatNone {
						if code := r.UnavailableKind.ErrCopyCode(); code != "" {
							unavailable = errcopy.SentenceFor(code, "")
						} else {
							unavailable = errcopy.SentenceFor(update.IncompatMetadata.ErrCopyCode(), "")
						}
					}
					if unavailable == "" && r.UnavailableReason != "" {
						unavailable = errcopy.SentenceFor(update.IncompatMetadata.ErrCopyCode(), "")
					}
					if unavailable == "" && !m.VendorReady && !r.RuntimeIncluded {
						unavailable = errcopy.SentenceFor(update.IncompatRuntimeRequired.ErrCopyCode(), "")
					}
					if unavailable != "" {
						ui.Text(c, unavailable).FontSize(theme.InterfaceSize(12)).TextColor(pal.secondary)
					}
					canDownload := r.IsAvailable() && (m.VendorReady || r.RuntimeIncluded) && unavailable == ""
					if primaryBtn(c, pal, releaseText("下载此版本", "Download this version")).Disabled(m.ReleaseBusy || m.ReleaseRefreshing || !canDownload).Clicked() && m.OnInstallRelease != nil {
						if m.OnSelectRelease != nil {
							m.OnSelectRelease(r.PackageKey())
						}
						m.OnInstallRelease(r.PackageKey())
					}
				})
			})
		}
		if len(m.Releases) == 0 && !m.ReleaseBusy && !m.ReleaseRefreshing {
			ui.Text(c, releaseText("暂无兼容发布。", "No compatible releases available.")).TextColor(pal.tertiary)
		}
	})
}

func releaseBadge(c *ui.Context, pal launcherPalette, text string) {
	ui.Text(c, text).FontSize(theme.InterfaceSize(11)).TextColor(pal.accent).Background(pal.navActive).Padding(design.Sp(0.5), design.Sp(1.5)).Radius(theme.ContextRadii(c).XS)
}
func releaseDate(raw string) string {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Local().Format("2006-01-02 15:04")
	}
	return raw
}
func releaseNotes(c *ui.Context, pal launcherPalette, r update.NativeRelease) {
	seat := ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2))
	lang := ui.Local(seat, "notes-language", func() string {
		if releaseText("zh", "en") == "zh" {
			return "zh"
		}
		return "en"
	})
	seat.Children(func() {
		if r.NotesZH != "" && r.NotesEN != "" {
			ui.Row(c).Gap(design.Sp(2)).Role(ui.RoleTabList).FocusGroup(ui.Horizontal).Children(func() {
				for _, option := range []struct{ id, label string }{{"zh", "中文"}, {"en", "English"}} {
					if ghostSmall(c, pal, option.label).Role(ui.RoleTab).Checked(*lang == option.id).Clicked() {
						*lang = option.id
					}
				}
			})
		}
		notes := r.Notes
		if *lang == "zh" && r.NotesZH != "" {
			notes = r.NotesZH
		}
		if *lang == "en" && r.NotesEN != "" {
			notes = r.NotesEN
		}
		if notes != "" {
			ui.Text(c, notes).FontSize(theme.InterfaceSize(13)).FixedLineHeight(theme.InterfaceSize(20)).TextColor(pal.secondary).Selectable()
		}
	})
}
