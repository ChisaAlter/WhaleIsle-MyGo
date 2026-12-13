package chrome

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

const WorkspaceTrailingHeight float32 = 32
const WorkspaceTrailingTop float32 = 8

// WorkspaceTrailingModel is the shell.titlebar.trailing producer. Session/log
// actions stay with the shell owner (order 10); Git is order 20 and panels 40.
// WorkspaceRoot is the retained main-view Session cwd, not an arbitrary pane.
type WorkspaceTrailingModel struct {
	Git                                           *GitBadge
	Status                                        *git.RepositoryStatus
	WorkspaceRoot, Density                        string
	GitLoaded, GitBusy, ManagedSession, HideGit   bool
	GlobalPage                                    bool
	ChangeRequestOpen                             bool
	ChangeRequestShort                            string
	OnGitAction                                   func(action string)
	OnGitMenuOpen                                 func()
	RenderBranches                                func(*ui.Context, ui.Element, *bool)
	RenderGitActivity                             func(*ui.Context)
	ShowTerminal, TerminalAvailable, TerminalOpen bool
	ShowSurfaces, SurfacesOpen                    bool
	TerminalShortcut, SurfacesShortcut            string
	OnToggleTerminal, OnToggleSurfaces            func()
}
type captionGitAction struct {
	id, label, icon, hint string
	disabled              bool
}

func captionWord(zh, en string) string {
	if i18n.Speaks("zh") {
		return zh
	}
	return en
}

// WorkspaceTrailing returns a 32px row at y=8 of the 48px control plate. The
// surrounding shell title row is min52/auto; it must not duplicate these controls
// in the conversation row.
// Controllers/dialogs remain owned and mounted outside visibility preferences.
func WorkspaceTrailing(c *ui.Context, m WorkspaceTrailingModel) {
	ui.Row(c.Key("workspace-titlebar-trailing")).Height(WorkspaceTrailingHeight).Shrink(0).AlignItems(ui.Center).Gap(design.Sp(2)).Children(func() {
		if !m.HideGit && !m.ManagedSession && m.GitLoaded && strings.TrimSpace(m.WorkspaceRoot) != "" && m.Status != nil {
			captionGit(c, m)
		}
		if m.ShowTerminal || m.ShowSurfaces {
			ui.Row(c).Height(32).Gap(design.Sp(1)).Children(func() {
				if m.ShowTerminal {
					captionPanelToggle(c, "terminal", captionWord("切换终端抽屉", "Toggle terminal drawer"), captionWord("终端抽屉不可用", "Terminal drawer unavailable"), m.TerminalShortcut, m.TerminalOpen, m.TerminalAvailable && m.OnToggleTerminal != nil, m.OnToggleTerminal)
				}
				if m.ShowSurfaces {
					captionPanelToggle(c, "surfaces", captionWord("切换右侧栏", "Toggle right panel"), captionWord("当前页面没有右侧栏", "No right panel on this page"), m.SurfacesShortcut, m.SurfacesOpen, m.OnToggleSurfaces != nil, m.OnToggleSurfaces)
				}
			})
		}
	})
	if !m.ManagedSession && m.RenderGitActivity != nil {
		m.RenderGitActivity(c)
	}
}
func captionPanelToggle(c *ui.Context, icon, label, unavailable, chord string, pressed, enabled bool, run func()) {
	hint := label
	if chord != "" {
		hint += " (" + chord + ")"
	}
	if !enabled && unavailable != "" {
		hint = unavailable
	}
	if !enabled {
		// Disabled controls do not receive hover events. Let their wrapper
		// explain the state without making the control clickable or focusable.
		ui.Row(c).Width(32).Height(32).Tooltip(hint).Children(func() {
			captionPanelButton(c, icon, label, "", pressed, false, nil)
		})
		return
	}
	captionPanelButton(c, icon, label, hint, pressed, true, run)
}

func captionPanelButton(c *ui.Context, icon, label, hint string, pressed, enabled bool, run func()) {
	b := ui.ButtonBase(c).Width(32).Height(32).Padding(0).BorderWidth(0).Radius(design.Sp(1)).Justify(ui.Center).AlignItems(ui.Center).Background(ui.Transparent).Label(label).Tooltip(hint).Checked(pressed).Disabled(!enabled)
	ink := c.Theme().TextMuted
	if pressed {
		ink = c.Theme().Text
		b.Background(c.Theme().Surface)
	}
	b.Children(func() { ui.Icon(c, workspaceTrailingIcons[icon]).Size(14, 14).TextColor(ink) })
	if b.Clicked() && run != nil {
		run()
	}
}

func captionGitHoverBg(c *ui.Context) ui.Color {
	if c.Theme().Dark {
		return design.TW.White.Alpha(0.08)
	}
	return design.TW.Black.Alpha(0.06)
}

func captionGit(c *ui.Context, m WorkspaceTrailingModel) {
	if !m.Status.IsRepo {
		if m.GlobalPage {
			return
		}
		a := captionGitAction{id: "init", label: captionWord("初始化 Git", "Initialize Git"), icon: "branch", disabled: m.GitBusy}
		captionGitButton(c, m, a, m.Density != "compact").Radius(design.RadiusXL).Border(.5, c.Theme().Border)
		return
	}
	compact := m.Density == "compact"
	branchLabelMax := float32(128)
	actionLabelMax := float32(132)
	if m.Density == "cozy" {
		branchLabelMax = 76
		actionLabelMax = 88
	}
	toolbar := ui.Row(c.Key("caption-git-toolbar")).Label(i18n.Pick("Git 工具栏", "Git toolbar")).Height(27).Shrink(0).Gap(0).Border(.5, c.Theme().Border).Radius(design.RadiusXL).Clip().AlignItems(ui.Center)
	toolbar.Children(func() {
		branch := m.Status.Branch
		if branch == "" && m.Git != nil {
			branch = m.Git.Branch
		}
		if branch == "" {
			branch = captionWord("选择分支", "Select branch")
		}
		branchPart := ui.Row(c.Key("caption-git-branch")).Height(27).Shrink(0).Gap(0)
		branchPart.Children(func() {
			padding := float32(10)
			if compact {
				padding = 8
			}
			anchor := ui.ButtonBase(c).Height(27).Padding(0, padding).Gap(0).BorderWidth(0).Radius(0).Background(ui.Transparent).Label(captionWord("切换分支", "Switch branch")).Tooltip(branch).Disabled(m.GitBusy || m.RenderBranches == nil).FocusRing(false)
			branchOpen := ui.Local(anchor, "branch-open", func() bool { return false })
			if m.GitBusy {
				*branchOpen = false
			}
			if anchor.Clicked() {
				*branchOpen = !*branchOpen
			}
			if m.RenderBranches != nil {
				m.RenderBranches(c, anchor, branchOpen)
			}
			anchor.Expanded(*branchOpen)
			if anchor.Hovered() || anchor.FocusVisible() || *branchOpen {
				anchor.Background(captionGitHoverBg(c))
			}
			anchor.Children(func() {
				ui.Icon(c, workspaceTrailingIcons["branch"]).Size(14, 14).Shrink(0).TextColor(c.Theme().Text)
				if !compact {
					captionGitStaticLabel(c, branch, "branch", branchLabelMax)
				}
				ui.Icon(c, workspaceTrailingIcons["chevron"]).Size(14, 14).Shrink(0).Margin(0, 0, 0, design.Sp(1)).TextColor(c.Theme().Text)
			})
		})
		captionGitRule(c)
		quick := resolveCaptionQuick(m)
		// A disabled button cannot own a toolkit tooltip. Keep its reason on
		// the enabled presentation wrapper, as the reference span does.
		actionTip := quick.hint
		if actionTip == "" && compact {
			actionTip = quick.label
		}
		actionPart := ui.Row(c.Key("caption-git-action")).Height(27).Shrink(0).Gap(0).Tooltip(actionTip)
		actionPart.Children(func() {
			primary := captionGitControl(c, m, quick, !compact).Gap(0)
			if compact {
				primary.Padding(0, design.Sp(2))
			}
			captionGitRule(c)
			optionsLabel := captionWord("Git 操作选项", "Git action options")
			trigger := ui.ButtonBase(c).Width(24).Height(27).Padding(0).Justify(ui.Center).AlignItems(ui.Center).BorderWidth(0).Radius(0).Background(ui.Transparent).Label(optionsLabel).Tooltip(optionsLabel).Disabled(m.GitBusy).FocusRing(false)
			trigger.Children(func() { ui.Icon(c, workspaceTrailingIcons["chevron"]).Size(14, 14).TextColor(c.Theme().Text) })
			open := ui.Local(trigger, "menu-open", func() bool { return false })
			if m.GitBusy {
				*open = false
			}
			if trigger.Clicked() {
				*open = !*open
				if *open && m.OnGitMenuOpen != nil {
					m.OnGitMenuOpen()
				}
			}
			ui.PopoverBase(c.Key("caption-git-menu"), trigger, open, func(panel ui.Element) {
				panel = MenuSurface(panel.MinWidth(144).MaxWidth(360).Padding(design.Sp(1)).Gap(0).Role(ui.RoleMenu), c.Theme().Surface, c.Theme().Border, theme.ContextRadii(c).MD)
				// The menu fades in over the popover token, as every floating card
				// does: a PopoverBase panel cannot play PopoverTransition (it is born
				// in the frame it opens), so Reveal runs the enter by hand.
				panel = PopoverReveal(c, panel)
				panel.Children(func() {
					for _, action := range captionMenuActions(m) {
						a := action
						hint := ""
						if a.disabled {
							hint = a.hint
						}
						ui.Row(c).FillWidth().Height(36).Shrink(0).Tooltip(hint).Children(func() {
							row := captionGitButton(c, m, a, true).FillWidth().Justify(ui.Start).Height(36).Padding(design.Sp(1.5), design.Sp(2)).Role(ui.RoleMenuItem).Radius(design.RadiusMD)
							if row.Clicked() {
								*open = false
							}
						})
					}
					if m.Status.Branch == "" {
						ui.Text(c, captionWord("当前处于 detached HEAD", "Currently on detached HEAD")).FillWidth().Padding(design.Sp(2), design.Sp(2.5)).FontSize(theme.InterfaceSize(12)).TextColor(c.Theme().TextMuted)
					} else if !m.Status.Dirty && m.Status.Behind > 0 && m.Status.Ahead == 0 {
						ui.Text(c, captionWord("分支落后，请先拉取", "Branch is behind; pull first")).FillWidth().Padding(design.Sp(2), design.Sp(2.5)).FontSize(theme.InterfaceSize(12)).TextColor(c.Theme().TextMuted)
					}
				})
			})
			trigger.Expanded(*open)
			if trigger.Hovered() || trigger.FocusVisible() || *open {
				trigger.Background(captionGitHoverBg(c))
			}
			primary.Children(func() {
				ui.Icon(c, workspaceTrailingIcons[quick.icon]).Size(14, 14).Shrink(0).TextColor(c.Theme().Text)
				if !compact {
					captionGitStaticLabel(c, quick.label, "action", actionLabelMax)
				}
			})
			if primary.Clicked() {
				captionRun(m, quick.id)
			}
		})
	})
}
func captionGitRule(c *ui.Context) {
	design.Hairline(c, true, c.Theme().Border).Height(16)
}
func captionGitControl(c *ui.Context, m WorkspaceTrailingModel, a captionGitAction, label bool) ui.Element {
	disabled := a.disabled || !captionCanRun(m, a.id)
	hint := ""
	if a.disabled {
		hint = a.hint
	}
	b := ui.ButtonBase(c).Height(27).Padding(0, design.Sp(2.5)).Gap(design.Sp(1)).BorderWidth(0).Radius(0).Background(ui.Transparent).Label(a.label).Tooltip(hint).Disabled(disabled).AlignItems(ui.Center).Justify(ui.Center).FocusRing(false)
	if !label {
		b.Padding(0, design.Sp(2))
		if hint == "" {
			b.Tooltip(a.label)
		}
	}
	if !disabled && (b.Hovered() || b.FocusVisible()) {
		b.Background(captionGitHoverBg(c))
	}
	return b
}
func captionGitButton(c *ui.Context, m WorkspaceTrailingModel, a captionGitAction, label bool) ui.Element {
	b := captionGitControl(c, m, a, label)
	b.Children(func() {
		ui.Icon(c, workspaceTrailingIcons[a.icon]).Size(14, 14).TextColor(c.Theme().Text)
		if label {
			ui.Text(c, a.label).SingleLine().FontSize(theme.InterfaceSize(12)).TextColor(c.Theme().Text)
		}
	})
	if b.Clicked() {
		captionRun(m, a.id)
	}
	return b
}
func captionCanRun(m WorkspaceTrailingModel, id string) bool {
	if id == "" {
		return false
	}
	if m.OnGitAction != nil {
		return true
	}
	if m.Git == nil {
		return false
	}
	switch id {
	case "commit":
		return m.Git.OnCommit != nil
	case "push":
		return m.Git.OnPush != nil
	case "pull":
		return m.Git.OnPull != nil
	case "open_pr":
		return m.Git.OnPRView != nil
	case "create_pr":
		return m.Git.OnPRCreate != nil
	}
	return false
}
func captionRun(m WorkspaceTrailingModel, id string) {
	if m.OnGitAction != nil {
		m.OnGitAction(id)
		return
	}
	if m.Git == nil {
		return
	}
	var f func()
	switch id {
	case "commit":
		f = m.Git.OnCommit
	case "push":
		f = m.Git.OnPush
	case "pull":
		f = m.Git.OnPull
	case "open_pr":
		f = m.Git.OnPRView
	case "create_pr":
		f = m.Git.OnPRCreate
	}
	if f != nil {
		f()
	}
}
func captionPRShort(m WorkspaceTrailingModel) string {
	if m.ChangeRequestShort != "" {
		return m.ChangeRequestShort
	}
	return "PR"
}
func captionMenuActions(m WorkspaceTrailingModel) []captionGitAction {
	s := m.Status
	items := []captionGitAction{{"commit", "Commit", "commit", captionWord("请先修改工作区文件", "Make changes before committing"), m.GitBusy || !s.Dirty}}
	if s.HasOrigin {
		items = append(items, captionGitAction{"push", "Push", "push", captionWord("需要可推送的本地分支及提交，且分支不能落后", "Requires local commits on a branch that is not behind upstream"), m.GitBusy || !s.CanPush()})
		id, label := "create_pr", "Create "+captionPRShort(m)
		disabled := !s.CanCreatePR()
		if m.ChangeRequestOpen {
			id = "open_pr"
			label = "View " + captionPRShort(m)
			disabled = false
		}
		items = append(items, captionGitAction{id, label, "pr", captionWord("请先提交更改，并确认分支含有待合并提交", "Commit changes and ensure the branch has commits to merge"), m.GitBusy || disabled})
	} else {
		items = append(items, captionGitAction{"publish", "Publish repository", "push", "", m.GitBusy})
	}
	return items
}

// Pinned ui-git/git-logic.ts resolveQuickAction, evaluated from the same retained
// Session's status snapshot. Actions name existing controller review paths.
func resolveCaptionQuick(m WorkspaceTrailingModel) captionGitAction {
	a := captionGitAction{label: "Commit", icon: "commit", disabled: true}
	if m.GitBusy {
		a.hint = captionWord("Git 操作进行中", "Git action in progress")
		return a
	}
	s := m.Status
	if s == nil {
		a.hint = captionWord("Git 状态暂不可用", "Git status unavailable")
		return a
	}
	if s.Branch == "" {
		a.hint = captionWord("请先创建并切换到分支", "Create and check out a branch first")
		return a
	}
	makeAction := func(id, label, icon string) captionGitAction {
		return captionGitAction{id: id, label: label, icon: icon}
	}
	view := func() captionGitAction {
		return makeAction("open_pr", "View "+captionPRShort(m), "pr")
	}
	push := func() captionGitAction {
		if s.AheadUnreliable && s.Ahead == 0 {
			return makeAction("push", "Push", "push")
		}
		if m.ChangeRequestOpen || s.IsDefault {
			id := "push"
			if s.IsDefault {
				id = "commit_push"
			}
			return makeAction(id, "Push", "push")
		}
		return makeAction("create_pr", "Push & create "+captionPRShort(m), "push")
	}
	if s.Dirty {
		if !s.HasUpstream && !s.HasOrigin {
			return makeAction("commit", a.label, "commit")
		}
		if m.ChangeRequestOpen || s.IsDefault {
			return makeAction("commit_push", "Commit & push", "push")
		}
		return makeAction("commit_push_pr", "Commit, push & "+captionPRShort(m), "push")
	}
	if !s.HasUpstream {
		if !s.HasOrigin {
			if m.ChangeRequestOpen && s.Ahead == 0 {
				return view()
			}
			return makeAction("publish", "Publish repository", "push")
		}
		if s.Ahead == 0 && !s.AheadUnreliable {
			if m.ChangeRequestOpen {
				return view()
			}
			a.label = "Push"
			a.icon = "push"
			a.hint = captionWord("没有待推送的本地提交", "No local commits to push")
			return a
		}
		return push()
	}
	if s.Ahead > 0 && s.Behind > 0 {
		a.label = "Sync branch"
		a.icon = "push"
		a.hint = captionWord("分支已分叉，请先合并或变基", "Branch has diverged; merge or rebase first")
		return a
	}
	if s.Behind > 0 {
		return makeAction("pull", "Pull", "push")
	}
	if s.Ahead > 0 || s.AheadUnreliable {
		return push()
	}
	if m.ChangeRequestOpen && s.HasUpstream {
		return view()
	}
	if s.AheadOfDefault > 0 && !s.IsDefault {
		return makeAction("create_pr", "Create "+captionPRShort(m), "push")
	}
	a.hint = captionWord("分支已是最新，无需操作", "Branch is up to date")
	return a
}
