// Package diffsurface is the M7 Git diff work surface in the right pane.
package diffsurface

import (
	"errors"
	"strings"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/diff"
)

// Model is diff panel state for one frame.
type Model struct {
	// CaptionAdmission captures the window/Host/retained-Session owner for a
	// titlebar gesture. Global-page review modals retain this exact callback.
	CaptionAdmission func() bool
	OnOpenFile       func(path string) error
	OnOpenFileAtLine func(path string, line int) error
	// DraftReference is bound to an editable session by the workspace seat.
	DraftReferenceOwner string
	OnReferenceToDraft  func(fragment string) error
	Workbench           *Workbench
	WorkspaceRoot       string
	Unavailable         string
	ThemeID             string
	SystemDark          bool

	PathFilter *string // optional repo-relative path; empty means whole tree
	Text       *string
	ErrMsg     *string

	PRReview       *PRReviewModel
	OnOpenPRReview func(number int)
}

// LoadDiff runs git diff for root, optionally limited to relPath.
func LoadDiff(root, relPath string) (text, errMsg string) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", i18n.T(i18n.KeyDiffNoWorkspace)
	}
	var paths []string
	if strings.TrimSpace(relPath) != "" {
		paths = []string{relPath}
	}
	_ = paths
	out, err := git.DiffHEAD(root, relPath)
	if err != nil {
		if errors.Is(err, git.ErrNotRepo) {
			return "", i18n.T(i18n.KeyDiffNotRepo)
		}
		return "", errcopy.Sentence(err)
	}
	if strings.TrimSpace(out) == "" {
		return "", i18n.T(i18n.KeyDiffEmpty)
	}
	return out, ""
}

func refreshWithForce(m Model, force bool) {
	rel := ""
	if m.PathFilter != nil {
		rel = *m.PathFilter
	}
	if m.Workbench != nil && m.Workbench.BaseRef != "" {
		beginComparisonForce(m, rel, force)
		return
	}
	if m.Workbench != nil {
		m.Workbench.CancelComparison()
		m.Workbench.RequestDiffAsync(m.WorkspaceRoot, rel, force, m.Workbench.invalidate)
		text, errMsg, ready, _ := m.Workbench.PollDiffAsync(m.WorkspaceRoot, rel)
		if ready {
			if m.Text != nil {
				*m.Text = text
			}
			if m.ErrMsg != nil {
				*m.ErrMsg = errMsg
			}
		} else if force {
			if m.Text != nil {
				*m.Text = ""
			}
			if m.ErrMsg != nil {
				*m.ErrMsg = ""
			}
		}
		return
	}
	if force {
		if m.Text != nil {
			*m.Text = ""
		}
		if m.ErrMsg != nil {
			*m.ErrMsg = ""
		}
	}
	defaultDiffCache.ensure(m.WorkspaceRoot, rel, force, m.Text, m.ErrMsg, nil)
}

// View paints scoped or full-workspace git diff output.
func View(c *ui.Context, m Model) {
	th := theme.Resolve(m.ThemeID)
	colors := th.ActiveFor(c, m.SystemDark)
	fg := chrome.Color(colors.FG)
	muted := chrome.Color(colors.Muted)
	field := chrome.Color(colors.Field)
	border := chrome.Color(colors.Border)
	accent := chrome.Color(colors.Accent)

	paneBg := field
	if design.For(c).Glass || chrome.BackdropActive() {
		paneBg = ui.Transparent
	}
	ui.Column(c).Fill().MinWidth(0).Background(paneBg).Label(word("工作区差异", "Diff panel")).Children(func() {
		inPRReview := prReviewActive(m)
		ui.Row(c).MinHeight(36).Padding(design.Sp(2), design.Sp(3), design.Sp(2), design.Sp(3)).Gap(design.Sp(2)).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Children(func() {
			title := i18n.T(i18n.KeyDiffTitle)
			if inPRReview {
				title = word("PR 内联审查", "Inline PR review")
			}
			ui.Text(c, title).FontSize(theme.InterfaceSize(14)).Bold().TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if m.Unavailable != "" || !captionAdmitted(m) {
				return
			}
			copySource := ""
			if inPRReview {
				copySource = m.PRReview.Patch
			} else if m.Text != nil {
				copySource = *m.Text
			}
			if strings.TrimSpace(m.WorkspaceRoot) != "" && strings.TrimSpace(copySource) != "" {
				if widgets.Button(c, colors, i18n.T(i18n.KeyChatCopy), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
					mygo.Clipboard.WriteText(copySource)
				}
			}
			if widgets.Button(c, colors, i18n.T(i18n.KeyDiffRefresh), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(strings.TrimSpace(m.WorkspaceRoot) == "").Clicked() {
				if inPRReview && m.PRReview.OnRefresh != nil {
					m.PRReview.OnRefresh()
				} else {
					refreshWorkbench(m)
				}
			}
		})
		if m.Unavailable != "" || m.WorkspaceRoot != "" && !captionAdmitted(m) {
			reason := m.Unavailable
			if reason == "" {
				reason = word("无法确认这个工作区是本机工作区。不会运行本机 Git。", "Git needs a verified local workspace. Local Git was not run.")
			}
			ui.Text(c, reason).FontSize(theme.InterfaceSize(12)).TextColor(muted).Padding(design.Sp(3)).Role(ui.RoleStatus)
			return
		}
		// An unselected workspace is not the process working directory. Do not
		// probe Git or expose repository mutations before this guard.
		if strings.TrimSpace(m.WorkspaceRoot) == "" {
			ui.Text(c, i18n.T(i18n.KeyDiffNoWorkspace)).FontSize(theme.InterfaceSize(12)).TextColor(muted).Padding(design.Sp(3))
			return
		}
		if m.Workbench != nil {
			m.Workbench.localAdmission = m.CaptionAdmission
		}
		if inPRReview {
			paintPRReviewHeader(c, m, fg, muted)
			paintDiffControlsForSource(c, m, m.PRReview.Patch)
		} else {
			paintWorkbench(c, m, fg, muted)
			paintDiffControls(c, m)
			showHunkReview(c, m)
		}
		scope := ""
		if !inPRReview && m.PathFilter != nil {
			scope = strings.TrimSpace(*m.PathFilter)
		}
		if scope != "" {
			ui.Text(c, scope).FontSize(theme.InterfaceSize(11)).TextColor(muted).Padding(0, design.Sp(3), design.Sp(1), design.Sp(3))
		}
		design.Hairline(c, false, border)

		errMsg := ""
		text := ""
		if inPRReview {
			text = m.PRReview.Patch
			errMsg = m.PRReview.DiffErr
		} else {
			if m.ErrMsg != nil {
				errMsg = *m.ErrMsg
			}
			if m.Text != nil {
				text = *m.Text
			}
			if m.Workbench != nil && m.Workbench.CommitOpen && m.Workbench.Commit != nil && m.Workbench.Commit.Plan != nil {
				text = m.Workbench.Commit.Plan.Patch
				errMsg = ""
			}
		}
		if errMsg != "" {
			ui.Text(c, errMsg).FontSize(theme.InterfaceSize(12)).TextColor(accent).Padding(design.Sp(3), design.Sp(3), design.Sp(3), design.Sp(3))
			return
		}
		if strings.TrimSpace(text) == "" {
			loading := false
			if inPRReview {
				loading = m.PRReview.DiffLoading
			} else if m.Workbench != nil {
				loading = m.Workbench.IsDiffLoading(m.WorkspaceRoot, scope) ||
					(!m.Workbench.Loaded && m.Workbench.isReloading(m.WorkspaceRoot)) ||
					(m.Workbench.BaseRef != "" && m.Workbench.comparison != nil)
			}
			hint := i18n.T(i18n.KeyDiffHint)
			if loading {
				hint = word("正在加载差异…", "Loading diff…")
			} else if inPRReview {
				hint = word("该 PR 暂无可展示的代码差异。", "No diff changes in this PR.")
			}
			ui.Text(c, hint).FontSize(theme.InterfaceSize(12)).TextColor(muted).
				Padding(design.Sp(3), design.Sp(3), design.Sp(3), design.Sp(3))
			return
		}

		tokens := design.For(c)
		paintPatchFiles(c, m, text, diff.Style{
			FontSize: theme.CodeSize(11),
			FG:       fg,
			Add:      tokens.SuccessForeground,
			Del:      tokens.DestructiveForeground,
			Hunk:     accent,
			File:     muted,
			Muted:    muted,
		})
	})
}
