package diffsurface

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
)

// PRReviewBadgeTone maps semantic PR/check states to coss.Badge variants
// without introducing desktop/app imports into diffsurface.
type PRReviewBadgeTone uint8

const (
	PRReviewBadgeNeutral PRReviewBadgeTone = iota
	PRReviewBadgeSuccess
	PRReviewBadgeWarning
	PRReviewBadgeError
	PRReviewBadgeInfo
)

// PRReviewCheckItem is one CI check entry rendered in the collapsible checks list.
type PRReviewCheckItem struct {
	Name     string
	State    string
	Tone     PRReviewBadgeTone
	Workflow string
	Link     string
}

// PRReviewModel carries pure UI state and callbacks for read-only inline PR
// review inside the right-pane diff workbench.
type PRReviewModel struct {
	Active         bool
	Number         int
	Title          string
	Body           string
	State          string
	IsDraft        bool
	ReviewDecision string
	Mergeable      string
	HeadRefName    string
	BaseRefName    string
	URL            string
	CheckSummary   string
	CheckTone      PRReviewBadgeTone
	Checks         []PRReviewCheckItem
	ChecksLoaded   bool
	ChecksLoading  bool
	ChecksErr      string
	Patch          string
	PatchTruncated bool
	DiffLoading    bool
	DiffErr        string
	ActionBusy     bool
	ActionErr      string

	OnBackToWorktree func()
	OnRefresh        func()
	OnRefreshChecks  func()
	OnMarkReady      func()
	OnEditSave       func(title, body string)
	OnOpenExternal   func()
	OnOpenCheckLink  func(link string)
}

type prReviewUIState struct {
	checksOpen bool
	editing    bool
	editPRNum  int
	editTitle  string
	editBody   string
}

func prReviewActive(m Model) bool {
	return m.PRReview != nil && m.PRReview.Active
}

func prReviewBadgeVariant(tone PRReviewBadgeTone) coss.BadgeVariant {
	switch tone {
	case PRReviewBadgeSuccess:
		return coss.BadgeSuccess
	case PRReviewBadgeWarning:
		return coss.BadgeWarning
	case PRReviewBadgeError:
		return coss.BadgeError
	case PRReviewBadgeInfo:
		return coss.BadgeInfo
	default:
		return coss.BadgeOutline
	}
}

func prReviewDecisionBadge(decision string) (string, PRReviewBadgeTone) {
	switch strings.ToUpper(strings.TrimSpace(decision)) {
	case "APPROVED":
		return word("已批准", "Approved"), PRReviewBadgeSuccess
	case "CHANGES_REQUESTED":
		return word("需修改", "Changes requested"), PRReviewBadgeError
	case "REVIEW_REQUIRED":
		return word("待审阅", "Review required"), PRReviewBadgeWarning
	default:
		return "", PRReviewBadgeNeutral
	}
}

func prReviewMergeableBadge(mergeable string) (string, PRReviewBadgeTone) {
	switch strings.ToUpper(strings.TrimSpace(mergeable)) {
	case "MERGEABLE":
		return word("可合并", "Mergeable"), PRReviewBadgeSuccess
	case "CONFLICTING":
		return word("有冲突", "Conflicting"), PRReviewBadgeError
	default:
		return "", PRReviewBadgeNeutral
	}
}

func paintPRReviewHeader(c *ui.Context, m Model, fg, muted ui.Color) {
	pr := m.PRReview
	if pr == nil || !pr.Active {
		return
	}
	uiState := ui.Local(c.Root(), "diffsurface-pr-review-ui", func() prReviewUIState {
		return prReviewUIState{}
	})
	if uiState.editPRNum != pr.Number {
		uiState.editing = false
		uiState.editPRNum = pr.Number
	}

	ui.Column(c.Key("pr-review-header")).FillWidth().MinWidth(0).Shrink(0).
		Padding(design.Sp(1.5), design.Sp(3), design.Sp(1.5), design.Sp(3)).Gap(design.Sp(1.5)).
		Children(func() {
			// Title + branch flow + action buttons.
			ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
				heading := fmt.Sprintf("PR #%d", pr.Number)
				if t := strings.TrimSpace(pr.Title); t != "" {
					heading = fmt.Sprintf("#%d %s", pr.Number, t)
				}
				ui.Text(c, heading).FontSize(fonttheme.InterfaceSize(13)).Bold().TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if pr.OnBackToWorktree != nil {
					if coss.Button(c, word("返回工作区差异", "Back to worktree diff"), coss.ButtonOptions{
						Variant: coss.ButtonOutline,
						Size:    coss.ButtonXS,
						Key:     "pr-review-back",
					}).Shrink(0).Clicked() {
						pr.OnBackToWorktree()
					}
				}
			})

			// Metadata badges + PR actions.
			ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(design.Sp(1)).Children(func() {
				if pr.HeadRefName != "" && pr.BaseRefName != "" {
					ui.Text(c, pr.HeadRefName+" → "+pr.BaseRefName).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Shrink(0).SingleLine()
				}
				if pr.IsDraft {
					coss.Badge(c, word("草稿", "Draft"), coss.BadgeOptions{Variant: coss.BadgeWarning, Size: coss.BadgeSM, Key: "pr-badge-draft"})
				} else if s := strings.TrimSpace(pr.State); s != "" {
					tone := PRReviewBadgeInfo
					if strings.EqualFold(s, "MERGED") {
						tone = PRReviewBadgeSuccess
					} else if strings.EqualFold(s, "CLOSED") {
						tone = PRReviewBadgeNeutral
					}
					coss.Badge(c, s, coss.BadgeOptions{Variant: prReviewBadgeVariant(tone), Size: coss.BadgeSM, Key: "pr-badge-state"})
				}
				if label, tone := prReviewDecisionBadge(pr.ReviewDecision); label != "" {
					coss.Badge(c, label, coss.BadgeOptions{Variant: prReviewBadgeVariant(tone), Size: coss.BadgeSM, Key: "pr-badge-review"})
				}
				if label, tone := prReviewMergeableBadge(pr.Mergeable); label != "" {
					coss.Badge(c, label, coss.BadgeOptions{Variant: prReviewBadgeVariant(tone), Size: coss.BadgeSM, Key: "pr-badge-mergeable"})
				}
				if pr.CheckSummary != "" {
					coss.Badge(c, pr.CheckSummary, coss.BadgeOptions{Variant: prReviewBadgeVariant(pr.CheckTone), Size: coss.BadgeSM, Key: "pr-badge-ci"})
				}
				ui.Box(c).Grow(1).MinWidth(0)
				if pr.IsDraft && pr.OnMarkReady != nil {
					if coss.Button(c, word("转为可审阅", "Mark ready"), coss.ButtonOptions{
						Variant: coss.ButtonDefault,
						Size:    coss.ButtonXS,
						Loading: pr.ActionBusy,
						Key:     "pr-review-ready",
					}).Shrink(0).Clicked() {
						pr.OnMarkReady()
					}
				}
				if pr.OnEditSave != nil {
					if coss.Button(c, word("编辑 PR", "Edit PR"), coss.ButtonOptions{
						Variant:  coss.ButtonOutline,
						Size:     coss.ButtonXS,
						Disabled: pr.ActionBusy,
						Pressed:  uiState.editing,
						Key:      "pr-review-edit",
					}).Shrink(0).Clicked() {
						if !uiState.editing {
							uiState.editPRNum = pr.Number
							uiState.editTitle = pr.Title
							uiState.editBody = pr.Body
						}
						uiState.editing = !uiState.editing
					}
				}
				if pr.OnOpenExternal != nil && strings.TrimSpace(pr.URL) != "" {
					if coss.Button(c, word("浏览器打开", "Open in browser"), coss.ButtonOptions{
						Variant: coss.ButtonGhost,
						Size:    coss.ButtonXS,
						Key:     "pr-review-open",
					}).Shrink(0).Clicked() {
						pr.OnOpenExternal()
					}
				}
			})

			// Inline edit form (title & body).
			if uiState.editing && pr.OnEditSave != nil {
				ui.Column(c.Key("pr-review-edit-form")).FillWidth().MinWidth(0).Gap(design.Sp(1)).Children(func() {
					coss.Input(c, &uiState.editTitle, coss.InputOptions{
						Size:        coss.InputSM,
						Disabled:    pr.ActionBusy,
						Placeholder: word("PR 标题", "PR title"),
					})
					coss.Textarea(c, &uiState.editBody, coss.TextareaOptions{
						Size:        coss.InputSM,
						Disabled:    pr.ActionBusy,
						MaxLines:    6,
						Placeholder: word("PR 正文", "PR body"),
					})
					ui.Row(c).FillWidth().Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
						if coss.Button(c, word("保存更改", "Save changes"), coss.ButtonOptions{
							Variant: coss.ButtonDefault,
							Size:    coss.ButtonXS,
							Loading: pr.ActionBusy,
							Key:     "pr-edit-save",
						}).Shrink(0).Clicked() {
							pr.OnEditSave(uiState.editTitle, uiState.editBody)
							uiState.editing = false
						}
						if coss.Button(c, word("取消", "Cancel"), coss.ButtonOptions{
							Variant:  coss.ButtonGhost,
							Size:     coss.ButtonXS,
							Disabled: pr.ActionBusy,
							Key:      "pr-edit-cancel",
						}).Shrink(0).Clicked() {
							uiState.editing = false
						}
					})
				})
			}

			// Collapsible CI checks toggle row.
			ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(design.Sp(1)).Children(func() {
				checksLabel := word("CI 检查", "CI checks")
				if pr.ChecksLoaded {
					checksLabel = fmt.Sprintf("%s (%d)", checksLabel, len(pr.Checks))
				}
				if coss.Button(c, checksLabel, coss.ButtonOptions{
					Variant: coss.ButtonOutline,
					Size:    coss.ButtonXS,
					Pressed: uiState.checksOpen,
					Loading: pr.ChecksLoading,
					Key:     "pr-checks-toggle",
				}).Shrink(0).Clicked() {
					uiState.checksOpen = !uiState.checksOpen
				}
				if pr.OnRefreshChecks != nil {
					if coss.Button(c, word("刷新检查", "Refresh checks"), coss.ButtonOptions{
						Variant: coss.ButtonGhost,
						Size:    coss.ButtonXS,
						Loading: pr.ChecksLoading,
						Key:     "pr-checks-refresh",
					}).Shrink(0).Clicked() {
						pr.OnRefreshChecks()
					}
				}
				if pr.PatchTruncated {
					coss.Badge(c, word("补丁已截断", "Patch truncated"), coss.BadgeOptions{
						Variant: coss.BadgeWarning,
						Size:    coss.BadgeSM,
						Key:     "pr-patch-truncated",
					})
				}
			})

			// Expanded per-check list.
			if uiState.checksOpen {
				ui.Column(c.Key("pr-checks-list")).FillWidth().MinWidth(0).Gap(design.Sp(0.5)).Padding(design.Sp(0.5), 0, design.Sp(0.5), design.Sp(1)).Children(func() {
					if pr.ChecksErr != "" {
						ui.Text(c, pr.ChecksErr).FontSize(fonttheme.InterfaceSize(11)).TextColor(design.For(c).DestructiveForeground)
						return
					}
					if len(pr.Checks) == 0 {
						ui.Text(c, word("暂无 CI 检查记录。", "No CI checks reported.")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
						return
					}
					for i, ch := range pr.Checks {
						item := ch
						ui.Row(c.Key(i)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
							stateLabel := strings.TrimSpace(item.State)
							if stateLabel == "" {
								stateLabel = word("未知", "UNKNOWN")
							}
							coss.Badge(c, stateLabel, coss.BadgeOptions{
								Variant: prReviewBadgeVariant(item.Tone),
								Size:    coss.BadgeSM,
								Key:     "chk-state",
							})
							name := item.Name
							if item.Workflow != "" {
								name = item.Workflow + " / " + name
							}
							ui.Text(c, name).FontSize(fonttheme.InterfaceSize(11)).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if item.Link != "" && pr.OnOpenCheckLink != nil {
								if coss.Button(c, word("查看详情", "Details"), coss.ButtonOptions{
									Variant: coss.ButtonGhost,
									Size:    coss.ButtonXS,
									Key:     "chk-link",
								}).Shrink(0).Clicked() {
									pr.OnOpenCheckLink(item.Link)
								}
							}
						})
					}
				})
			}

			if pr.ActionErr != "" {
				ui.Text(c, pr.ActionErr).FontSize(fonttheme.InterfaceSize(11)).TextColor(design.For(c).DestructiveForeground)
			}
		})
}
